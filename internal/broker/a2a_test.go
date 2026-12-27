package broker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	"github.com/guptap504/agentyard/internal/a2a"
	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// The A2A HTTP endpoint end to end (PLAN.md §4.3): an httptest server in
// front of the real broker, with fake drivers and the fake Claude playing
// each agent. The broker runs on a fake clock, so the test advances it
// while the HTTP calls run in real time.

const a2aMesh = `
version: 1
projects:
  frontend: { path: $ROOT/frontend, description: "Go CLI that lists users from the API." }
  backend:  { path: $ROOT/backend, description: "Go stdlib HTTP API; owns openapi.yaml." }
  infra:    { path: $ROOT/infra, approval_required: true, description: "Terraform." }
peers:
  frontend: [backend]
a2a:
  listen: 127.0.0.1:7841
  token: env:TEST_A2A_TOKEN
  clients:
    webtool: { peers: [backend, infra] }
    ci:      { peers: [backend], token: env:TEST_CI_TOKEN }
`

const (
	webtoolToken = "test-endpoint-token"
	ciToken      = "test-ci-token"
)

type a2aHarness struct {
	*harness
	srv *httptest.Server
	a2a *a2a.Server
}

func newA2AHarness(t *testing.T) *a2aHarness {
	t.Helper()
	hub := &progress.Hub{}
	h := newHarness(t, withMesh(a2aMesh), func(_ *harness, c *Config) { c.Progress = hub })
	env := map[string]string{"TEST_A2A_TOKEN": webtoolToken, "TEST_CI_TOKEN": ciToken}
	s := a2a.New(a2a.Options{
		Backend: h.b, Dir: h.dir, Version: "test",
		Secrets: a2a.Secrets{Getenv: func(k string) string { return env[k] }},
		Events:  hub.Subscribe, Poll: 5 * time.Millisecond, KeepAlive: time.Hour,
		Audit: h.b.AuditEntry,
	})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		_ = s.Shutdown(context.Background())
		srv.Close()
	})
	return &a2aHarness{harness: h, srv: srv, a2a: s}
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// rpc posts one JSON-RPC call and returns its result or error.
func (h *a2aHarness) rpc(path, token, method string, params any) (json.RawMessage, *rpcError, int) {
	h.t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest("POST", h.srv.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("A2A-Version", "1.0")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	raw, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(raw, &out); err != nil {
		h.t.Fatalf("%s %s: not JSON-RPC (%d): %s", method, path, resp.StatusCode, raw)
	}
	return out.Result, out.Error, resp.StatusCode
}

func (h *a2aHarness) mustRPC(path, method string, params any) map[string]any {
	h.t.Helper()
	res, e, _ := h.rpc(path, webtoolToken, method, params)
	if e != nil {
		h.t.Fatalf("%s: %d %s", method, e.Code, e.Message)
	}
	var m map[string]any
	_ = json.Unmarshal(res, &m)
	return m
}

func (h *a2aHarness) get(path, token string) (int, map[string]any) {
	h.t.Helper()
	req, _ := http.NewRequest("GET", h.srv.URL+path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func userMessage(text string) map[string]any {
	return map[string]any{"role": "ROLE_USER", "messageId": "m-" + text[:min(8, len(text))], "parts": []any{map[string]any{"text": text}}}
}

func sendNow(text string) map[string]any {
	return map[string]any{"message": userMessage(text), "configuration": map[string]any{"returnImmediately": true}}
}

// path digs into decoded JSON: path(m, "status", "state").
func path(v any, keys ...string) any {
	for _, k := range keys {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}

func TestA2ADiscovery(t *testing.T) {
	h := newA2AHarness(t)

	// No token: the mesh card is public but lists nothing.
	code, card := h.get("/.well-known/agent-card.json", "")
	if code != 200 || card["name"] != "agentyard" || len(card["skills"].([]any)) != 0 || !strings.Contains(card["description"].(string), "Bearer") {
		t.Fatalf("public card = %d %v", code, card)
	}
	if path(card, "capabilities", "extendedAgentCard") != true || path(card, "securitySchemes", "bearer", "httpAuthSecurityScheme", "scheme") != "Bearer" {
		t.Errorf("public card capabilities/security = %v / %v", card["capabilities"], card["securitySchemes"])
	}
	// With the token: webtool's peers, as skills, each with its card.
	_, card = h.get("/.well-known/agent-card.json", webtoolToken)
	var skills []string
	for _, s := range card["skills"].([]any) {
		skills = append(skills, path(s, "id").(string))
	}
	if !slices.Equal(skills, []string{"backend", "infra"}) {
		t.Errorf("mesh card skills = %v", skills)
	}
	agents := path(card, "capabilities", "extensions").([]any)[0].(map[string]any)["params"].(map[string]any)["agents"].([]any)
	if c := path(agents[0], "card"); c != h.srv.URL+"/agents/backend/.well-known/agent-card.json" {
		t.Errorf("agent card link = %v", c)
	}
	// The agent's own card: its JSON-RPC interface, and its state.
	code, card = h.get("/agents/backend/.well-known/agent-card.json", webtoolToken)
	iface := card["supportedInterfaces"].([]any)[0]
	if code != 200 || card["name"] != "backend" || path(iface, "url") != h.srv.URL+"/agents/backend" || path(iface, "protocolBinding") != "JSONRPC" || path(iface, "protocolVersion") != "1.0" {
		t.Errorf("backend card = %d %v", code, card)
	}
	if card["description"] != "Go stdlib HTTP API; owns openapi.yaml." || path(card, "capabilities", "streaming") != true {
		t.Errorf("backend card = %v", card)
	}
	// Not a peer: no card (as if no such agent); no token: refused.
	if code, _ := h.get("/agents/frontend/.well-known/agent-card.json", webtoolToken); code != 404 {
		t.Errorf("frontend card for webtool = %d, want 404", code)
	}
	if code, _ := h.get("/agents/backend/.well-known/agent-card.json", ""); code != 401 {
		t.Errorf("backend card without a token = %d, want 401", code)
	}
	// ci sees only its own peers.
	_, card = h.get("/.well-known/agent-card.json", ciToken)
	if n := len(card["skills"].([]any)); n != 1 {
		t.Errorf("ci's mesh card has %d skills, want 1", n)
	}
	// GetExtendedAgentCard is the same full card.
	ext := h.mustRPC("/", "GetExtendedAgentCard", map[string]any{})
	if len(ext["skills"].([]any)) != 2 {
		t.Errorf("extended card = %v", ext)
	}
}

func TestA2ASendAndReply(t *testing.T) {
	h := newA2AHarness(t)
	h.up("backend")

	res := h.mustRPC("/agents/backend", "SendMessage", sendNow("Add a /healthz endpoint."))
	task := res["task"].(map[string]any)
	if task["id"] != "t-1" || task["contextId"] != "tr-1" || path(task, "status", "state") != "TASK_STATE_SUBMITTED" {
		t.Fatalf("SendMessage = %v", res)
	}
	if path(task, "metadata", "agentyard", "from") != "http:webtool" || task["history"] == nil {
		t.Errorf("task metadata/history = %v", task)
	}
	h.advance(2 * time.Second)

	// It was typed into backend's pane as an ordinary task from http:webtool.
	pastes := h.pastes("backend")
	if len(pastes) != 1 || !strings.HasPrefix(pastes[0], "[a2a · from http:webtool · task t-1] Add a /healthz endpoint.") {
		t.Fatalf("backend pastes = %q", pastes)
	}
	got := h.mustRPC("/agents/backend", "GetTask", map[string]any{"id": "t-1"})
	if path(got, "status", "state") != "TASK_STATE_WORKING" {
		t.Errorf("GetTask while working = %v", got["status"])
	}

	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Added GET /healthz.", "artifacts": map[string]any{"commit": "abc1234", "files": []string{"main.go"}}})
	h.stop("backend", 0)
	h.advance(time.Second)

	got = h.mustRPC("/agents/backend", "GetTask", map[string]any{"id": "t-1"})
	if path(got, "status", "state") != "TASK_STATE_COMPLETED" || path(got, "status", "message", "parts") == nil {
		t.Fatalf("GetTask after reply = %v", got)
	}
	art := got["artifacts"].([]any)[0]
	parts := path(art, "parts").([]any)
	if path(art, "artifactId") != "reply" || path(parts[0], "text") != "Added GET /healthz." || path(parts[1], "data", "commit") != "abc1234" {
		t.Errorf("reply artifact = %v", art)
	}
	// Nothing is typed back to anyone: the reply reached webtool over A2A.
	if kinds := h.auditKinds("t-1"); !slices.Contains(kinds, "reply_returned") || kinds[0] != "task_created" {
		t.Errorf("audit = %v", kinds)
	}
	es, _ := h.aud.Query(context.Background(), audit.Filter{Task: "t-1"})
	if es[0].Agent != "http:webtool" || es[0].Detail["via"] != "a2a" {
		t.Errorf("task_created audit = %+v", es[0])
	}
	// Another client can't see it; nor can backend's endpoint see infra's tasks.
	if _, e, _ := h.rpc("/", ciToken, "GetTask", map[string]any{"id": "t-1"}); e == nil || e.Code != -32001 {
		t.Errorf("ci GetTask t-1 = %v, want task not found", e)
	}

	// The router endpoint takes metadata.agent; contextId groups tasks.
	p := sendNow("And a /readyz one.")
	p["metadata"] = map[string]any{"agent": "backend"}
	p["message"].(map[string]any)["contextId"] = "tr-1"
	res = h.mustRPC("/", "SendMessage", p)
	if path(res, "task", "contextId") != "tr-1" || path(res, "task", "id") != "t-2" {
		t.Errorf("routed SendMessage = %v", res)
	}
	if _, e, _ := h.rpc("/", webtoolToken, "SendMessage", sendNow("no agent named")); e == nil || e.Code != -32602 || !strings.Contains(e.Message, "metadata.agent") {
		t.Errorf("router without metadata.agent = %v", e)
	}
	list := h.mustRPC("/", "ListTasks", map[string]any{})
	if path(list, "totalSize") != 2.0 {
		t.Errorf("ListTasks = %v", list)
	}
}

func TestA2AStream(t *testing.T) {
	h := newA2AHarness(t)
	h.up("backend")

	events := h.stream("/agents/backend", map[string]any{"message": userMessage("Run the tests and report.")})
	first := events.next(t)
	if path(first, "task", "id") != "t-1" || path(first, "task", "status", "state") != "TASK_STATE_SUBMITTED" {
		t.Fatalf("first event = %v", first)
	}
	h.advance(2 * time.Second)
	h.work("backend", "Running go test")
	h.advance(time.Second)
	// Steps and state changes come as status updates while it works. A
	// state change can carry the work's text before the delivered step's
	// own update arrives (a slow machine), so read until both are in.
	var states, texts []string
	has := func(sub string) bool {
		return slices.ContainsFunc(texts, func(s string) bool { return strings.Contains(s, sub) })
	}
	for len(texts) < 10 && !(has("delivered") && has("Running go test")) {
		ev := events.next(t)
		su := path(ev, "statusUpdate")
		if su == nil {
			t.Fatalf("event = %v", ev)
		}
		states = append(states, path(su, "status", "state").(string))
		text := path(su, "status", "message", "parts").([]any)[0].(map[string]any)["text"].(string)
		texts = append(texts, text)
	}
	if !slices.Contains(states, "TASK_STATE_WORKING") || !has("delivered") {
		t.Errorf("progress: states %v, texts %q", states, texts)
	}

	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "All 42 tests pass."})
	h.advance(time.Second)
	var art, final map[string]any
	for final == nil {
		ev := events.next(t)
		switch {
		case ev["artifactUpdate"] != nil:
			art = ev["artifactUpdate"].(map[string]any)
		case path(ev, "statusUpdate", "status", "state") == "TASK_STATE_COMPLETED":
			final = ev["statusUpdate"].(map[string]any)
		}
	}
	if art == nil || path(art, "artifact", "parts").([]any)[0].(map[string]any)["text"] != "All 42 tests pass." {
		t.Errorf("artifact = %v", art)
	}
	if events.end(t) != nil {
		t.Error("the stream went on after the final status")
	}
}

func TestA2ACancel(t *testing.T) {
	h := newA2AHarness(t)
	h.up("backend")
	h.mustRPC("/agents/backend", "SendMessage", sendNow("Refactor the router."))
	h.advance(3 * time.Second)
	h.stop("backend", 0) // the notice is typed at its next idle
	res := h.mustRPC("/agents/backend", "CancelTask", map[string]any{"id": "t-1"})
	if path(res, "status", "state") != "TASK_STATE_CANCELED" {
		t.Fatalf("CancelTask = %v", res)
	}
	h.advance(3 * time.Second)
	if p := h.pastes("backend"); len(p) != 2 || !strings.HasPrefix(p[1], "[a2a cancel · from http:webtool · task t-1]") {
		t.Errorf("backend wasn't told: %q", p)
	}
	if _, e, _ := h.rpc("/agents/backend", webtoolToken, "CancelTask", map[string]any{"id": "t-1"}); e == nil || e.Code != -32002 {
		t.Errorf("second cancel = %v, want not cancelable", e)
	}
}

func TestA2ARefusals(t *testing.T) {
	h := newA2AHarness(t)

	// ACL: frontend isn't webtool's peer.
	_, e, _ := h.rpc("/agents/frontend", webtoolToken, "SendMessage", sendNow("Change the CLI."))
	if e == nil || e.Code != -31403 || !strings.Contains(e.Message, "peers are backend, infra") {
		t.Fatalf("ACL refusal = %v", e)
	}
	if es, _ := h.aud.Query(context.Background(), audit.Filter{Kind: "guardrail"}); len(es) != 1 || es[0].Agent != "http:webtool" || es[0].Detail["limit"] != "peers" {
		t.Errorf("guardrail audit = %+v", es)
	}
	// A bad token, and none at all.
	_, e, code := h.rpc("/agents/backend", "wrong", "SendMessage", sendNow("hello"))
	if code != 401 || e == nil || e.Code != -31401 {
		t.Errorf("bad token = %d %v", code, e)
	}
	_, e, code = h.rpc("/agents/backend", "", "GetTask", map[string]any{"id": "t-1"})
	if code != 401 || e == nil || !strings.Contains(e.Message, "agentyard a2a token") {
		t.Errorf("no token = %d %v", code, e)
	}
	if es, _ := h.aud.Query(context.Background(), audit.Filter{Kind: "a2a_refused"}); len(es) != 1 {
		t.Errorf("a2a_refused audit = %d entries", len(es))
	}
	// A web page under its own name (DNS rebinding) is refused.
	req, _ := http.NewRequest("GET", h.srv.URL+"/.well-known/agent-card.json", nil)
	req.Host = "evil.example:7841"
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("foreign Host = %d", resp.StatusCode)
	}
	// Nothing was created by any of it.
	if n := len(h.b.Tasks()); n != 0 {
		t.Errorf("%d tasks", n)
	}
}

func TestA2AApproval(t *testing.T) {
	h := newA2AHarness(t)
	res := h.mustRPC("/agents/infra", "SendMessage", sendNow("Open port 443."))
	if path(res, "task", "status", "state") != "TASK_STATE_SUBMITTED" || path(res, "task", "metadata", "agentyard", "held") != "approval" {
		t.Fatalf("approval_required send = %v", res)
	}
	if msg := path(res, "task", "status", "message", "parts").([]any)[0].(map[string]any)["text"]; !strings.Contains(msg.(string), "approval") {
		t.Errorf("status message = %v", msg)
	}
	if err := h.b.Deny("t-1"); err != nil {
		t.Fatal(err)
	}
	got := h.mustRPC("/agents/infra", "GetTask", map[string]any{"id": "t-1"})
	if path(got, "status", "state") != "TASK_STATE_REJECTED" {
		t.Errorf("denied task = %v", got["status"])
	}
}

// --- SSE ---

type sseEvents struct {
	c    chan map[string]any
	done chan error
}

// stream starts SendStreamingMessage and decodes its events.
func (h *a2aHarness) stream(p string, params any) *sseEvents {
	h.t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "SendStreamingMessage", "params": params})
	req, _ := http.NewRequest("POST", h.srv.URL+p, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+webtoolToken)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		b, _ := io.ReadAll(resp.Body)
		h.t.Fatalf("stream: %s %s", ct, b)
	}
	ev := &sseEvents{c: make(chan map[string]any, 100), done: make(chan error, 1)}
	go func() {
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			data, ok := strings.CutPrefix(sc.Text(), "data: ")
			if !ok {
				continue
			}
			var m struct {
				Result map[string]any `json:"result"`
				Error  *rpcError      `json:"error"`
			}
			if err := json.Unmarshal([]byte(data), &m); err != nil || m.Error != nil {
				ev.done <- fmt.Errorf("bad event %s", data)
				return
			}
			ev.c <- m.Result
		}
		close(ev.c)
		ev.done <- sc.Err()
	}()
	return ev
}

func (e *sseEvents) next(t *testing.T) map[string]any {
	t.Helper()
	select {
	case m, ok := <-e.c:
		if !ok {
			t.Fatal("the stream ended")
		}
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no stream event")
	}
	return nil
}

// end waits for the stream to end; it returns an event if one came first.
func (e *sseEvents) end(t *testing.T) map[string]any {
	t.Helper()
	select {
	case m, ok := <-e.c:
		if ok {
			return m
		}
		return nil
	case <-time.After(5 * time.Second):
		t.Fatal("the stream didn't end")
	}
	return nil
}

// --- the official SDK's client ---

type bearer struct {
	a2aclient.PassthroughInterceptor
	token string
}

func (b bearer) Before(ctx context.Context, req *a2aclient.Request) (context.Context, any, error) {
	req.ServiceParams.Append("Authorization", "Bearer "+b.token)
	return ctx, nil, nil
}

func TestA2ASDKClient(t *testing.T) {
	h := newA2AHarness(t)
	h.up("backend")
	ctx := context.Background()

	card, err := agentcard.NewResolver(h.srv.Client()).Resolve(ctx, h.srv.URL+"/agents/backend", agentcard.WithRequestHeader("Authorization", "Bearer "+webtoolToken))
	if err != nil {
		t.Fatal(err)
	}
	if card.Name != "backend" || !card.Capabilities.Streaming {
		t.Fatalf("card = %+v", card)
	}
	client, err := a2aclient.NewFromCard(ctx, card, a2aclient.WithCallInterceptors(bearer{token: webtoolToken}), a2aclient.WithJSONRPCTransport(h.srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Destroy()

	// SendMessage, returning at once.
	res, err := client.SendMessage(ctx, &sdk.SendMessageRequest{
		Message: sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart("Bump the Go version.")),
		Config:  &sdk.SendMessageConfig{ReturnImmediately: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	task, ok := res.(*sdk.Task)
	if !ok || task.ID != "t-1" || task.Status.State != sdk.TaskStateSubmitted {
		t.Fatalf("SendMessage = %#v", res)
	}
	h.advance(2 * time.Second)
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Go 1.27 now."})
	h.advance(time.Second)
	got, err := client.GetTask(ctx, &sdk.GetTaskRequest{ID: "t-1"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.State != sdk.TaskStateCompleted || got.Artifacts[0].Parts[0].Text() != "Go 1.27 now." {
		t.Errorf("GetTask = %+v", got)
	}

	// SendStreamingMessage: the task, progress, the artifact, the end.
	h.stop("backend", 0)
	h.advance(time.Second)
	var mu sync.Mutex
	var seen []string
	done := make(chan error, 1)
	go func() {
		for ev, err := range client.SendStreamingMessage(ctx, &sdk.SendMessageRequest{Message: sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart("Now tidy go.mod."))}) {
			if err != nil {
				done <- err
				return
			}
			mu.Lock()
			switch e := ev.(type) {
			case *sdk.Task:
				seen = append(seen, "task "+string(e.Status.State))
			case *sdk.TaskStatusUpdateEvent:
				seen = append(seen, "status "+string(e.Status.State))
			case *sdk.TaskArtifactUpdateEvent:
				seen = append(seen, "artifact "+e.Artifact.Parts[0].Text())
			}
			mu.Unlock()
		}
		done <- nil
	}()
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(seen) > 0 })
	h.advance(2 * time.Second)
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return slices.Contains(seen, "status TASK_STATE_WORKING") })
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-2", "summary": "Tidied."})
	h.advance(time.Second)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream didn't end")
	}
	if seen[0] != "task TASK_STATE_SUBMITTED" || !slices.Contains(seen, "artifact Tidied.") || seen[len(seen)-1] != "status TASK_STATE_COMPLETED" {
		t.Errorf("stream = %q", seen)
	}

	// CancelTask, and the SDK's error for an ACL refusal.
	res, err = client.SendMessage(ctx, &sdk.SendMessageRequest{Message: sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart("Long job.")), Config: &sdk.SendMessageConfig{ReturnImmediately: true}})
	if err != nil {
		t.Fatal(err)
	}
	ct, err := client.CancelTask(ctx, &sdk.CancelTaskRequest{ID: res.(*sdk.Task).ID})
	if err != nil || ct.Status.State != sdk.TaskStateCanceled {
		t.Errorf("CancelTask = %+v, %v", ct, err)
	}
	other, _ := a2aclient.NewFromEndpoints(ctx, []*sdk.AgentInterface{{URL: h.srv.URL + "/agents/frontend", ProtocolBinding: sdk.TransportProtocolJSONRPC, ProtocolVersion: sdk.Version}},
		a2aclient.WithCallInterceptors(bearer{token: webtoolToken}), a2aclient.WithJSONRPCTransport(h.srv.Client()))
	_, err = other.SendMessage(ctx, &sdk.SendMessageRequest{Message: sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart("hi")), Config: &sdk.SendMessageConfig{ReturnImmediately: true}})
	if err == nil || !strings.Contains(err.Error(), "may not message") {
		t.Errorf("ACL refusal through the SDK = %v", err)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second) // a slow machine's, too
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestA2ACurlDemo runs curl against the endpoint and prints the session
// (AGENTYARD_A2A_DEMO=1 go test -run CurlDemo -v ./internal/broker).
func TestA2ACurlDemo(t *testing.T) {
	if os.Getenv("AGENTYARD_A2A_DEMO") != "1" {
		t.Skip("set AGENTYARD_A2A_DEMO=1 to print a curl session")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	h := newA2AHarness(t)
	h.up("backend")
	base := h.srv.URL
	curl := func(args ...string) string {
		cmd := exec.Command("curl", append([]string{"-sS"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("curl %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	show := func(cmdline, out string) { fmt.Printf("$ %s\n%s\n", cmdline, strings.TrimRight(out, "\n")) }
	auth := "Authorization: Bearer " + webtoolToken
	show(`curl -s -H "Authorization: Bearer $TOKEN" `+base+`/agents/backend/.well-known/agent-card.json`,
		curl("-H", auth, base+"/agents/backend/.well-known/agent-card.json"))
	send := `{"jsonrpc":"2.0","id":1,"method":"SendStreamingMessage","params":{"message":{"role":"ROLE_USER","messageId":"m1","parts":[{"text":"Add a /healthz endpoint."}]}}}`
	outc := make(chan string, 1)
	go func() {
		outc <- curl("-N", "-H", auth, "-H", "A2A-Version: 1.0", "-H", "Content-Type: application/json", "-d", send, base+"/agents/backend")
	}()
	waitFor(t, func() bool { return len(h.b.Tasks()) == 1 })
	h.advance(2 * time.Second)
	h.work("backend", "Editing main.go")
	time.Sleep(50 * time.Millisecond)
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Added GET /healthz (200 ok).", "artifacts": map[string]any{"commit": "3f2a9c1", "files": []string{"main.go", "openapi.yaml"}}})
	show(`curl -sN -H "Authorization: Bearer $TOKEN" -H 'A2A-Version: 1.0' -H 'Content-Type: application/json' -d '`+send+`' `+base+`/agents/backend`, <-outc)
	get := `{"jsonrpc":"2.0","id":2,"method":"GetTask","params":{"id":"t-1"}}`
	show(`curl -s -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '`+get+`' `+base+`/agents/backend`,
		curl("-H", auth, "-H", "Content-Type: application/json", "-d", get, base+"/agents/backend"))
	show(`curl -s -H "Authorization: Bearer wrong" -d '`+get+`' `+base+`/agents/backend`,
		curl("-H", "Authorization: Bearer wrong", "-d", get, base+"/agents/backend"))
	deny := `{"jsonrpc":"2.0","id":3,"method":"SendMessage","params":{"message":{"role":"ROLE_USER","messageId":"m2","parts":[{"text":"Change the CLI."}]}}}`
	show(`curl -s -H "Authorization: Bearer $TOKEN" -d '`+deny+`' `+base+`/agents/frontend`,
		curl("-H", auth, "-d", deny, base+"/agents/frontend"))
}

// SendMessage without returnImmediately waits for the reply (A2A's
// default), and the task goes on if the caller leaves.
func TestA2ABlockingSend(t *testing.T) {
	h := newA2AHarness(t)
	h.up("backend")
	type result struct {
		res json.RawMessage
		err *rpcError
	}
	done := make(chan result, 1)
	go func() {
		res, e, _ := h.rpc("/agents/backend", webtoolToken, "SendMessage", map[string]any{"message": userMessage("What's the Go version?")})
		done <- result{res, e}
	}()
	waitFor(t, func() bool { return len(h.b.Tasks()) == 1 })
	h.advance(2 * time.Second)
	select {
	case <-done:
		t.Fatal("returned before the reply")
	case <-time.After(50 * time.Millisecond):
	}
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Go 1.27."})
	var r result
	select {
	case r = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the blocking send didn't return")
	}
	var m map[string]any
	_ = json.Unmarshal(r.res, &m)
	if r.err != nil || path(m, "task", "status", "state") != "TASK_STATE_COMPLETED" || path(m, "task", "artifacts") == nil {
		t.Fatalf("blocking SendMessage = %s %v", r.res, r.err)
	}
}
