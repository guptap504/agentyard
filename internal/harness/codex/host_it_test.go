package codex_test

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
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/checkpoint"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver"
	hostdrv "github.com/guptap504/agentyard/internal/driver/host"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/harness/codex"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// itPlaceholder is what stubSwap binds: the key Codex holds and sends.
const itPlaceholder = "sk-smph0123456789abcdef0123456789abcdef"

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

// TestITCodexHost runs the real pinned Codex with no isolation, on this
// machine, against internal/harness/mockmodel, in API key mode: auth.json
// holds the swap proxy's placeholder, and the openai_base_url already in
// the agent's config.toml (which agentyard's merge keeps) points Codex at
// the mock, over its Responses WebSocket (AGENTYARD_IT_CODEX_HTTPS: over
// HTTPS POST). It checks:
//
//   - start → ready, by Codex's window title alone (no hook at launch);
//   - a prompt typed into the pane → working → idle;
//   - a task from a peer typed in by the broker (bracketed paste + Enter),
//     answered with a2a_reply;
//   - an a2a tool call reaching the broker (a2a_list_peers);
//   - a long wait=true a2a_send_task: the agent waits while the call is
//     open (past Codex's 300 s default tool timeout when
//     AGENTYARD_IT_CODEX_LONG is set), and the cancel's result reaches the
//     model;
//   - the brief reaching the model (SessionStart's additionalContext), and
//     only the placeholder, never the key, in its auth header.
//
// AGENTYARD_IT_CODEX_BIN names the codex binary (the pinned one),
// AGENTYARD_IT_EXE a prebuilt agentyard (else it's built); rex must be on
// PATH. Never run it with a real login: it needs none.
func TestITCodexHost(t *testing.T) {
	bin := os.Getenv("AGENTYARD_IT_CODEX_BIN")
	if bin == "" || runtime.GOOS == "windows" {
		t.Skip("AGENTYARD_IT_CODEX_BIN names no codex binary (or Windows: no live test)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	vh := t.TempDir()
	vcmd := exec.Command(bin, "--version")
	vcmd.Env = append(os.Environ(), "CODEX_HOME="+vh)
	out, err := vcmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "codex-cli "+codex.Version {
		t.Fatalf("%s is %q (%v), not the pinned Codex %s", bin, out, err, codex.Version)
	}

	const name, lead = "smtest-cxh", "smtest-cxh-l"
	home, err := os.MkdirTemp(os.Getenv("AGENTYARD_IT_DIR"), "smth-") // short: socket paths must fit in 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("AGENTYARD_IT_KEEP") == "" {
		t.Cleanup(func() { os.RemoveAll(home) })
	}
	ws, ws2 := filepath.Join(home, "ws"), filepath.Join(home, "ws2")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(ws2, 0o755)
	os.MkdirAll(filepath.Join(home, "runtime", "bin"), 0o755)
	if err := os.Symlink(bin, filepath.Join(home, "runtime", "bin", "codex")); err != nil {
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

	hold := 75 * time.Second // past a minute
	if os.Getenv("AGENTYARD_IT_CODEX_LONG") != "" {
		hold = 320 * time.Second // past Codex's 300 s default MCP tool timeout
	}
	mm := mockmodel.New(mockmodel.Script{
		Turns: []mockmodel.Turn{
			// A quota answer: over the WebSocket Codex doesn't ask again.
			mockmodel.Turn{Status: 429, Text: "You have hit the mock usage limit"}.On("refuse-please"),
			mockmodel.Say("pong one").On("ping-one"),
			mockmodel.Call("a2a_reply", map[string]any{"task_id": "t-1", "summary": "done from codex"}).On("task-please"),
			mockmodel.Say("replied").On("task-please"),
			mockmodel.Call("a2a_list_peers", nil).On("peers-please"),
			mockmodel.Say("peers listed").On("peers-please"),
			mockmodel.Call("a2a_send_task", map[string]any{"peer": lead, "message": "hello lead", "wait": true}).On("long-please"),
			mockmodel.Say("long done").On("long-please"),
		},
		Default:   mockmodel.Say("mock reply"),
		WebSocket: os.Getenv("AGENTYARD_IT_CODEX_HTTPS") == "",
	})
	t.Cleanup(mm.Close)
	const realKey = "sk-it-the-real-key-never-in-the-agent"
	t.Setenv("AGENTYARD_IT_CODEX_KEY", realKey)

	mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf(`projects:
  %s: { path: %s, harness: codex, isolation: none, permissions: skip, model: gpt-mock, instructions: "AGENTYARD-IT-INSTRUCTIONS", auth: { codex: { api_key: "env:AGENTYARD_IT_CODEX_KEY" } } }
  %s: { path: %s, isolation: none, approval_required: true }
peers:
  %s: [%s]
  %s: [%s]
`, name, ws, lead, ws2, name, lead, lead, name)), os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(mesh, name)
	if err != nil {
		t.Fatal(err)
	}
	// What Codex itself would keep in its config: the mock as its OpenAI
	// base URL.
	cx := codex.ConfigDir(s.StateDir(home))
	os.MkdirAll(cx, 0o700)
	os.WriteFile(filepath.Join(cx, codex.ConfigFile), []byte(fmt.Sprintf("openai_base_url = %q\n", mm.URL()+"/v1")), 0o600)

	rx := startITRex(t)
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	rd := rex.New(rex.WithServer(rx.addr))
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
	screen := func() string {
		blk := block()
		if blk == "" {
			return "(no block)"
		}
		c, err := rd.Capture(ctx, blk)
		if err != nil {
			return err.Error()
		}
		return testkit.Plain(c.VT)
	}
	dump := func() {
		for _, r := range mm.Requests() {
			t.Logf("request %s %s ws=%v turn %d user %.80q tools %d results %.200s", r.API, r.Path, r.WebSocket, r.Turn, r.UserText, len(r.Tools), fmt.Sprint(r.ToolResults))
		}
	}
	waitState := func(want state.State, d time.Duration) {
		t.Helper()
		deadline := time.Now().Add(d)
		for live() != want {
			if time.Now().After(deadline) {
				dump()
				t.Fatalf("not %s after %s (states %v); screen:\n%s", want, d, seen, screen())
			}
			time.Sleep(20 * time.Millisecond)
		}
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
	call := func(from, method string, params any) wire.Task {
		t.Helper()
		raw, _ := json.Marshal(params)
		res, err := b.Call(ctx, from, method, raw, nil)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		out, _ := json.Marshal(res)
		var task wire.Task
		json.Unmarshal(out, &task)
		return task
	}
	modelSaw := func(what string, d time.Duration, f func(mockmodel.Request) bool) mockmodel.Request {
		t.Helper()
		wctx, wcancel := context.WithTimeout(ctx, d)
		defer wcancel()
		r, err := mm.Wait(wctx, f)
		if err != nil {
			dump()
			t.Fatalf("the model never saw %s: %v (states %v); screen:\n%s", what, err, seen, screen())
		}
		return r
	}

	// Every title Codex sets, for the log.
	var titles []string
	var tmu sync.Mutex
	go func() {
		for ctx.Err() == nil {
			if id, ok, _ := rd.FindSession(ctx, name); ok {
				stop, err := rd.Watch(ctx, id, func(ev driver.Event) {
					if ev.Kind == driver.EventTitle {
						tmu.Lock()
						titles = append(titles, time.Now().Format("15:04:05.000")+" "+ev.Title)
						tmu.Unlock()
					}
				})
				if err == nil {
					t.Cleanup(stop)
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	t.Cleanup(func() {
		tmu.Lock()
		defer tmu.Unlock()
		if len(titles) > 12 { // a spinner's frames are many
			titles = append(titles[:12], fmt.Sprintf("… %d more", len(titles)-12))
		}
		t.Logf("titles: %q", titles)
	})

	// 1. Start → ready, by its title.
	t0 := time.Now()
	if err := b.Up(name); err != nil {
		t.Fatal(err)
	}
	waitState(state.Idle, 90*time.Second)
	t.Logf("ready in %s (states %v); screen:\n%s", time.Since(t0).Round(time.Millisecond), seen, screen())
	if slices.Contains(seen, state.Blocked) {
		t.Errorf("blocked at the start: %v", seen)
	}
	b2, _ := os.ReadFile(filepath.Join(cx, codex.AuthFile))
	if strings.Contains(string(b2), realKey) || !strings.Contains(string(b2), itPlaceholder) {
		t.Errorf("auth.json: %s", b2)
	}

	// 2. A typed prompt → working → idle.
	seen = nil
	typeIn("ping-one")
	waitState(state.Working, 30*time.Second)
	waitState(state.Idle, 60*time.Second)
	modelSaw("ping-one", 10*time.Second, func(r mockmodel.Request) bool { return strings.Contains(r.UserText, "ping-one") })
	t.Logf("typed prompt: states %v", seen)

	// 3. A task from the peer, typed in by the broker.
	no := false
	if tk := call(lead, wire.MethodSendTask, wire.SendTaskParams{Peer: name, Message: "task-please", Wait: &no}); tk.TaskID != "t-1" {
		t.Fatalf("send_task = %+v", tk)
	}
	deadline := time.Now().Add(90 * time.Second)
	for {
		tk := call(lead, wire.MethodGetTask, wire.TaskIDParams{TaskID: "t-1"})
		if tk.Status == wire.TaskCompleted {
			if !strings.Contains(tk.Summary, "done from codex") {
				t.Errorf("t-1 = %+v", tk)
			}
			break
		}
		if time.Now().After(deadline) || tk.Status == wire.TaskFailed {
			dump()
			t.Fatalf("t-1 %+v (states %v); screen:\n%s", tk, seen, screen())
		}
		live()
		time.Sleep(250 * time.Millisecond)
	}
	waitState(state.Idle, 60*time.Second)

	// 3b. A task whose turn the service refuses fails, and says why.
	seen = nil
	if tk := call(lead, wire.MethodSendTask, wire.SendTaskParams{Peer: name, Message: "refuse-please", Wait: &no}); tk.TaskID != "t-2" {
		t.Fatalf("send_task = %+v", tk)
	}
	deadline = time.Now().Add(120 * time.Second)
	for {
		tk := call(lead, wire.MethodGetTask, wire.TaskIDParams{TaskID: "t-2"})
		if tk.Status == wire.TaskFailed {
			t.Logf("refused: %+v", tk)
			if !strings.Contains(tk.Error, "429") {
				t.Errorf("t-2 doesn't say why: %+v", tk)
			}
			break
		}
		if time.Now().After(deadline) {
			dump()
			t.Fatalf("t-2 %+v (states %v); screen:\n%s", tk, seen, screen())
		}
		live()
		time.Sleep(250 * time.Millisecond)
	}

	// 4. An a2a tool call reaches the broker, and its result the model.
	typeIn("peers-please")
	r := modelSaw("a2a_list_peers' result", 60*time.Second, func(r mockmodel.Request) bool {
		return strings.Contains(r.UserText, "peers-please") && strings.Contains(fmt.Sprint(r.ToolResults), lead)
	})
	t.Logf("a2a_list_peers result: %.200s", fmt.Sprint(r.ToolResults))
	waitState(state.Idle, 60*time.Second)

	// 5. A long wait=true send_task: open until cancelled. Codex runs it
	// in its turn (no background tasks), so the agent is working.
	seen = nil
	typeIn("long-please")
	modelSaw("long-please", 30*time.Second, func(r mockmodel.Request) bool { return strings.Contains(r.UserText, "long-please") })
	waitState(state.Working, 30*time.Second)
	end := time.Now().Add(hold)
	for time.Now().Before(end) {
		if st := live(); st != state.Working {
			t.Fatalf("while the call is open: %s (states %v); screen:\n%s", st, seen, screen())
		}
		time.Sleep(time.Second)
	}
	var task string
	for _, tk := range []string{"t-3", "t-4"} {
		if g := call(lead, wire.MethodGetTask, wire.TaskIDParams{TaskID: tk}); g.TaskID != "" && g.Status != wire.TaskCompleted {
			task = tk
		}
	}
	if task == "" {
		t.Fatal("no open task from Codex")
	}
	cancelled := time.Now()
	call(name, wire.MethodCancelTask, wire.TaskIDParams{TaskID: task})
	r = modelSaw("the long call's result", 60*time.Second, func(r mockmodel.Request) bool {
		return r.Time.After(cancelled) && strings.Contains(r.UserText, "long-please") && strings.Contains(fmt.Sprint(r.ToolResults), task)
	})
	t.Logf("long call after %s: %.300s", hold, fmt.Sprint(r.ToolResults))
	waitState(state.Idle, 60*time.Second)

	// What the model saw.
	var sawPH, sawKey, sawTools, sawBrief, sawInstr, sawWS bool
	for _, r := range mm.Requests() {
		if r.API != mockmodel.APIResponses {
			continue
		}
		sawPH = sawPH || r.Auth.Is(itPlaceholder)
		sawKey = sawKey || r.Auth.Is(realKey)
		sawWS = sawWS || r.WebSocket
		sawTools = sawTools || slices.ContainsFunc(r.Tools, func(s string) bool { return strings.Contains(s, "a2a_send_task") })
		sawBrief = sawBrief || strings.Contains(string(r.Body), "agentyard brief")
		sawInstr = sawInstr || strings.Contains(string(r.Body), "AGENTYARD-IT-INSTRUCTIONS")
	}
	t.Logf("model: placeholder %v, websocket %v, tools %v, brief %v, instructions %v", sawPH, sawWS, sawTools, sawBrief, sawInstr)
	if !sawPH || sawKey || !sawTools || !sawBrief || !sawInstr {
		dump()
		t.Errorf("model requests: placeholder %v, the real key %v, agentyard tools %v, brief %v, instructions %v", sawPH, sawKey, sawTools, sawBrief, sawInstr)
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
