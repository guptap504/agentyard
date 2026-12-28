package claude_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	hostdrv "github.com/guptap504/agentyard/internal/driver/host"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/harness/claude"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/testkit"
)

// stubSwap stands in for the daemon's swap proxy: the agent gets a
// placeholder, which the mock model takes like any key. Claude sends
// plain http through the proxy too, so the "proxy" is the mock model
// (it answers an absolute-form request as any other).
type stubSwap struct{ dir, url string }

const smph = "smph0123456789abcdef0123456789abcdef"

func (s stubSwap) BindRoutes(id, prefix, file string, _ []swapproxy.Route) (string, error) {
	return prefix + smph, nil
}
func (s stubSwap) URL() string                 { return s.url }
func (s stubSwap) CAFile() string              { return filepath.Join(s.dir, "ca.pem") }
func (s stubSwap) BundleFile() (string, error) { return "", fmt.Errorf("none") }

type noCheckpoints struct{}

func (noCheckpoints) Checkpoint(context.Context, string, string) (string, error) { return "", nil }

// TestITClaudeHostKey starts the real pinned Claude Code with no
// isolation, unattended, holding a placeholder for an API key: the host
// Claude's own key (found as the daemon finds it, in a fake host home) and
// one mesh.yaml names. It must reach idle with nobody at its window (no
// "use this API key?" question), send the placeholder as its key to the
// mock model, and leave the account's ~/.claude.json without an approval.
//
// AGENTYARD_IT_CLAUDE_BIN names the pinned claude, AGENTYARD_IT_EXE a
// prebuilt agentyard; rex must be on PATH. Run it with HOME set to a
// throwaway dir: it writes the account's Claude state there. Never with a
// real login.
func TestITClaudeHostKey(t *testing.T) {
	bin, exe, user := hostITEnv(t)
	for _, mode := range []string{"reuse", "api_key"} {
		t.Run(mode, func(t *testing.T) { runHostKey(t, bin, exe, user, mode) })
	}
}

// hostITEnv is what TestITClaudeHostKey says it takes, or skips.
func hostITEnv(t *testing.T) (bin, exe, user string) {
	bin, exe = os.Getenv("AGENTYARD_IT_CLAUDE_BIN"), os.Getenv("AGENTYARD_IT_EXE")
	if bin == "" || exe == "" || runtime.GOOS == "windows" {
		t.Skip("AGENTYARD_IT_CLAUDE_BIN and AGENTYARD_IT_EXE name no binaries (or Windows: no live test)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	user = os.Getenv("HOME")
	if !strings.HasPrefix(user, "/tmp/") {
		t.Fatalf("HOME is %s: run it with a throwaway HOME under /tmp", user)
	}
	if out, err := exec.Command(bin, "--version").Output(); err != nil || !strings.HasPrefix(string(out), claude.Version+" ") {
		t.Fatalf("%s is %q (%v), not the pinned %s", bin, out, err, claude.Version)
	}
	return bin, exe, user
}

// hostRun is a real Claude running as an agent with no isolation.
type hostRun struct {
	name, home string
	b          *broker.Broker
	rd         *rex.Driver
	mm         *mockmodel.Server
	screen     func() string
}

// idle waits until it's idle, with nobody typing.
func (h *hostRun) idle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		l, _ := h.b.Live(t.Context())
		if l[h.name].State == state.Idle {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("not idle after 90 s (%s: %s); screen:\n%s", l[h.name].State, l[h.name].StartError, h.screen())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// keys types into its window.
func (h *hostRun) keys(t *testing.T, keys ...string) {
	t.Helper()
	blk, ok := h.b.AgentBlock(h.name)
	if !ok {
		t.Fatal("no block")
	}
	for _, k := range keys {
		if err := h.rd.Write(t.Context(), blk.ID, k); err != nil {
			t.Fatal(err)
		}
		time.Sleep(500 * time.Millisecond) // apart, or it's a paste
	}
}

// shows waits until its window shows want, spaces aside: Claude moves the
// cursor over some, which testkit.Plain doesn't follow.
func (h *hostRun) shows(t *testing.T, want string) {
	t.Helper()
	bare := func(s string) string { return strings.Join(strings.Fields(s), "") }
	for deadline := time.Now().Add(60 * time.Second); !strings.Contains(bare(h.screen()), bare(want)); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no %q on its screen:\n%s", want, h.screen())
		}
	}
}

func runHostKey(t *testing.T, bin, exe, user, mode string) {
	h := startHost(t, bin, exe, user, mode)
	home, mm, screen := h.home, h.mm, h.screen
	h.idle(t)
	if s := screen(); strings.Contains(strings.ToLower(s), "api key") {
		t.Errorf("Claude asks about the key:\n%s", s)
	}
	// A task reaches the model with the placeholder as the key.
	h.keys(t, "ping-key", "\r")
	wctx, wcancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer wcancel()
	r, err := mm.Wait(wctx, func(r mockmodel.Request) bool { return strings.Contains(r.UserText, "ping-key") })
	if err != nil {
		t.Fatalf("no request: %v; screen:\n%s", err, screen())
	}
	if !r.Auth.Is("sk-ant-api03-" + smph) {
		t.Errorf("auth %+v: want the placeholder as the key", r.Auth)
	}
	cj, _ := os.ReadFile(filepath.Join(user, ".claude.json"))
	if strings.Contains(string(cj), "customApiKeyResponses") && strings.Contains(string(cj), smph[len(smph)-20:]) {
		t.Errorf("the account's ~/.claude.json approves the placeholder: agentyard (or a question) wrote it")
	}
	filepath.Walk(home, func(path string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() && !strings.Contains(path, "secrets") {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "FAKE-") {
				t.Errorf("%s holds the key", path)
			}
		}
		return nil
	})
}

// A conversation moved to Claude's background (←), at once and after a turn
// there: a restart has it in the window again, and it goes on from there.
// Same setup as TestITClaudeHostKey.
func TestITClaudeBackground(t *testing.T) {
	bin, exe, user := hostITEnv(t)
	h := startHost(t, bin, exe, user, "api_key")
	t.Cleanup(func() {
		if out, err := exec.Command(bin, "daemon", "stop", "--any").CombinedOutput(); err != nil {
			t.Logf("claude daemon stop: %v: %s", err, out)
		}
	})
	restart := func(want ...string) {
		t.Helper()
		if err := h.b.Restart(h.name); err != nil {
			t.Fatal(err)
		}
		h.idle(t)
		for _, w := range want {
			h.shows(t, w)
		}
	}
	h.idle(t)
	h.keys(t, "first-words", "\r")
	h.shows(t, "mock reply")
	h.keys(t, "\x1b[D")
	h.shows(t, "moved to the background")
	restart("❯ first-words", "⏺ mock reply")

	h.keys(t, "\x1b[D")
	h.shows(t, "moved to the background")
	h.keys(t, "\r")
	h.shows(t, "❯ first-words")
	h.keys(t, "words-in-the-background", "\r")
	if _, err := h.mm.Wait(t.Context(), func(r mockmodel.Request) bool { return strings.Contains(r.UserText, "words-in-the-background") }); err != nil {
		t.Fatal(err)
	}
	restart("❯ first-words", "❯ words-in-the-background")
	h.keys(t, "back-in-the-window", "\r")
	h.shows(t, "back-in-the-window")
	restart("❯ words-in-the-background", "❯ back-in-the-window")
}

func startHost(t *testing.T, bin, exe, user, mode string) *hostRun {
	const name, lead = "smtest-clh", "smtest-clh-l"
	home := testkit.ShortDir(t)
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real // as Claude names the folder it trusts
	}
	ws, ws2 := filepath.Join(home, "ws"), filepath.Join(home, "ws2")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(ws2, 0o755)
	prev := spec.HostLauncher
	spec.HostLauncher = exe
	t.Cleanup(func() { spec.HostLauncher = prev })

	mm := mockmodel.New(mockmodel.Script{Default: mockmodel.Say("mock reply")})
	t.Cleanup(mm.Close)
	// The account's Claude: onboarded, the folder trusted, its API at the
	// mock model. No key approved.
	os.MkdirAll(filepath.Join(user, ".claude"), 0o700)
	os.WriteFile(filepath.Join(user, ".claude.json"), []byte(fmt.Sprintf(`{"hasCompletedOnboarding":true,"lastOnboardingVersion":%q,"theme":"dark","projects":{%q:{"hasTrustDialogAccepted":true}}}`, claude.Version, ws)), 0o600)
	os.WriteFile(filepath.Join(user, ".claude", "settings.json"), []byte(fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":%q}}`, mm.URL())), 0o600)

	auth := `auth: { claude: { api_key: "env:AGENTYARD_IT_CLAUDE_KEY" } }`
	key := "sk-ant-api03-FAKE-mesh-key-not-real"
	sources := map[string]creds.Source{}
	if mode == "reuse" {
		auth, key = `auth: { claude: { mode: reuse } }`, "sk-ant-api03-FAKE-host-key-not-real"
		// The host Claude's key, in a home of its own (its settings there
		// have no gateway).
		hostHome := filepath.Join(home, "hosthome")
		os.MkdirAll(hostHome, 0o700)
		h := &creds.Host{OS: runtime.GOOS, HomeDir: hostHome, Env: func(k string) string {
			if k == "ANTHROPIC_API_KEY" {
				return key
			}
			return ""
		}}
		sources[claude.Name] = creds.OwnOn(claude.Adapter{}.Auth().Host, func(string) string { return "" }, creds.HostRunner, h)
		check := &creds.HostLoginCheck{Sources: sources, Home: home}
		spec.SetHostMeta(check.Meta)
		t.Cleanup(func() { spec.SetHostMeta(nil) })
	} else {
		t.Setenv("AGENTYARD_IT_CLAUDE_KEY", key)
	}
	mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf(`projects:
  %s: { path: %s, harness: claude, isolation: none, permissions: skip, %s }
  %s: { path: %s, isolation: none, approval_required: true }
peers:
  %s: [%s]
  %s: [%s]
`, name, ws, auth, lead, ws2, name, lead, lead, name)), user)
	if err != nil {
		t.Fatal(err)
	}
	rx := testkit.StartRex(t)
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	rd := rex.New(rex.WithServer(rx))
	hh := hostdrv.Harness{
		Creds: &creds.Projector{Home: home, Getenv: os.Getenv, Sources: sources},
		Swap:  func(context.Context) (hostdrv.Swapper, error) { return stubSwap{home, mm.URL()}, nil },
	}
	b, err := broker.New(broker.Config{
		Dir: home, Mesh: mesh, TZ: "UTC", Rex: rd, Audit: aud, Checkpoints: noCheckpoints{},
		Isolation: spec.IsolationNone, HostExe: exe, UserHome: user, HostUser: os.Getenv("USER"),
		HostHarness: hh, Harness: hh, VM: hostdrv.VM{}, Templates: hostdrv.Templates{},
		OwnLogin: func(string) bool { return false },
		Progress: progress.SinkFunc(func(e progress.Event) {
			if e.Status != progress.Start {
				t.Logf("progress %s %s %s: %s", e.Agent, e.Step, e.Status, e.Msg)
			}
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := b.ListenAgents(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Stop(name) })
	screen := func() string {
		id, ok, _ := rd.FindSession(ctx, name)
		if !ok {
			return "(no session)"
		}
		wins, _ := rd.Layout(ctx, id)
		for _, w := range wins {
			for _, blk := range w.Blocks {
				c, err := rd.Capture(ctx, blk)
				if err != nil {
					return err.Error()
				}
				return testkit.Plain(c.VT)
			}
		}
		return "(no block)"
	}
	if err := b.Up(name); err != nil {
		t.Fatal(err)
	}
	return &hostRun{name, home, b, rd, mm, screen}
}
