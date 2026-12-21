package agy_test

import (
	"context"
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
	"github.com/guptap504/agentyard/internal/harness/agy"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/wire"
)

// stubSwap stands in for the daemon's swap proxy: the agent gets a
// placeholder key, which the mock model takes like any other (its URL is
// plain http, so the proxy variables don't apply).
type stubSwap struct{ dir string }

func (s stubSwap) BindRoutes(id, prefix, file string, _ []swapproxy.Route) (string, error) {
	return prefix + "smph0123456789abcdef0123456789abcdef", nil
}
func (s stubSwap) URL() string                 { return "http://127.0.0.1:9" }
func (s stubSwap) CAFile() string              { return filepath.Join(s.dir, "ca.pem") }
func (s stubSwap) BundleFile() (string, error) { return "", fmt.Errorf("none") }

// TestITAgyHost runs the real pinned agy with no isolation, on this
// machine, against internal/harness/mockmodel: GOOGLE_GEMINI_BASE_URL
// points agy at it, the API key is a fake placeholder, and modelProvider
// gemini comes from agentyard's --settings. It checks:
//
//   - start → ready (agy's own status, the start's blocked flash
//     ignored);
//   - a prompt typed into the pane → working → idle, by hooks and OSC;
//   - an a2a tool call from agy reaching the broker (a2a_list_peers);
//   - a wait=true a2a_send_task running as an agy background task: the
//     agent is waiting while the call is open, past agy's 3 minute cancel of a foreground call
//     when AGENTYARD_IT_AGY_LONG is set, and its result starts a new turn.
//
// AGENTYARD_IT_AGY_BIN names the agy binary (the pinned one, e.g. from
// agentyard setup), AGENTYARD_IT_EXE a prebuilt agentyard (else it's
// built); rex must be on PATH. Never run it with a real login:
// it needs none.
func TestITAgyHost(t *testing.T) {
	bin := os.Getenv("AGENTYARD_IT_AGY_BIN")
	if bin == "" || runtime.GOOS == "windows" {
		t.Skip("AGENTYARD_IT_AGY_BIN names no agy binary (or Windows: no live test)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	out, err := exec.Command(bin, "--gemini_dir="+t.TempDir(), "--version").Output()
	if err != nil || !strings.HasPrefix(agy.Version, strings.TrimSpace(string(out))+"-") {
		t.Fatalf("%s is agy %q (%v), not the pinned %s", bin, out, err, agy.Version)
	}

	const name, lead = "smtest-agyh", "smtest-agyh-l"
	home, err := os.MkdirTemp("", "smth-") // short: socket paths must fit in 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	ws, ws2 := filepath.Join(home, "ws"), filepath.Join(home, "ws2")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(ws2, 0o755)
	os.MkdirAll(filepath.Join(home, "runtime", "bin"), 0o755)
	if err := os.Symlink(bin, filepath.Join(home, "runtime", "bin", "agy")); err != nil {
		t.Fatal(err)
	}
	exe := os.Getenv("AGENTYARD_IT_EXE") // a prebuilt agentyard, else built here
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
	spec.HostLauncher = exe // as the daemon does: the launch runs this agentyard
	t.Cleanup(func() { spec.HostLauncher = prev })

	long := os.Getenv("AGENTYARD_IT_AGY_LONG") != ""
	bgDelay := 5 * time.Second
	if long {
		bgDelay = 200 * time.Second // past agy's own 3 min cancel of a foreground MCP call
	}
	mm := mockmodel.New(mockmodel.Script{
		Turns: []mockmodel.Turn{
			mockmodel.Say("pong one").On("ping-one"),
			// agy adds a toolSummary argument to every tool.
			mockmodel.Call("a2a_list_peers", map[string]any{"toolSummary": "peers"}).On("peers-please"),
			mockmodel.Say("peers listed").On("peers-please"),
			mockmodel.Call("a2a_send_task", map[string]any{"toolSummary": "ask lead", "peer": lead, "message": "hello lead", "wait": true}).On("bg-please"),
		},
		Default: mockmodel.Say("mock reply"),
	})
	t.Cleanup(mm.Close)
	// The Rex server's environment is the agent's (a kept variable: the
	// login shell can't change it).
	t.Setenv("GOOGLE_GEMINI_BASE_URL", mm.URL())
	t.Setenv("AGENTYARD_IT_AGY_KEY", "fake-gemini-key-for-the-it")

	mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf(`projects:
  %s: { path: %s, harness: agy, isolation: none, permissions: skip, model: gemini-3.1-pro, auth: { agy: { api_key: "env:AGENTYARD_IT_AGY_KEY" } } }
  %s: { path: %s, isolation: none, approval_required: true }
peers:
  %s: [%s]
  %s: [%s]
`, name, ws, lead, ws2, name, lead, lead, name)), os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	rx := startITRex(t)
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	rd := rex.New(rex.WithServer(rx.addr))
	hh := hostdrv.Harness{
		Creds: &creds.Projector{Home: home, Getenv: os.Getenv},
		Swap:  func(context.Context) (hostdrv.Swapper, error) { return stubSwap{home}, nil },
	}
	b, err := broker.New(broker.Config{
		Dir: home, Mesh: mesh, TZ: "UTC", Rex: rd, Audit: aud, Checkpoints: noCheckpoints{},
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
	screen := func() string {
		id, ok, _ := rd.FindSession(ctx, name)
		if !ok {
			return "(no session)"
		}
		wins, _ := rd.Layout(ctx, id)
		for _, w := range wins {
			for _, blk := range w.Blocks {
				if c, err := rd.Capture(ctx, blk); err == nil {
					return plain(c.VT)
				}
			}
		}
		return "(no block)"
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
	typeIn := func(text string) {
		t.Helper()
		blk := block()
		if err := rd.Write(ctx, blk, text); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		if err := rd.Write(ctx, blk, "\r"); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Start → ready.
	t0 := time.Now()
	if err := b.Up(name); err != nil {
		t.Fatal(err)
	}
	waitState(state.Idle, 90*time.Second)
	t.Logf("ready in %s (states %v)", time.Since(t0).Round(time.Millisecond), seen)
	if slices.Contains(seen, state.Blocked) {
		t.Errorf("the start's blocked flash was reported: %v", seen)
	}

	// 2. A typed prompt → working → idle.
	seen = nil
	typeIn("ping-one")
	waitState(state.Working, 30*time.Second)
	waitState(state.Idle, 60*time.Second)
	if _, err := mm.Wait(ctx, func(r mockmodel.Request) bool { return strings.Contains(r.UserText, "ping-one") }); err != nil {
		t.Fatal(err)
	}
	t.Logf("typed prompt: states %v", seen)

	// 3. An a2a tool call reaches the broker, and its result the model.
	typeIn("peers-please")
	wctx, wcancel := context.WithTimeout(ctx, 60*time.Second)
	r, err := mm.Wait(wctx, func(r mockmodel.Request) bool { return r.Turn == 2 }) // "peers listed": after the call
	wcancel()
	if err != nil || !strings.Contains(fmt.Sprintf("%+v", r.ToolResults), lead) {
		for _, r := range mm.Requests() {
			t.Logf("request turn %d user %.60q tools %d results %+v", r.Turn, r.UserText, len(r.Tools), r.ToolResults)
		}
		t.Fatalf("no a2a_list_peers result naming %s reached the model: %v; screen:\n%s", lead, err, screen())
	}
	t.Logf("a2a_list_peers result: %.200s", fmt.Sprint(r.ToolResults))
	waitState(state.Idle, 60*time.Second)

	// 4. A wait=true send_task is an agy background task: the agent waits
	// on it, with no time limit, and its result starts a new turn.
	seen = nil
	typeIn("bg-please")
	var task string
	deadline := time.Now().Add(60 * time.Second)
	for task == "" {
		if time.Now().After(deadline) {
			t.Fatalf("no task from agy (states %v); screen:\n%s", seen, screen())
		}
		raw, _ := json.Marshal(wire.TaskIDParams{})
		res, err := b.Call(ctx, name, wire.MethodGetTask, raw, nil)
		if err == nil && strings.Contains(fmt.Sprint(res), "t-") {
			task = "t-1"
		}
		live()
		time.Sleep(200 * time.Millisecond)
	}
	waitState(state.Waiting, 60*time.Second)
	t.Logf("background: states %v", seen)
	end := time.Now().Add(bgDelay)
	for time.Now().Before(end) {
		if st := live(); st != state.Waiting {
			t.Fatalf("while the background call is open: %s (states %v); screen:\n%s", st, seen, screen())
		}
		time.Sleep(time.Second)
	}
	raw, _ := json.Marshal(wire.TaskIDParams{TaskID: task})
	if _, err := b.Call(ctx, name, wire.MethodCancelTask, raw, nil); err != nil {
		t.Fatalf("cancel %s: %v", task, err)
	}
	wctx, wcancel = context.WithTimeout(ctx, 60*time.Second)
	cancelled := time.Now()
	r, err = mm.Wait(wctx, func(r mockmodel.Request) bool {
		return r.Time.After(cancelled) && r.Turn != mockmodel.TurnSide && strings.Contains(r.UserText+fmt.Sprintf("%+v", r.ToolResults), task)
	})
	wcancel()
	if err != nil {
		for _, r := range mm.Requests() {
			t.Logf("request %s turn %d user %.400q results %.300s", r.Time.Format("15:04:05.000"), r.Turn, r.UserText, fmt.Sprintf("%+v", r.ToolResults))
		}
		t.Fatalf("the background call's result never reached the model: %v (states %v); screen:\n%s", err, seen, screen())
	}
	t.Logf("background result after %s: user %.300q results %.300s", bgDelay, r.UserText, fmt.Sprintf("%+v", r.ToolResults))
	waitState(state.Idle, 60*time.Second)
	t.Logf("background done: states %v", seen)

	// What the model saw.
	var sawKey, sawTools bool
	for _, r := range mm.Requests() {
		if r.API == mockmodel.APIGemini && r.Auth.Is("AIzasmph0123456789abcdef0123456789abcdef") {
			sawKey = true
		}
		if slices.ContainsFunc(r.Tools, func(s string) bool { return strings.Contains(s, "a2a_send_task") }) {
			sawTools = true
		}
	}
	if !sawKey || !sawTools {
		t.Errorf("model requests: placeholder key %v, agentyard tools %v", sawKey, sawTools)
	}
	entries, _ := aud.Query(ctx, audit.Filter{Agent: name})
	var kinds []string
	for _, e := range entries {
		k := e.Kind
		if ev, ok := e.Detail["event"].(string); ok {
			k += ":" + ev
		}
		kinds = append(kinds, k)
	}
	t.Logf("audit: %v", kinds)
}
