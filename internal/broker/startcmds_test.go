package broker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

const startMesh = `
projects:
  backend:
    path: $ROOT/backend
    shell_start: |
      source .venv/bin/activate
      export TOKEN='it''s "secret"'
  frontend: { path: $ROOT/frontend }
orchestrator:
  lead: { coordinates: [backend], shell_start: "export LEAD=1" }
`

// startsOf is what an agent's socket says its start commands are.
func startsOf(t *testing.T, b *Broker, addr string) string {
	t.Helper()
	r, err := b.Call(context.Background(), addr, wire.MethodShellStart, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r.(wire.ShellStartResult).Commands
}

// A sandboxed agent's tabs go through guest shell when it has start
// commands, in the sandbox; the commands are on no command line. Mac tabs,
// and an agent without any, are as they were.
func TestStartCommandsTabs(t *testing.T) {
	h := newHarness(t, withStore(), withMesh(startMesh))
	h.up("backend")
	h.up("frontend")
	argv := func(addr string, w WindowSpec) string {
		t.Helper()
		if _, err := h.b.OpenWindow(addr, w); err != nil {
			t.Fatal(err)
		}
		es, err := h.aud.Query(context.Background(), audit.Filter{Kind: "window_opened"})
		if err != nil || len(es) == 0 {
			t.Fatal(err)
		}
		last := es[len(es)-1]
		return fmt.Sprint(last.Detail["argv"])
	}
	const via = "/opt/agentyard/agentyard guest shell --env PROMPT_COMMAND="
	for _, w := range []WindowSpec{{Label: "sh"}, {Label: "dev", Command: []string{"npm", "run", "dev"}}, {Label: "dir", Dir: "/workspace/api"}} {
		a := argv("backend", w)
		if !strings.Contains(a, "guest window -- ") || !strings.Contains(a, via) || !strings.HasSuffix(a, " "+strings.Join(append([]string{"--"}, w.Command...), " ")+"]") {
			t.Errorf("%s: %s", w.Label, a)
		}
		if strings.Contains(a, "activate") || strings.Contains(a, "secret") {
			t.Errorf("the commands are on the command line: %s", a)
		}
		if w.Dir != "" && !strings.Contains(a, " "+w.Dir+" ") {
			t.Errorf("not in its folder: %s", a)
		}
		if a := argv("frontend", w); strings.Contains(a, "guest shell") {
			t.Errorf("without start commands: %s", a)
		}
	}
	if a := argv("backend", WindowSpec{Host: true}); strings.Contains(a, "guest shell") {
		t.Errorf("a Mac tab runs the sandbox's commands: %s", a)
	}
	if a := argv("backend", WindowSpec{Raw: true, Note: "it ran x", Command: []string{"/bin/sh", "-c", "y"}}); !strings.Contains(a, "--note it ran x --]") {
		t.Errorf("a reopened tab: %s", a)
	}
}

// Only the agent itself gets its commands, as they are now, and it can't
// write them: nor can an orchestrator.
func TestStartCommandsAsked(t *testing.T) {
	h := newHarness(t, withStore(), withMesh(startMesh))
	if s := startsOf(t, h.b, "backend"); s != "source .venv/bin/activate\nexport TOKEN='it''s \"secret\"'\n" {
		t.Errorf("backend's: %q", s)
	}
	if a, b := startsOf(t, h.b, "frontend"), startsOf(t, h.b, "lead"); a != "" || b != "export LEAD=1" {
		t.Errorf("frontend's %q, lead's %q", a, b)
	}
	if _, err := h.b.Call(context.Background(), "nobody", wire.MethodShellStart, nil, nil); err == nil {
		t.Error("an unknown agent has some")
	}
	h.up("backend")
	h.up("frontend")
	ch := h.b.SetMesh(parseMesh(t, h.root, strings.Replace(startMesh, "source .venv", "source .other", 1)))
	if !slices.Equal(ch.Stale, []string{"backend"}) {
		t.Errorf("stale after the change: %v", ch.Stale)
	}
	h.b.mu.Lock()
	why := h.b.agents["backend"].changes()
	h.b.mu.Unlock()
	if !slices.Contains(why, "start commands changed") {
		t.Errorf("changes: %q", why)
	}
	if s := startsOf(t, h.b, "backend"); !strings.HasPrefix(s, "source .other") { // the next tab's
		t.Errorf("after the change: %q", s)
	}
}

// A Rex restart leaves plain shells: an unisolated agent's tabs run its
// start commands again in new ones, a sandbox's too; without any, an
// unisolated agent's are left as they are.
func TestStartCommandsAfterRexRestart(t *testing.T) {
	for _, iso := range []string{"vm", "none"} {
		for _, start := range []string{"", ", shell_start: 'echo hi'"} {
			h := newHarness(t, withStore(), withMesh("projects:\n  backend: { path: $ROOT/backend, isolation: "+iso+start+" }\n"),
				func(h *harness, c *Config) { c.HostHarness, c.HostExe = h.hn, "/opt/sm/agentyard" })
			h.up("backend")
			for _, w := range []WindowSpec{{Label: "a"}, {Label: "b", Host: iso == "none"}} {
				if _, err := h.b.OpenWindow("backend", w); err != nil {
					t.Fatal(err)
				}
			}
			h.rex.RestartServer()
			h.advance(5 * time.Second)
			want := 2
			if iso == "none" && start == "" {
				want = 0
			}
			rs := h.rex.Replacements()
			if len(rs) != want {
				t.Fatalf("%s%s: %d replaced: %+v", iso, start, len(rs), rs)
			}
			for _, r := range rs {
				if a := strings.Join(r.Argv, " "); strings.Contains(a, "guest shell") != (start != "") {
					t.Errorf("%s%s: %s", iso, start, a)
				}
			}
		}
	}
}

// A repo can't set them.
func TestStartCommandsNotTheRepos(t *testing.T) {
	for _, y := range []string{"agent: { shell_start: echo hi }\n", "shell_start: echo hi\n", "toolchain: { shell_start: echo hi }\n"} {
		if _, err := config.ParseRepoSpec(".agentyard.yaml", []byte(y)); err == nil {
			t.Errorf("%q was taken", y)
		} else if strings.HasPrefix(y, "agent") && !strings.Contains(err.Error(), "personal policy") {
			t.Errorf("%v", err)
		}
	}
}

// TestITStartCommands runs them for real: an unisolated agent (a shell in
// place of the harness), a throwaway Rex server and home, and the account's
// login shell. It needs AGENTYARD_IT_EXE and rex.
func TestITStartCommands(t *testing.T) {
	itLauncher(t)
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	if runtime.GOOS == "windows" {
		t.Skip("PowerShell's are in internal/guest")
	}
	home := testkit.ShortDir(t)
	user := filepath.Join(home, "user")
	os.Mkdir(user, 0o700)
	t.Setenv("HOME", user)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(user, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(user, "data"))
	dir := filepath.Join(home, "api")
	gitRepo(t, dir)
	mesh := func(start string) *config.Mesh {
		m, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf("defaults: { isolation: none }\nprojects:\n  api: { path: %q, shell_start: %q }\n", dir, start)), user)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	rx := startITRex(t)
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	rd := rex.New(rex.WithServer(rx.addr))
	secret := fmt.Sprintf("s3cret-%d-%d", os.Getpid(), time.Now().UnixNano())
	b, err := New(Config{Dir: home, Mesh: mesh("export A='it is 日本'\nexport TOKEN=" + secret + "\nno-such-command-xyz\n"), TZ: "UTC", VM: fake.NewVM(), Rex: rd, Templates: fake.NewTemplates(), Harness: &fake.Harness{}, HostHarness: &fake.Harness{},
		HostExe: os.Getenv("AGENTYARD_IT_EXE"), Audit: aud, LaunchArgv: func(argv []string) []string {
			if i := slices.Index(argv, "claude"); i > 0 {
				return append(slices.Clone(argv[:i]), "/bin/sh", "-c", `echo "harness-[$A]"; cat`)
			}
			return argv
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	if err := b.ListenAgents(ctx); err != nil {
		t.Fatal(err)
	}
	sid := ""
	shows := func(block, want string) string {
		t.Helper()
		text := ""
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			l, _, err := rd.Text(context.Background(), sid, block, 100)
			if text = strings.Join(l, "\n"); err == nil && strings.Contains(text, want) {
				return text
			}
		}
		t.Fatalf("no %q in:\n%s", want, text)
		return ""
	}
	if err := b.Up("api"); err != nil {
		t.Fatal(err)
	}
	var agent string
	itWait(t, time.Minute, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		agent, sid = b.agents["api"].block.ID, b.agents["api"].block.SessionID
		return agent != ""
	})
	t.Log(shows(agent, "harness-[it is 日本]"))
	b.Hook("api", wire.HookParams{Event: "SessionStart", Input: []byte(`{"source":"startup"}`)}, time.Now())

	tab, err := b.OpenWindow("api", WindowSpec{Label: "sh"})
	if err != nil {
		t.Fatal(err)
	}
	shows(tab.Block.ID, "no-such-command-xyz") // the one that failed, said
	if err := rd.Write(context.Background(), tab.Block.ID, "echo \"tab-[$A]\"\r"); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	t.Log(shows(tab.Block.ID, "tab-[it is 日本]"))
	run, err := b.OpenWindow("api", WindowSpec{Label: "run", By: "api", Command: []string{"sh", "-c", `echo "run-[$A] $1"`, "sh", "it's"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Log(shows(run.Block.ID, "run-[it is 日本] it's"))

	// Changed: the tab that's open stays as it is, a new one has it.
	b.SetMesh(mesh("export A=changed"))
	tab2, err := b.OpenWindow("api", WindowSpec{Label: "sh2", Host: true})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	rd.Write(context.Background(), tab2.Block.ID, "echo \"tab-[$A]\"; pwd\r")
	shows(tab2.Block.ID, "tab-[changed]")
	rd.Write(context.Background(), tab.Block.ID, "echo \"still-[$A]\"\r")
	shows(tab.Block.ID, "still-[it is 日本]")
	if ps, err := exec.Command("ps", "-axo", "command").Output(); err != nil || strings.Contains(string(ps), secret) {
		t.Errorf("the commands are on a command line (%v)", err)
	}
}
