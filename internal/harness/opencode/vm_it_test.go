package opencode_test

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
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
	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	hostdrv "github.com/guptap504/agentyard/internal/driver/host"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/guptap504/agentyard/internal/harness/opencode"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/template"
)

const (
	fakeGroqKey = "gsk_FAKEgroqkeyfortheit0123456789abcdef"
	groqModel   = "llama-3.3-70b-versatile"
	vmMockAddr  = "127.0.0.1:18091"
)

// vmMockLine is one model request as the in-VM mock logs it: never the
// credential, its first 8 characters only.
type vmMockLine struct {
	User string
	Auth string
}

// TestITOcMockServe is the mock model run inside the VM (this test
// binary, in the guest dir): it logs each request to AGENTYARD_IT_MOCK_LOG.
func TestITOcMockServe(t *testing.T) {
	addr := os.Getenv("AGENTYARD_IT_MOCK_SERVE")
	if addr == "" {
		t.Skip("only inside an OpenCode IT VM")
	}
	mm, err := mockmodel.Listen(addr, mockmodel.Script{Turns: []mockmodel.Turn{mockmodel.Say("pong one").On("ping-one")}, Default: mockmodel.Say("mock reply"), Models: []string{groqModel}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(os.Getenv("AGENTYARD_IT_MOCK_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	seen := 0
	for {
		rs := mm.Requests()
		for _, r := range rs[seen:] {
			if r.Turn != mockmodel.TurnNone {
				enc.Encode(vmMockLine{User: r.UserText, Auth: r.Auth.Prefix})
			}
		}
		seen = len(rs)
		time.Sleep(100 * time.Millisecond)
	}
}

// TestITOpencodeVM runs the real pinned OpenCode in a smolvm microVM
// (its template built from the adapter's install), reusing a FAKE Groq
// API key of a fake host OpenCode (beside a fake ChatGPT sign-in). The
// project's opencode.json points Groq at the mock model in the VM, so the
// request stays inside it, and smolvm (which swaps only on Groq's real
// host) leaves it as it is: the mock sees what the VM holds. It checks
// the agent's own OpenCode login and every file and process environment
// in the VM hold only smolvm's placeholder, never the key or the
// sign-in's tokens. AGENTYARD_IT=1, AGENTYARD_IT_EXE (agentyard for this
// machine), rex and smolvm on PATH; Linux only. It removes what it made.
func TestITOpencodeVM(t *testing.T) {
	exe := os.Getenv("AGENTYARD_IT_EXE")
	if os.Getenv("AGENTYARD_IT") != "1" || exe == "" || runtime.GOOS != "linux" {
		t.Skip("AGENTYARD_IT=1 and AGENTYARD_IT_EXE run it, on Linux")
	}
	for _, b := range []string{"rex", "smolvm"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skip("no " + b + " on PATH")
		}
	}
	const name = "smtest-ocv"
	home, err := os.MkdirTemp("", "smov-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	ws := filepath.Join(home, "ws")
	os.MkdirAll(ws, 0o755)
	proj, _ := json.Marshal(map[string]any{"providers": map[string]any{"groq": map[string]any{"settings": map[string]any{"baseURL": "http://" + vmMockAddr + "/v1"}}}})
	os.WriteFile(filepath.Join(ws, "opencode.json"), proj, 0o644)
	guest := filepath.Join(home, "guest")
	os.MkdirAll(guest, 0o755)
	copyFile(t, exe, filepath.Join(guest, "agentyard"))
	self, _ := os.Executable()
	copyFile(t, self, filepath.Join(guest, "oc-mock"))

	hostData := filepath.Join(home, "host-opencode", "opencode")
	os.MkdirAll(hostData, 0o700)
	writeHostDB(t, filepath.Join(hostData, "opencode.db"), fmt.Sprintf(`{"type":"oauth","methodID":"chatgpt-token-sharing","refresh":%q,"access":%q,"expires":%d,"metadata":{"clientID":"app_FAKE_IT"}}`,
		fakeRefresh, fakeAccess, time.Now().Add(3*time.Hour).UnixMilli()))
	addKey(t, filepath.Join(hostData, "opencode.db"), "groq", fakeGroqKey)
	t.Setenv(opencode.EnvLoginFile, hostData)

	mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf(`projects:
  %s: { path: %s, harness: opencode, isolation: vm, permissions: skip, model: groq/%s }
`, name, ws, groqModel)), os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(mesh, name)
	if err != nil {
		t.Fatal(err)
	}
	rx := startITRex(t)
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	rd := rex.New(rex.WithServer(rx))
	a := opencode.Adapter{}
	srcs := map[string]creds.Source{opencode.Name: creds.Own(a.Auth().Host, os.Getenv, creds.HostRunner, runtime.GOOS, home)}
	proj2 := &creds.Projector{Home: home, Getenv: os.Getenv, Sources: srcs}
	vm := smolvm.New(home)
	t.Cleanup(func() { vm.Delete(context.Background(), s.VMName()) })
	b, err := broker.New(broker.Config{
		Dir: home, Mesh: mesh, TZ: "UTC", Rex: rd, Audit: aud, Checkpoints: noCheckpoints{},
		HostExe: exe, UserHome: home, HostUser: os.Getenv("USER"), HostHarness: hostdrv.Harness{},
		VM: vm, Templates: &template.Builder{VM: vm}, Harness: &render.Renderer{VM: vm, Home: home, Creds: proj2},
		HostLogins: creds.HostLoginsOf(srcs),
		LaunchArgv: func(argv []string) []string {
			i := slices.Index(argv, "opencode")
			if i < 0 {
				return argv
			}
			sh := `(AGENTYARD_IT_MOCK_SERVE=` + vmMockAddr + ` AGENTYARD_IT_MOCK_LOG=/state/mock.jsonl nohup /opt/agentyard/oc-mock -test.run '^TestITOcMockServe$' -test.timeout 0 >>/state/mock.out 2>&1 &); sleep 0.5; exec "$0" "$@"`
			return append(append(slices.Clone(argv[:i]), "sh", "-c", sh), argv[i:]...)
		},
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

	live := func() state.State { l, _ := b.Live(ctx); return l[name].State }
	block := func() string {
		id, ok, _ := rd.FindSession(ctx, name)
		if !ok {
			return ""
		}
		wins, _ := rd.Layout(ctx, id)
		for _, w := range wins {
			for _, blk := range w.Blocks {
				return blk
			}
		}
		return ""
	}
	sh := func(script string) string {
		out, err := vm.Output(ctx, s.VMName(), smolvm.ExecOpts{User: "root"}, []string{"sh", "-c", script})
		if err != nil {
			t.Logf("in the VM: %v", err)
		}
		return strings.TrimSpace(string(out))
	}
	requests := func() []vmMockLine {
		f, err := os.Open(filepath.Join(s.StateDir(home), "mock.jsonl"))
		if err != nil {
			return nil
		}
		defer f.Close()
		var out []vmMockLine
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var l vmMockLine
			if json.Unmarshal(sc.Bytes(), &l) == nil {
				out = append(out, l)
			}
		}
		return out
	}

	t0 := time.Now()
	if err := b.Up(name); err != nil {
		t.Fatal(err)
	}
	for live() != state.Idle {
		if time.Since(t0) > 25*time.Minute {
			t.Fatalf("not idle: %s", live())
		}
		time.Sleep(time.Second)
	}
	t.Logf("ready in %s", time.Since(t0).Round(time.Second))
	blk := block()
	rd.Write(ctx, blk, "\x1b[200~ping-one\x1b[201~")
	time.Sleep(300 * time.Millisecond)
	rd.Write(ctx, blk, "\r")
	deadline := time.Now().Add(2 * time.Minute)
	for !slices.ContainsFunc(requests(), func(l vmMockLine) bool { return strings.Contains(l.User, "ping-one") }) {
		if time.Now().After(deadline) {
			c, _ := rd.Capture(ctx, blk)
			t.Fatalf("ping-one never reached the in-VM mock; requests %v; mock.out:\n%s\nscreen state %s %v", requests(), sh("tail -20 /state/mock.out"), live(), c.Rows)
		}
		time.Sleep(500 * time.Millisecond)
	}
	for _, l := range requests() {
		t.Logf("in-VM mock saw a credential starting %q", l.Auth)
		if l.Auth == "" || strings.HasPrefix(fakeGroqKey, l.Auth) {
			t.Errorf("the in-VM mock saw %q, not a placeholder", l.Auth)
		}
	}
	db := sh(`cat /state/opencode/data/opencode/opencode.db* 2>/dev/null | tr -c '[:print:]' '\n' | grep -o '{"type":"key"[^}]*}' | sort -u`)
	t.Logf("the agent's own logins: %s", db)
	if !strings.Contains(db, `"key":"`) || strings.Contains(db, fakeGroqKey) {
		t.Errorf("the agent's own login: %q", db)
	}
	// The secrets go in reversed, so no command line holds them; this
	// test's own binary (the mock, in /opt/agentyard) has them as constants.
	rev := func(v string) string {
		r := []rune(v)
		slices.Reverse(r)
		return string(r)
	}
	scan := sh(`a=$(echo ` + rev(fakeGroqKey) + ` | rev); b=$(echo ` + rev(fakeAccess) + ` | rev); c=$(echo ` + rev(fakeRefresh) + ` | rev); ` +
		`grep -rlas -e "$a" -e "$b" -e "$c" /state /home /etc /tmp /run /opt /workspace 2>/dev/null | grep -v '^/opt/agentyard/oc-mock$'; ` +
		`for f in /proc/[0-9]*/environ /proc/[0-9]*/cmdline; do case "$f" in /proc/$$/*) continue;; esac; v=$(tr '\0' '\n' < "$f" 2>/dev/null); ` +
		`case "$v" in *"$a"*|*"$b"*|*"$c"*) echo "$f";; esac; done; ` +
		`grep -c SMOL_PLACEHOLDER /proc/[0-9]*/environ 2>/dev/null | grep -vc ':0$' | sed 's/^/placeholder envs: /'`)
	lines := strings.Split(scan, "\n")
	t.Logf("guest scan: %q", lines)
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "placeholder envs: ") || lines[0] == "placeholder envs: 0" {
		t.Errorf("a secret in the VM, or no placeholder: %q", lines)
	}
}

func addKey(t *testing.T, db, provider, key string) {
	t.Helper()
	d, err := openRW(db)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec("INSERT INTO credential VALUES ('cred_key', ?, 'key', ?, NULL, NULL, 1, 2, 2)", provider, `{"type":"key","key":"`+key+`"}`); err != nil {
		t.Fatal(err)
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

func openRW(path string) (*sql.DB, error) { return sql.Open("sqlite", "file:"+path) }
