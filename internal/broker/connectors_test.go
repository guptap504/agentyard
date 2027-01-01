package broker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// withService connects "notes", which reads and adds notes at a service of
// the test's; made counts the notes.
func withService(t *testing.T, h *harness) (made *atomic.Int32) {
	t.Helper()
	made = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			made.Add(1)
			fmt.Fprintf(w, "made %s", b)
			return
		}
		fmt.Fprint(w, "two notes")
	}))
	t.Cleanup(srv.Close)
	set := h.b.Connectors()
	if _, _, err := set.Add(fmt.Sprintf(`connector { name = "notes", title = "Notes", hosts = { %q }, sign_in = key {} }
tool { name = "read", access = "read", about = "Read them", run = function() return http.get(%[2]q) end }
tool { name = "add", access = "write", about = "Add a note", input = { { name = "text" } }, run = function(a) return http.post(%[2]q, { body = a.text }) end }`,
		strings.TrimPrefix(srv.URL, "http://"), srv.URL), "Notes"); err != nil {
		t.Fatal(err)
	}
	if err := set.SetKey(idOf(set, "notes"), "k-123456", ""); err != nil {
		t.Fatal(err)
	}
	return made
}

func idOf(set *connectors.Set, name string) string {
	all, _ := set.List()
	for _, x := range all {
		if strings.EqualFold(x.Called, name) {
			return x.ID
		}
	}
	return name
}

func useNote(h *harness, ctx context.Context, tool, text string) (wire.ConnectorAnswer, error) {
	in := map[string]string{}
	if text != "" {
		in["text"] = text
	}
	b, _ := json.Marshal(in)
	raw, _ := json.Marshal(wire.ConnectorUse{Connector: "notes", Tool: tool, Input: b})
	r, err := h.b.Call(ctx, "backend", wire.MethodConnectorUse, raw, nil)
	a, _ := r.(wire.ConnectorAnswer)
	return a, err
}

// asked is the question the user has open.
func asked(t *testing.T, h *harness) wire.Task {
	t.Helper()
	for range 200 {
		for _, x := range h.b.Tasks() {
			if x.Status == wire.TaskAwaitingApproval {
				return x
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the user wasn't asked")
	return wire.Task{}
}

func TestConnectors(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	made := withService(t, h)
	set, ctx := h.b.Connectors(), t.Context()

	if r := h.mustCall("backend", wire.MethodConnectorList, nil); len(r["connectors"].([]any)) != 0 || r["note"] == nil {
		t.Errorf("with none: %v", r)
	}
	if _, err := useNote(h, ctx, "read", ""); err == nil {
		t.Error("an agent used what the user didn't give it")
	}
	_ = set.SetAccess(idOf(set, "notes"), "backend", connectors.Read)
	if a, err := useNote(h, ctx, "read", ""); err != nil || a.Text != "two notes" {
		t.Errorf("read: %+v, %v", a, err)
	}
	if _, err := useNote(h, ctx, "add", "x"); err == nil || made.Load() != 0 {
		t.Errorf("it wrote with read only: %v", err)
	}

	// Asked, and yes while it waits: the answer is the call's.
	_ = set.SetAccess(idOf(set, "notes"), "backend", connectors.Ask)
	type got struct {
		a   wire.ConnectorAnswer
		err error
	}
	call := func(ctx context.Context, text string) chan got {
		c := make(chan got, 1)
		go func() { a, err := useNote(h, ctx, "add", text); c <- got{a, err} }()
		return c
	}
	c := call(ctx, "buy milk\nand bread")
	q := asked(t, h)
	d, err := h.b.TaskDetail(q.TaskID)
	if err != nil || d.Held != "approval" || !strings.Contains(d.Message, "Notes: Add a note") || !strings.Contains(d.Message, "text: \n    buy milk\n    and bread") {
		t.Errorf("the question: %+v, %v", d, err)
	}
	if made.Load() != 0 {
		t.Fatal("it was made before the yes")
	}
	if err := h.b.Approve(q.TaskID); err != nil {
		t.Fatal(err)
	}
	if g := <-c; g.err != nil || g.a.Text != "made buy milk\nand bread" || made.Load() != 1 {
		t.Errorf("after a yes: %+v, %d made", g, made.Load())
	}

	// No.
	c = call(ctx, "two")
	if err := h.b.Deny(asked(t, h).TaskID); err != nil {
		t.Fatal(err)
	}
	if g := <-c; g.err == nil || !strings.Contains(g.err.Error(), "denied") || made.Load() != 1 {
		t.Errorf("after a no: %+v", g)
	}

	// The call ends first, by its limit or because it left: the question
	// stays, once, and the answer is typed in.
	c = call(ctx, "three")
	q = asked(t, h)
	h.clk.Advance(connectorWait + time.Second)
	if g := <-c; g.err != nil || g.a.TaskID != q.TaskID || g.a.Status != wire.TaskAwaitingApproval {
		t.Errorf("after its limit: %+v", g)
	}
	if a, err := useNote(h, ctx, "add", "three"); err != nil || a.TaskID != q.TaskID {
		t.Errorf("asked again: %+v, %v", a, err)
	}
	if err := h.b.Approve(q.TaskID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the note", func() bool { return made.Load() == 2 })
	eventually(t, "its reply", func() bool {
		x, err := h.b.TaskDetail(q.TaskID)
		return err == nil && x.Status == wire.TaskCompleted && x.Summary == "made three"
	})
	// Only that one is typed: the others were their calls' answers.
	h.stop("backend", 0)
	h.advance(3 * time.Second)
	if p := h.pastes("backend"); len(p) != 1 || !strings.Contains(p[0], "made three") || !strings.Contains(p[0], q.TaskID) {
		t.Errorf("typed: %q", p)
	}
	left, leave := context.WithCancel(ctx)
	c = call(left, "four")
	q = asked(t, h)
	leave()
	if g := <-c; g.err == nil {
		t.Errorf("a call that left: %+v", g)
	}

	// The user took it away before they said yes: nothing is done.
	_ = set.SetAccess(idOf(set, "notes"), "backend", connectors.Read)
	if err := h.b.Approve(q.TaskID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it failed", func() bool {
		x, err := h.b.TaskDetail(q.TaskID)
		return err == nil && x.Status == wire.TaskFailed && strings.Contains(x.Error, "only read")
	})
	if made.Load() != 2 {
		t.Errorf("%d notes made", made.Load())
	}

	// An agent can't approve its own, by the call that approval makes.
	raw, _ := json.Marshal(map[string]any{"connector": "notes", "tool": "add", "input": map[string]any{"text": "x"}, "script": "x"})
	if _, err := h.b.Call(ctx, "backend", wire.MethodConnectorUse, raw, nil); err == nil || made.Load() != 2 {
		t.Errorf("with a script of its own: %v", err)
	}
	// Signed out, the user isn't asked about what can't be done.
	_ = set.SetAccess(idOf(set, "notes"), "backend", connectors.Ask)
	_ = set.SignOut(idOf(set, "notes"))
	if _, err := useNote(h, ctx, "add", "x"); err == nil || !strings.Contains(err.Error(), "isn't signed in") {
		t.Errorf("signed out: %v", err)
	}
	// All of it, without a question.
	_ = set.SetKey(idOf(set, "notes"), "k-123456", "")
	_ = set.SetAccess(idOf(set, "notes"), "backend", connectors.Write)
	if a, err := useNote(h, ctx, "add", "five"); err != nil || a.Text != "made five" {
		t.Errorf("allowed: %+v, %v", a, err)
	}
}

// An MCP server's tools come in short, and one with all it takes.
func TestMCPConnector(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	m := mcp.NewServer(&mcp.Implementation{Name: "notes", Version: "1"}, nil)
	m.AddTool(&mcp.Tool{Name: "notes.add", Description: "Adds one", InputSchema: json.RawMessage(`{"type":"object","properties":{"note":{"type":"object","properties":{"text":{"type":"string"}}}},"required":["note"]}`)},
		func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "added " + string(r.Params.Arguments)}}}, nil
		})
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return m }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(srv.Close)
	set := h.b.Connectors()
	src, err := set.Server(t.Context(), srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	_, id, err := set.Add(src, "Notes")
	if err != nil {
		t.Fatal(err)
	}
	if err := set.SetAccess(id, "backend", connectors.Write); err != nil {
		t.Fatal(err)
	}
	// Nobody has asked the server for its tools yet: the agent's look does.
	list := func(params any) (string, error) {
		raw, _ := json.Marshal(params)
		r, err := h.b.Call(t.Context(), "backend", wire.MethodConnectorList, raw, nil)
		b, _ := json.Marshal(r)
		return string(b), err
	}
	if got, err := list(nil); err != nil || !strings.Contains(got, `"takes":"note*"`) || strings.Contains(got, "schema\"") {
		t.Errorf("%s %v", got, err)
	}
	if got, err := list(wire.ConnectorList{Connector: "notes", Tool: "notes.add"}); err != nil || !strings.Contains(got, `"text":{"type":"string"}`) {
		t.Errorf("%s %v", got, err)
	}
	if _, err := list(wire.ConnectorList{Connector: "mail"}); err == nil {
		t.Error("one it doesn't have")
	}
	if _, err := list([]int{1}); err == nil {
		t.Error("not an object")
	}
	raw, _ := json.Marshal(wire.ConnectorUse{Connector: "Notes", Tool: "notes.add", Input: json.RawMessage(`{"note":{"text":"x"}}`)})
	r, err := h.b.Call(t.Context(), "backend", wire.MethodConnectorUse, raw, nil)
	if a, _ := r.(wire.ConnectorAnswer); err != nil || a.Text != `added {"note":{"text":"x"}}` {
		t.Errorf("%+v %v", r, err)
	}
}
