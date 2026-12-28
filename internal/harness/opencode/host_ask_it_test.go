package opencode_test

import (
	"context"
	"encoding/json"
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
	"github.com/guptap504/agentyard/internal/checkpoint"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	hostdrv "github.com/guptap504/agentyard/internal/driver/host"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/guptap504/agentyard/internal/harness/opencode"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/screen"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/testkit"
)

// TestITOpencodeHostAsks runs the real pinned OpenCode unisolated under
// permissions: default against the mock model: a shell command the model
// asks for blocks the agent at OpenCode's permission prompt (it doesn't
// run under OpenCode's own allow-everything defaults), and runs once the
// prompt is answered (Enter: Allow once), after which the agent is idle.
// Same needs as TestITOpencodeHost.
func TestITOpencodeHostAsks(t *testing.T) {
	bin := os.Getenv("AGENTYARD_IT_OPENCODE_BIN")
	if bin == "" || runtime.GOOS == "windows" {
		t.Skip("AGENTYARD_IT_OPENCODE_BIN names no opencode binary (or Windows: no live test)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	out, err := exec.Command(bin, "--version").Output()
	if err != nil || strings.TrimSpace(string(out)) != "opencode v"+opencode.Version {
		t.Fatalf("%s is %q (%v), not the pinned OpenCode %s", bin, out, err, opencode.Version)
	}
	const name = "smtest-oca"
	home := testkit.ShortDir(t)
	ws := filepath.Join(home, "ws")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(filepath.Join(home, "runtime", "bin"), 0o755)
	if err := os.Symlink(bin, filepath.Join(home, "runtime", "bin", "opencode")); err != nil {
		t.Fatal(err)
	}
	exe := os.Getenv("AGENTYARD_IT_EXE")
	if exe == "" {
		exe = filepath.Join(home, "agentyard")
		_, here, _, _ := runtime.Caller(0)
		build := exec.Command("go", "build", "-trimpath", "-o", exe, "./cmd/agentyard")
		build.Dir = filepath.Join(filepath.Dir(here), "..", "..", "..")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build agentyard: %v\n%s", err, out)
		}
	}
	prev := spec.HostLauncher
	spec.HostLauncher = exe
	t.Cleanup(func() { spec.HostLauncher = prev })

	mm := mockmodel.New(mockmodel.Script{
		Turns: []mockmodel.Turn{
			mockmodel.Call("shell", map[string]any{"command": "echo hi > ran.txt", "description": "write a file"}).On("shell-please"),
			mockmodel.Say("shell done").On("shell-please"),
		},
		Default: mockmodel.Say("mock reply"),
	})
	t.Cleanup(mm.Close)
	proj, _ := json.Marshal(map[string]any{"providers": map[string]any{"anthropic": map[string]any{"settings": map[string]any{"baseURL": mm.URL() + "/v1"}}}})
	os.WriteFile(filepath.Join(ws, "opencode.json"), proj, 0o644)
	t.Setenv("AGENTYARD_IT_OC_KEY", "fake-anthropic-key-for-the-it")

	mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf(`projects:
  %s: { path: %s, harness: opencode, isolation: none, permissions: default, model: anthropic/claude-sonnet-5-5, auth: { opencode: { api_key: "env:AGENTYARD_IT_OC_KEY" } } }
`, name, ws)), os.Getenv("HOME"))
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
		Creds:  &creds.Projector{Home: home, Getenv: os.Getenv},
		Config: &render.Renderer{Home: home},
		Swap:   func(context.Context) (hostdrv.Swapper, error) { return stubSwap{home}, nil },
	}
	b, err := broker.New(broker.Config{
		Dir: home, Mesh: mesh, TZ: "UTC", Rex: rd, Audit: aud, Checkpoints: checkpoint.None{},
		Isolation: spec.IsolationNone, HostExe: exe, UserHome: home, HostUser: os.Getenv("USER"),
		HostHarness: hh, Harness: hh, VM: hostdrv.VM{}, Templates: hostdrv.Templates{},
		Progress: progress.SinkFunc(func(e progress.Event) {
			if e.Status != progress.Start {
				t.Logf("progress %s %s %s: %s %v", e.Agent, e.Step, e.Status, e.Msg, e.Detail)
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

	var seen []state.State
	live := func() state.State {
		l, _ := b.Live(ctx)
		st := l[name].State
		if len(seen) == 0 || seen[len(seen)-1] != st {
			seen = append(seen, st)
		}
		return st
	}
	block := func() string {
		id, ok, err := rd.FindSession(ctx, name)
		if err != nil || !ok {
			t.Fatalf("no session: %v", err)
		}
		wins, _ := rd.Layout(ctx, id)
		for _, w := range wins {
			for _, blk := range w.Blocks {
				return blk
			}
		}
		t.Fatal("no block")
		return ""
	}
	screen := func() string {
		c, err := rd.Capture(ctx, block())
		if err != nil {
			return err.Error()
		}
		var lines []string
		for _, l := range screen.Text(c.VT, c.Rows) {
			if strings.TrimSpace(l) != "" {
				lines = append(lines, l)
			}
		}
		return strings.Join(lines, "\n")
	}
	waitState := func(want state.State, d time.Duration) {
		t.Helper()
		deadline := time.Now().Add(d)
		for live() != want {
			if time.Now().After(deadline) {
				t.Fatalf("not %s after %s (states %v); screen:\n%s", want, d, seen, screen())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	ran := filepath.Join(ws, "ran.txt")

	t0 := time.Now()
	if err := b.Up(name); err != nil {
		t.Fatal(err)
	}
	waitState(state.Idle, 90*time.Second)
	t.Logf("ready in %s (states %v)", time.Since(t0).Round(time.Millisecond), seen)

	seen = nil
	blk := block()
	if err := rd.Write(ctx, blk, "\x1b[200~shell-please\x1b[201~"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	rd.Write(ctx, blk, "\r")
	waitState(state.Blocked, 60*time.Second)
	if _, err := os.Stat(ran); err == nil {
		t.Fatalf("the shell command ran before it was approved; screen:\n%s", screen())
	}
	sc := screen()
	if !strings.Contains(sc, "Permission required") {
		t.Errorf("blocked, but no permission prompt on screen:\n%s", sc)
	}
	t.Logf("blocked at the prompt (states %v):\n%s", seen, sc)
	time.Sleep(time.Second)
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("the shell command ran while the prompt was up")
	}

	// Enter chooses the highlighted Allow once.
	if err := rd.Write(ctx, blk, "\r"); err != nil {
		t.Fatal(err)
	}
	waitState(state.Idle, 60*time.Second)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(ran); err == nil && strings.TrimSpace(string(b)) == "hi" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("approved, but the command didn't run (states %v); screen:\n%s", seen, screen())
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("approved: ran, then idle (states %v)", seen)
}
