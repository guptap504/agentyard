package opencode_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/broker"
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
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/wire"
)

// placeholder is what the stub swap proxy gives the agent for its key.
const placeholder = "sk-ant-api03-smph0123456789abcdef0123456789abcdef"

// stubSwap stands in for the daemon's swap proxy: the agent gets a
// placeholder key, which the mock model takes like any other (it's on
// loopback, which OpenCode never sends through a proxy).
type stubSwap struct{ dir string }

func (s stubSwap) BindRoutes(id, prefix, file string, _ []swapproxy.Route) (string, error) {
	return prefix + "smph0123456789abcdef0123456789abcdef", nil
}
func (s stubSwap) URL() string                 { return "http://127.0.0.1:9" }
func (s stubSwap) CAFile() string              { return filepath.Join(s.dir, "ca.pem") }
func (s stubSwap) BundleFile() (string, error) { return "", fmt.Errorf("none") }

type noCheckpoints struct{}

func (noCheckpoints) Checkpoint(context.Context, string, string) (string, error) { return "", nil }

// TestITOpencodeHost runs the real pinned OpenCode with no isolation, on
// this machine, against internal/harness/mockmodel: the project's own
// opencode.json points the anthropic provider at it, and the API key is a
// placeholder from the (stub) swap proxy. It checks:
//
//   - start → ready (the plugin's start event, then the input box);
//   - a prompt typed into the pane → working → idle, by the plugin's
//     events, and the prompt confirmed;
//   - an a2a tool call from OpenCode reaching the broker (a2a_list_peers);
//   - a long a2a_send_task (wait=true to a peer that needs approval): the
//     agent stays working while the call is open (past 2 minutes with
//     AGENTYARD_IT_OPENCODE_LONG), and its result reaches the model;
//   - the brief in the model's system prompt, and the placeholder (never a
//     real key) in its x-api-key header.
//
// AGENTYARD_IT_OPENCODE_BIN names the opencode binary (the pinned one),
// AGENTYARD_IT_EXE a prebuilt agentyard (else it's built); rex must be on
// PATH. It needs no login and must never run with a real one.
func TestITOpencodeHost(t *testing.T) {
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

	const name, lead = "smtest-och", "smtest-och-l"
	home, err := os.MkdirTemp("", "smoc-") // short: socket paths must fit in 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	ws, ws2 := filepath.Join(home, "ws"), filepath.Join(home, "ws2")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(ws2, 0o755)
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

	long := os.Getenv("AGENTYARD_IT_OPENCODE_LONG") != ""
	hold := 10 * time.Second
	if long {
		hold = 150 * time.Second // past the 2 minutes other harnesses cut an MCP call at
	}
	mm := mockmodel.New(mockmodel.Script{
		Turns: []mockmodel.Turn{
			mockmodel.Say("pong one").On("ping-one"),
			mockmodel.Call("a2a_list_peers", map[string]any{}).On("peers-please"),
			mockmodel.Say("peers listed").On("peers-please"),
			mockmodel.Call("a2a_send_task", map[string]any{"peer": lead, "message": "hello lead", "wait": true}).On("slow-please"),
			mockmodel.Say("slow done").On("slow-please"),
		},
		Default: mockmodel.Say("mock reply"),
	})
	t.Cleanup(mm.Close)
	// The project's own config points the provider at the mock (OpenCode
	// reads it from the folder up, next to agentyard's global one).
	proj, _ := json.Marshal(map[string]any{"providers": map[string]any{"anthropic": map[string]any{"settings": map[string]any{"baseURL": mm.URL() + "/v1"}}}})
	os.WriteFile(filepath.Join(ws, "opencode.json"), proj, 0o644)
	t.Setenv("AGENTYARD_IT_OC_KEY", "fake-anthropic-key-for-the-it")

	meshText := fmt.Sprintf(`projects:
  %s: { path: %s, harness: opencode, isolation: none, permissions: skip, model: anthropic/claude-sonnet-5-5, instructions: "Say IT-INSTRUCTIONS-MARKER if asked.", auth: { opencode: { api_key: "env:AGENTYARD_IT_OC_KEY" } } }
  %s: { path: %s, isolation: none, approval_required: true }
peers:
  %s: [%s]
  %s: [%s]
`, name, ws, lead, ws2, name, lead, lead, name)
	mesh, err := config.ParseMesh("mesh.yaml", []byte(meshText), os.Getenv("HOME"))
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
	hh := hostdrv.Harness{
		Creds:  &creds.Projector{Home: home, Getenv: os.Getenv},
		Config: &render.Renderer{Home: home},
		Swap:   func(context.Context) (hostdrv.Swapper, error) { return stubSwap{home}, nil },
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
	typeIn := func(text string) {
		t.Helper()
		blk := block()
		if err := rd.Write(ctx, blk, "\x1b[200~"+text+"\x1b[201~"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		if err := rd.Write(ctx, blk, "\r"); err != nil {
			t.Fatal(err)
		}
	}
	dump := func() {
		for _, r := range mm.Requests() {
			t.Logf("request %s %s turn %d user %.80q tools %d results %.200s auth %s", r.API, r.Path, r.Turn, r.UserText, len(r.Tools), fmt.Sprint(r.ToolResults), r.Auth.Prefix)
		}
	}

	// 1. Start → ready.
	t0 := time.Now()
	if err := b.Up(name); err != nil {
		t.Fatal(err)
	}
	waitState(state.Idle, 90*time.Second)
	t.Logf("ready in %s (states %v)", time.Since(t0).Round(time.Millisecond), seen)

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
	r, err := mm.Wait(wctx, func(r mockmodel.Request) bool { return r.Turn == 2 })
	wcancel()
	if err != nil || !strings.Contains(fmt.Sprintf("%+v", r.ToolResults), lead) {
		dump()
		t.Fatalf("no a2a_list_peers result naming %s reached the model: %v; screen:\n%s", lead, err, screen())
	}
	waitState(state.Idle, 60*time.Second)

	// 4. A long wait=true send_task: the call stays open, the agent
	// working, until the task ends.
	seen = nil
	typeIn("slow-please")
	var task string
	deadline := time.Now().Add(60 * time.Second)
	for task == "" {
		if time.Now().After(deadline) {
			t.Fatalf("no task from OpenCode (states %v); screen:\n%s", seen, screen())
		}
		raw, _ := json.Marshal(wire.TaskIDParams{})
		res, err := b.Call(ctx, name, wire.MethodGetTask, raw, nil)
		if err == nil && strings.Contains(fmt.Sprint(res), "t-") {
			task = "t-1"
		}
		live()
		time.Sleep(200 * time.Millisecond)
	}
	end := time.Now().Add(hold)
	for time.Now().Before(end) {
		if st := live(); st != state.Working {
			t.Fatalf("while the call is open: %s (states %v); screen:\n%s", st, seen, screen())
		}
		time.Sleep(time.Second)
	}
	raw, _ := json.Marshal(wire.TaskIDParams{TaskID: task})
	if _, err := b.Call(ctx, name, wire.MethodCancelTask, raw, nil); err != nil {
		t.Fatalf("cancel %s: %v", task, err)
	}
	wctx, wcancel = context.WithTimeout(ctx, 60*time.Second)
	r, err = mm.Wait(wctx, func(r mockmodel.Request) bool {
		return r.Turn == 4 && strings.Contains(fmt.Sprintf("%+v", r.ToolResults), task)
	})
	wcancel()
	if err != nil {
		dump()
		t.Fatalf("the long call's result never reached the model: %v (states %v); screen:\n%s", err, seen, screen())
	}
	t.Logf("after %s open: result %.300s", hold, fmt.Sprint(r.ToolResults))
	waitState(state.Idle, 60*time.Second)

	// 5. Another model in the settings: the kept session moves to it at
	// the next start, and a start with the same setting changes nothing.
	parse := func(model string) *config.Mesh {
		t.Helper()
		m, err := config.ParseMesh("mesh.yaml", []byte(strings.Replace(meshText, "claude-sonnet-5-5", model, 1)), os.Getenv("HOME"))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	b.SetMesh(parse("claude-haiku-4-5"))
	for _, prompt := range []string{"other-model", "same-again"} {
		if err := b.Restart(name); err != nil {
			t.Fatal(err)
		}
		waitState(state.Idle, 60*time.Second)
		time.Sleep(time.Second)
		typeIn(prompt)
		wctx, wcancel = context.WithTimeout(ctx, 60*time.Second)
		r, err = mm.Wait(wctx, func(r mockmodel.Request) bool { return len(r.Tools) > 0 && strings.Contains(r.UserText, prompt) })
		wcancel()
		if err != nil || r.Model != "claude-haiku-4-5" {
			t.Errorf("%s: asked model %q (%v); screen:\n%s", prompt, r.Model, err, screen())
		}
		waitState(state.Idle, 60*time.Second)
	}

	// Every request carries the one conversation's id, also after the
	// restarts, and it's one OpenCode made, not one every agent shares.
	own := regexp.MustCompile(`^ses_[0-9a-f]{12}[0-9A-Za-z]{14}$`)
	ids := map[string]bool{}
	for _, r := range mm.Requests() {
		if len(r.Tools) > 0 {
			ids[r.Header.Get("X-Opencode-Session")] = true
		}
	}
	for id := range ids {
		if len(ids) != 1 || !own.MatchString(id) {
			t.Errorf("session ids sent: %v, not one OpenCode made", ids)
			break
		}
	}

	// What the model saw.
	var sawKey, sawTools, sawBrief, sawInstr, sawReal bool
	for _, r := range mm.Requests() {
		if r.API != mockmodel.APIAnthropic || r.Turn == mockmodel.TurnNone {
			continue
		}
		sawKey = sawKey || r.Auth.Is(placeholder)
		sawReal = sawReal || r.Auth.Is("fake-anthropic-key-for-the-it")
		sawTools = sawTools || slices.Contains(r.Tools, "agentyard_a2a_send_task")
		body := string(r.Body)
		sawBrief = sawBrief || (strings.Contains(body, "agentyard brief") && strings.Contains(body, lead))
		sawInstr = sawInstr || strings.Contains(body, "IT-INSTRUCTIONS-MARKER")
	}
	if !sawKey || sawReal || !sawTools || !sawBrief || !sawInstr {
		dump()
		t.Errorf("model requests: placeholder key %v, real key %v, agentyard tools %v, brief %v, instructions %v", sawKey, sawReal, sawTools, sawBrief, sawInstr)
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

// startITRex is a throwaway Rex server.
func startITRex(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "smtr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	addr := "unix://" + filepath.Join(dir, "rx.sock")
	os.WriteFile(filepath.Join(dir, "init.lua"), []byte("-- test\n"), 0o600)
	srv := exec.Command("rex", "server", "run", "--listen", addr, "--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "init.lua"))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { srv.Process.Signal(syscall.SIGTERM); srv.Wait() }) })
	deadline := time.Now().Add(10 * time.Second)
	for {
		out, _ := exec.Command("rex", "-S", addr, "--autostart=false", "api", "call", "server.status").CombinedOutput()
		if strings.Contains(string(out), "instance_id") {
			return addr
		}
		if time.Now().After(deadline) {
			t.Fatal("no Rex server")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
