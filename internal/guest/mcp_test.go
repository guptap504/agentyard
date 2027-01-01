package guest

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/guptap504/agentyard/internal/harness/claude"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// mcpEnv runs ServeMCP on pipes, with an SDK client on the other end.
type mcpEnv struct {
	t      *testing.T
	b      *fakeBroker
	sess   *mcp.ClientSession
	stdinW io.WriteCloser // closing it is the harness closing our stdin
	done   chan error

	mu       sync.Mutex
	progress []*mcp.ProgressNotificationParams
}

func newMCPEnv(t *testing.T) *mcpEnv {
	b := newFakeBroker(t, testkit.ShortDir(t))
	e := newMCPEnvAt(t, b.path)
	e.b = b
	return e
}

// newMCPEnvAt serves MCP against the broker socket at sock.
func newMCPEnvAt(t *testing.T, sock string) *mcpEnv {
	e := &mcpEnv{t: t, done: make(chan error, 1)}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	e.stdinW = inW
	getenv := func(k string) string {
		switch k {
		case "AGENTYARD_SOCK":
			return sock
		case "AGENTYARD_AGENT":
			return "frontend"
		}
		return ""
	}
	go func() {
		e.done <- ServeMCP(context.Background(), MCPOptions{In: inR, Out: outW, Getenv: getenv, Version: "test", HelloTimeout: 500 * time.Millisecond})
		outW.Close()
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			e.mu.Lock()
			e.progress = append(e.progress, req.Params)
			e.mu.Unlock()
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.sess = sess
	t.Cleanup(func() { sess.Close() })
	return e
}

func (e *mcpEnv) call(ctx context.Context, name string, args any, token any, toolUseID string) (*mcp.CallToolResult, error) {
	p := &mcp.CallToolParams{Name: name, Arguments: args}
	meta := mcp.Meta{}
	if token != nil {
		meta["progressToken"] = token
	}
	if toolUseID != "" {
		meta[claude.ToolUseMeta] = toolUseID
	}
	if len(meta) > 0 {
		p.Meta = meta
	}
	return e.sess.CallTool(ctx, p)
}

func (e *mcpEnv) mustCall(name string, args any, token any, toolUseID string) *mcp.CallToolResult {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := e.call(ctx, name, args, token, toolUseID)
	if err != nil {
		e.t.Fatalf("%s: protocol error %v", name, err)
	}
	return res
}

func text(r *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

func TestMCPListTools(t *testing.T) {
	e := newMCPEnv(t)
	res, err := e.sess.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	byName := map[string]*mcp.Tool{}
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
		byName[tl.Name] = tl
	}
	// The a2a tools, the agentyard_* ones every agent has for itself, and
	// its canvas's, its results' and its browser's.
	want := append(slices.Clone(wire.MainMethods), wire.MethodCancelTask, wire.MethodCheckInbox, wire.MethodGetTask, wire.MethodListPeers, wire.MethodReply, wire.MethodSendTask,
		wire.MethodCloseTab, wire.MethodOpenTab, wire.MethodReadTab, wire.MethodRestart, wire.MethodStop,
		wire.MethodBrowserAct, wire.MethodBrowserOpen, wire.MethodBrowserRead, wire.MethodBrowserRun,
		wire.MethodCanvasRead, wire.MethodCanvasWrite, wire.MethodConnectorList, wire.MethodConnectorUse, wire.ToolPluginCheck, wire.ToolPluginTry, wire.MethodResultList, wire.MethodResultPublish)
	slices.Sort(names)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("tools = %v", names)
	}
	required := func(name string) []string {
		b, _ := json.Marshal(byName[name].InputSchema)
		var s struct {
			Required []string                   `json:"required"`
			Props    map[string]json.RawMessage `json:"properties"`
		}
		json.Unmarshal(b, &s)
		return s.Required
	}
	for name, req := range map[string][]string{
		wire.MethodSendTask: {"peer", "message"}, wire.MethodReply: {"task_id", "summary"},
		wire.MethodCancelTask: {"task_id"}, wire.MethodGetTask: nil, wire.MethodListPeers: nil,
	} {
		if got := required(name); !slices.Equal(got, req) {
			t.Errorf("%s required = %v, want %v", name, got, req)
		}
	}
	// The descriptions steer the model; keep the load-bearing parts.
	for name, must := range map[string][]string{
		wire.MethodSendTask: {"wait=true", "wait=false", "background", "a2a_cancel_task", "t-N"},
		wire.MethodGetTask:  {"t-12", "background task id", "no task_id"},
	} {
		for _, m := range must {
			if !strings.Contains(byName[name].Description, m) {
				t.Errorf("%s description lacks %q", name, m)
			}
		}
	}
	if !byName[wire.MethodListPeers].Annotations.ReadOnlyHint || byName[wire.MethodSendTask].Annotations.ReadOnlyHint {
		t.Error("read-only hints are wrong")
	}
	if got := e.sess.InitializeResult(); got == nil || got.ServerInfo == nil || got.ServerInfo.Name != "agentyard" || !strings.Contains(got.Instructions, "t-N") {
		t.Errorf("server info = %+v", got)
	}
}

func TestMCPForwardsWithProgressAndToolUseID(t *testing.T) {
	e := newMCPEnv(t)
	e.b.handle(wire.MethodSendTask, func(fc *fakeCall) (any, *wire.Error) {
		fc.progress(wire.ProgressParams{Progress: 1, Message: "task t-7 sent to backend (idle)", TaskID: "t-7"})
		fc.progress(wire.ProgressParams{Progress: 31, Message: "backend: working · task t-7 · 30s"})
		fc.progress(wire.ProgressParams{Progress: 31, Message: "same progress value again"}) // must still increase
		time.Sleep(50 * time.Millisecond)
		return wire.Task{TaskID: "t-7", Status: wire.TaskCompleted, From: "frontend", To: "backend", Summary: "done"}, nil
	})
	res := e.mustCall(wire.MethodSendTask, map[string]any{"peer": "backend", "message": "add pagination", "timeout": 600}, "tok-1", "toolu_01ABC")
	if res.IsError {
		t.Fatalf("tool error: %s", text(res))
	}
	var task wire.Task
	if err := json.Unmarshal([]byte(text(res)), &task); err != nil || task.TaskID != "t-7" || task.Summary != "done" {
		t.Errorf("result = %s (%v)", text(res), err)
	}
	calls := e.b.gotCalls()
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	var p wire.SendTaskParams
	json.Unmarshal(calls[0].Params, &p)
	if p.Peer != "backend" || p.Message != "add pagination" || p.Timeout != 600 || p.Wait != nil || p.ToolUseID != "toolu_01ABC" {
		t.Errorf("broker got %+v", p)
	}
	waitFor(t, "3 progress notifications", func() bool { e.mu.Lock(); defer e.mu.Unlock(); return len(e.progress) == 3 })
	e.mu.Lock()
	defer e.mu.Unlock()
	last := 0.0
	for i, pr := range e.progress {
		if pr.ProgressToken != "tok-1" || pr.Progress <= last {
			t.Errorf("progress %d = %+v (after %v)", i, pr, last)
		}
		last = pr.Progress
	}
	if !strings.Contains(e.progress[0].Message, "t-7") {
		t.Errorf("first progress = %q", e.progress[0].Message)
	}
	e.b.mu.Lock()
	if len(e.b.hellos) != 1 || e.b.hellos[0].Role != wire.RoleMCP || e.b.hellos[0].AgentHint != "frontend" {
		t.Errorf("hellos = %+v", e.b.hellos)
	}
	e.b.mu.Unlock()
}

func TestMCPNoTokenNoProgress(t *testing.T) {
	e := newMCPEnv(t)
	e.b.handle(wire.MethodSendTask, func(fc *fakeCall) (any, *wire.Error) {
		fc.progress(wire.ProgressParams{Progress: 1, TaskID: "t-1", Message: "sent"})
		return wire.Task{TaskID: "t-1", Status: wire.TaskCompleted}, nil
	})
	res := e.mustCall(wire.MethodSendTask, map[string]any{"peer": "backend", "message": "x", "wait": true}, nil, "")
	if res.IsError {
		t.Fatal(text(res))
	}
	time.Sleep(50 * time.Millisecond)
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.progress) != 0 {
		t.Errorf("relayed %d progress notifications without a token", len(e.progress))
	}
}

func TestMCPToolErrorsAndBadArgs(t *testing.T) {
	e := newMCPEnv(t)
	e.b.handle(wire.MethodSendTask, func(*fakeCall) (any, *wire.Error) {
		return nil, &wire.Error{Code: wire.CodeToolError, Message: `"infra" isn't one of your peers. Your peers: backend`}
	})
	res := e.mustCall(wire.MethodSendTask, map[string]any{"peer": "infra", "message": "x"}, nil, "")
	if !res.IsError || text(res) != `"infra" isn't one of your peers. Your peers: backend` {
		t.Errorf("tool error = %v %q", res.IsError, text(res))
	}
	res = e.mustCall(wire.MethodSendTask, map[string]any{"peer": "backend", "message": "x", "wait": "yes"}, nil, "")
	if !res.IsError || !strings.Contains(text(res), "invalid arguments") {
		t.Errorf("bad args: %v %q", res.IsError, text(res))
	}
	if n := len(e.b.gotCalls()); n != 1 {
		t.Errorf("bad args reached the broker (%d calls)", n)
	}
	e.b.handle(wire.MethodGetTask, func(*fakeCall) (any, *wire.Error) {
		return nil, &wire.Error{Code: wire.CodeInternal, Message: "boom"}
	})
	res = e.mustCall(wire.MethodGetTask, map[string]any{}, nil, "")
	if !res.IsError || !strings.Contains(text(res), "broker error") {
		t.Errorf("internal error: %q", text(res))
	}
}

func TestMCPBrokerDown(t *testing.T) {
	e := newMCPEnv(t)
	e.b.stop()
	start := time.Now()
	res := e.mustCall(wire.MethodListPeers, nil, "t", "")
	if !res.IsError || !strings.Contains(text(res), "unreachable") || !strings.Contains(text(res), "Nothing was sent") {
		t.Errorf("down: %q", text(res))
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %s to say the broker is down", d)
	}
	// A broker that never answers hello is down too.
	e.b.restart()
	e.b.setHello(func() (any, *wire.Error) { return nil, nil })
	res = e.mustCall(wire.MethodListPeers, nil, "t", "")
	if !res.IsError || !strings.Contains(text(res), "unreachable") || !strings.Contains(text(res), "hello") {
		t.Errorf("silent broker: %q", text(res))
	}
	// And one that refuses it.
	e.b.setHello(func() (any, *wire.Error) {
		return nil, &wire.Error{Code: wire.CodeInvalidRequest, Message: "protocol 1 isn't supported"}
	})
	res = e.mustCall(wire.MethodListPeers, nil, "t", "")
	if !res.IsError || !strings.Contains(text(res), "refused the hello: protocol 1") {
		t.Errorf("refused: %q", text(res))
	}
	// Back up: the same session works, no restart of anything.
	e.b.setHello(nil)
	res = e.mustCall(wire.MethodListPeers, nil, "t", "")
	if res.IsError {
		t.Errorf("after recovery: %q", text(res))
	}
}

func TestMCPLostMidCall(t *testing.T) {
	e := newMCPEnv(t)
	e.b.handle(wire.MethodSendTask, func(fc *fakeCall) (any, *wire.Error) {
		fc.progress(wire.ProgressParams{Progress: 1, TaskID: "t-81", Message: "task t-81 sent to backend"})
		time.Sleep(100 * time.Millisecond)
		fc.drop()
		return nil, nil
	})
	res := e.mustCall(wire.MethodSendTask, map[string]any{"peer": "backend", "message": "x"}, "p", "")
	got := text(res)
	for _, want := range []string{"outcome is unknown", "t-81", "a2a_get_task", "Don't send it again"} {
		if !res.IsError || !strings.Contains(got, want) {
			t.Errorf("lost mid-call: missing %q in %q", want, got)
		}
	}
	// Lost before the task id was known.
	e.b.handle(wire.MethodSendTask, func(fc *fakeCall) (any, *wire.Error) { fc.drop(); return nil, nil })
	res = e.mustCall(wire.MethodSendTask, map[string]any{"peer": "backend", "message": "x"}, "p", "")
	if got := text(res); !res.IsError || !strings.Contains(got, "may or may not have been created") || !strings.Contains(got, "a2a_get_task with no task_id") {
		t.Errorf("lost, no id: %q", got)
	}
	// A restarted broker (new listener on the same path) is picked up by the next call.
	e.b.restart()
	e.b.handle(wire.MethodSendTask, nil)
	res = e.mustCall(wire.MethodListPeers, nil, "p", "")
	if res.IsError {
		t.Errorf("after restart: %q", text(res))
	}
}

func TestMCPCancelForwarded(t *testing.T) {
	e := newMCPEnv(t)
	release := make(chan struct{})
	e.b.handle(wire.MethodSendTask, func(fc *fakeCall) (any, *wire.Error) {
		select {
		case <-release:
		case <-fc.gone:
		}
		return nil, nil
	})
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := e.call(ctx, wire.MethodSendTask, map[string]any{"peer": "backend", "message": "x"}, "p", "")
		errc <- err
	}()
	waitFor(t, "the call to reach the broker", func() bool { return len(e.b.gotCalls()) == 1 })
	cancel() // the SDK sends notifications/cancelled, like Esc, Ctrl-C and TaskStop
	if err := <-errc; err == nil {
		t.Error("cancelled call returned no error")
	}
	waitFor(t, "the cancel", func() bool { return len(e.b.gotCancels()) == 1 })
	if got, want := e.b.gotCancels()[0], e.b.gotCalls()[0].ID; got != want {
		t.Errorf("cancel for id %s, call was %s", got, want)
	}
	// The connection is still good.
	if res := e.mustCall(wire.MethodListPeers, nil, nil, ""); res.IsError {
		t.Errorf("after cancel: %q", text(res))
	}
	e.b.mu.Lock()
	if len(e.b.hellos) != 1 {
		t.Errorf("%d hellos: the connection should have survived the cancel", len(e.b.hellos))
	}
	e.b.mu.Unlock()
}

func TestMCPStdinCloseCancelsCalls(t *testing.T) {
	e := newMCPEnv(t)
	e.b.handle(wire.MethodSendTask, func(fc *fakeCall) (any, *wire.Error) { <-fc.gone; return nil, nil })
	go e.call(context.Background(), wire.MethodSendTask, map[string]any{"peer": "backend", "message": "x"}, "p", "")
	waitFor(t, "the call", func() bool { return len(e.b.gotCalls()) == 1 })
	e.stdinW.Close() // /exit → "Exit and stop tasks" closes the server's stdin
	select {
	case err := <-e.done:
		if err != nil {
			t.Errorf("ServeMCP: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeMCP didn't return after stdin closed")
	}
	waitFor(t, "the cancel", func() bool { return len(e.b.gotCancels()) == 1 })
}

func TestMCPConcurrentCalls(t *testing.T) {
	e := newMCPEnv(t)
	e.b.handle(wire.MethodSendTask, func(fc *fakeCall) (any, *wire.Error) {
		var p wire.SendTaskParams
		fc.m.DecodeParams(&p)
		time.Sleep(300 * time.Millisecond)
		return wire.Task{TaskID: "t-" + p.Peer, Status: wire.TaskCompleted}, nil
	})
	start := time.Now()
	var wg sync.WaitGroup
	results := make([]string, 4)
	for i, peer := range []string{"a", "b", "c", "d"} {
		wg.Go(func() {
			results[i] = text(e.mustCall(wire.MethodSendTask, map[string]any{"peer": peer, "message": "x"}, nil, ""))
		})
	}
	wg.Wait()
	if d := time.Since(start); d > 900*time.Millisecond {
		t.Errorf("4 concurrent 300 ms calls took %s: they should share the connection concurrently", d)
	}
	for i, peer := range []string{"a", "b", "c", "d"} {
		if !strings.Contains(results[i], `"t-`+peer+`"`) {
			t.Errorf("call %s got %s", peer, results[i])
		}
	}
}

// An orchestrator's tab tools name the agent; anyone else's are its own.
func TestTabToolsAgentArg(t *testing.T) {
	has := func(defs []toolDef, name string) (found, agentArg bool) {
		for _, d := range defs {
			if d.tool.Name == name {
				b, _ := json.Marshal(d.tool.InputSchema)
				var s struct {
					Props map[string]json.RawMessage `json:"properties"`
				}
				json.Unmarshal(b, &s)
				_, agentArg = s.Props["agent"]
				return true, agentArg
			}
		}
		return false, false
	}
	for _, n := range []string{wire.MethodReadTab, wire.MethodOpenTab, wire.MethodCloseTab} {
		if f, a := has(adminTools(), n); !f || !a {
			t.Errorf("orchestrator %s: listed %v, agent arg %v", n, f, a)
		}
		if f, a := has(selfTools(false), n); !f || !a {
			t.Errorf("self %s: listed %v, agent arg %v", n, f, a)
		}
		if f, a := has(selfTools(true), n); !f || a {
			t.Errorf("a subagent's %s: listed %v, agent arg %v", n, f, a)
		}
	}
	// A subagent has none of its own.
	if f, a := has(selfTools(false), wire.MethodAddSubagent); !f || a {
		t.Errorf("self add_subagent: listed %v, agent arg %v", f, a)
	}
	if f, a := has(adminTools(), wire.MethodAddSubagent); !f || !a {
		t.Errorf("orchestrator add_subagent: listed %v, agent arg %v", f, a)
	}
	for _, n := range wire.MainMethods {
		if f, _ := has(selfTools(true), n); f {
			t.Errorf("a subagent is offered %s", n)
		}
		if f, _ := has(selfTools(false), n); !f {
			t.Errorf("an agent isn't offered %s", n)
		}
	}
	for _, n := range []string{wire.MethodRestart, wire.MethodStop} {
		if _, a := has(selfTools(false), n); !a {
			t.Errorf("self %s takes no subagent", n)
		}
		if _, a := has(selfTools(true), n); a {
			t.Errorf("a subagent's %s takes an agent", n)
		}
	}
}

// Every failed call is told to the broker, whoever said no: itself, this server
// or the SDK. What worked, or was cancelled, isn't.
func TestMCPTellsWhatFailed(t *testing.T) {
	e := newMCPEnv(t)
	e.b.handle(wire.MethodListPeers, func(*fakeCall) (any, *wire.Error) { return []any{}, nil })
	e.b.handle(wire.MethodGetTask, func(*fakeCall) (any, *wire.Error) {
		return nil, &wire.Error{Code: wire.CodeToolError, Message: "no task t-9"}
	})
	hang := make(chan struct{})
	e.b.handle(wire.MethodSendTask, func(fc *fakeCall) (any, *wire.Error) {
		close(hang)
		<-fc.gone
		return nil, nil
	})
	e.mustCall(wire.MethodListPeers, map[string]any{}, nil, "")
	if r := e.mustCall(wire.MethodGetTask, map[string]any{"task_id": "t-9"}, nil, ""); text(r) != "no task t-9" {
		t.Error(text(r))
	}
	e.mustCall(wire.MethodReply, map[string]any{"task_id": 7}, nil, "")
	e.mustCall(wire.ToolPluginTry, map[string]any{}, nil, "")
	if _, err := e.call(t.Context(), "agentyard_fly", map[string]any{}, nil, ""); err == nil {
		t.Error("a tool that doesn't exist works")
	}
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-hang; cancel() }()
	_, _ = e.call(ctx, wire.MethodSendTask, map[string]any{"peer": "backend", "message": "x"}, nil, "")
	waitFor(t, "four failures", func() bool { e.b.mu.Lock(); defer e.b.mu.Unlock(); return len(e.b.failed) >= 4 })
	time.Sleep(50 * time.Millisecond)
	e.b.mu.Lock()
	defer e.b.mu.Unlock()
	got := map[string]wire.ToolFailedParams{}
	for _, f := range e.b.failed {
		got[f.Tool] = f
	}
	if len(e.b.failed) != 4 || !got[wire.MethodGetTask].Answered || got[wire.MethodGetTask].Error != "no task t-9" || got[wire.MethodReply].Answered || got[wire.MethodReply].Error == "" ||
		!strings.Contains(got["agentyard_fly"].Error, "unknown tool") || !strings.Contains(got[wire.ToolPluginTry].Error, "give path") {
		t.Errorf("%+v", e.b.failed)
	}
}

// The names told to the broker are those each kind of agent is given.
func TestToolNames(t *testing.T) {
	for _, c := range []struct {
		role, hint string
		orch, sub  bool
	}{{"", "web", false, false}, {"", "web/review", false, true}, {RoleOrchestrator, "lead", true, false}} {
		b := &bridge{role: c.role, hint: c.hint}
		NewMCPServer(b, "test")
		if want := ToolNames(c.orch, c.sub); !slices.Equal(b.tools, want) || len(want) < 15 {
			t.Errorf("%s: %q, want %q", c.hint, b.tools, want)
		}
	}
	e := newMCPEnv(t)
	e.b.handle(wire.MethodListPeers, func(*fakeCall) (any, *wire.Error) { return []any{}, nil })
	e.mustCall(wire.MethodListPeers, map[string]any{}, nil, "")
	e.b.mu.Lock()
	defer e.b.mu.Unlock()
	if !slices.Contains(e.b.hellos[0].Tools, "agentyard_add_subagent") {
		t.Errorf("the hello: %+v", e.b.hellos[0])
	}
}
