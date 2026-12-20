package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/guptap504/agentyard/internal/testpath"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/wire"
)

// fakeBackend stands in for the broker: it records sends and keeps tasks.
type fakeBackend struct {
	mu    sync.Mutex
	mesh  *config.Mesh
	tasks []wire.Task
}

func (f *fakeBackend) Mesh() *config.Mesh {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mesh
}

func (f *fakeBackend) ExternalCards(string) []registry.Card {
	d := "the API"
	return []registry.Card{{Address: "backend", Name: "backend", Kind: "project", State: "idle", Harness: "claude", Description: &d}}
}

func (f *fakeBackend) SendExternal(principal, peer, message, _ string) (wire.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := wire.Task{TaskID: "t-" + string(rune('1'+len(f.tasks))), Status: wire.TaskSubmitted, From: principal, To: peer, Message: message, Trace: "tr-1"}
	f.tasks = append(f.tasks, t)
	return t, nil
}

func (f *fakeBackend) ExternalTask(principal, id string) (wire.Task, <-chan struct{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.tasks {
		if t.TaskID == id && t.From == principal {
			return t, make(chan struct{}), nil
		}
	}
	return wire.Task{}, nil, &extErr{"not_found"}
}

func (f *fakeBackend) ExternalTasks(string) []wire.Task {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]wire.Task(nil), f.tasks...)
}

func (f *fakeBackend) CancelExternal(principal, id string) (wire.Task, error) {
	t, _, err := f.ExternalTask(principal, id)
	return t, err
}

type extErr struct{ code string }

func (e *extErr) Error() string        { return e.code }
func (e *extErr) ExternalCode() string { return e.code }

func meshWith(t *testing.T, a2aYAML string) *config.Mesh {
	t.Helper()
	m, err := config.ParseMesh("mesh.yaml", []byte("version: 1\nprojects:\n  backend: { path: /tmp/backend }\n  frontend: { path: /tmp/frontend }\n"+a2aYAML), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

type testServer struct {
	t   *testing.T
	be  *fakeBackend
	srv *httptest.Server
	s   *Server
	now time.Time
	mu  sync.Mutex
}

func newTestServer(t *testing.T, a2aYAML string, env map[string]string) *testServer {
	t.Helper()
	ts := &testServer{t: t, be: &fakeBackend{mesh: meshWith(t, a2aYAML)}, now: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)}
	ts.s = New(Options{
		Backend: ts.be, Dir: t.TempDir(), Version: "test",
		Secrets: Secrets{Getenv: func(k string) string { return env[k] }},
		Now:     ts.clock,
	})
	ts.srv = httptest.NewServer(ts.s.Handler())
	t.Cleanup(ts.srv.Close)
	return ts
}

func (ts *testServer) clock() time.Time {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.now
}

func (ts *testServer) tick(d time.Duration) {
	ts.mu.Lock()
	ts.now = ts.now.Add(d)
	ts.mu.Unlock()
}

func (ts *testServer) do(method, path string, hdr map[string]string, body string) (int, http.Header, string) {
	ts.t.Helper()
	req, _ := http.NewRequest(method, ts.srv.URL+path, strings.NewReader(body))
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := ts.srv.Client().Do(req)
	if err != nil {
		ts.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

const sendBody = `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"configuration":{"returnImmediately":true},"message":{"role":"ROLE_USER","messageId":"m1","parts":[{"text":"hi"}]}}}`

func rpcCode(t *testing.T, body string) int {
	t.Helper()
	var r struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatalf("not JSON: %s", body)
	}
	if r.Error == nil {
		return 0
	}
	return r.Error.Code
}

const basicA2A = `a2a:
  listen: 127.0.0.1:7841
  token: env:TOK
  clients:
    webtool: { peers: [backend] }
`

func auth(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

func TestAuth(t *testing.T) {
	ts := newTestServer(t, basicA2A, map[string]string{"TOK": "secret"})
	if code, h, body := ts.do("POST", "/agents/backend", nil, sendBody); code != 401 || h.Get("WWW-Authenticate") == "" || rpcCode(t, body) != codeUnauthenticated {
		t.Errorf("no token = %d %s", code, body)
	}
	if code, _, _ := ts.do("POST", "/agents/backend", auth("nope"), sendBody); code != 401 {
		t.Errorf("bad token = %d", code)
	}
	code, _, body := ts.do("POST", "/agents/backend", auth("secret"), sendBody)
	if code != 200 || rpcCode(t, body) != 0 || !strings.Contains(body, `"TASK_STATE_SUBMITTED"`) {
		t.Fatalf("good token = %d %s", code, body)
	}
	if ts.be.tasks[0].From != "http:webtool" || ts.be.tasks[0].To != "backend" || ts.be.tasks[0].Message != "hi" {
		t.Errorf("sent %+v", ts.be.tasks[0])
	}
	// Too many bad tokens are refused without checking.
	for range 12 {
		ts.do("GET", "/agents/backend/.well-known/agent-card.json", auth("guess"), "")
	}
	if code, _, _ := ts.do("GET", "/agents/backend/.well-known/agent-card.json", auth("guess"), ""); code != 429 {
		t.Errorf("after many bad tokens = %d, want 429", code)
	}
}

// Several clients share the endpoint token: the header picks one; a
// client with its own token is identified by it.
func TestClientIdentity(t *testing.T) {
	ts := newTestServer(t, `a2a:
  listen: 127.0.0.1:7841
  token: env:TOK
  clients:
    webtool: { peers: [backend] }
    dash:    { peers: [backend] }
    ci:      { peers: [backend], token: env:CI }
`, map[string]string{"TOK": "shared", "CI": "ci-secret"})
	code, _, body := ts.do("POST", "/agents/backend", auth("shared"), sendBody)
	if code != 400 || !strings.Contains(body, ClientHeader) {
		t.Errorf("shared token, no header = %d %s", code, body)
	}
	h := auth("shared")
	h[ClientHeader] = "dash"
	if code, _, body := ts.do("POST", "/agents/backend", h, sendBody); code != 200 {
		t.Errorf("shared token as dash = %d %s", code, body)
	}
	h[ClientHeader] = "ci"
	if code, _, _ := ts.do("POST", "/agents/backend", h, sendBody); code != 403 {
		t.Errorf("shared token claiming ci = %d, want 403", code)
	}
	if code, _, _ := ts.do("POST", "/agents/backend", auth("ci-secret"), sendBody); code != 200 {
		t.Errorf("ci's own token = %d", code)
	}
	var from []string
	for _, tk := range ts.be.tasks {
		from = append(from, tk.From)
	}
	if strings.Join(from, ",") != "http:dash,http:ci" {
		t.Errorf("senders = %v", from)
	}
}

func TestRateLimit(t *testing.T) {
	ts := newTestServer(t, basicA2A+"  limits: { requests_per_minute: 6, burst: 2 }\n", map[string]string{"TOK": "secret"})
	get := func() int {
		code, _, _ := ts.do("GET", "/agents/backend/.well-known/agent-card.json", auth("secret"), "")
		return code
	}
	if a, b := get(), get(); a != 200 || b != 200 {
		t.Fatalf("burst = %d %d", a, b)
	}
	code, h, body := ts.do("GET", "/agents/backend/.well-known/agent-card.json", auth("secret"), "")
	if code != 429 || h.Get("Retry-After") != "10" || !strings.Contains(body, "6 requests a minute") {
		t.Errorf("third = %d %q %s", code, h.Get("Retry-After"), body)
	}
	ts.tick(10 * time.Second) // one more token
	if get() != 200 {
		t.Error("no token after 10 s")
	}
}

func TestBodyLimit(t *testing.T) {
	ts := newTestServer(t, basicA2A+"  limits: { max_body_kb: 1 }\n", map[string]string{"TOK": "secret"})
	big := strings.Replace(sendBody, `"hi"`, `"`+strings.Repeat("x", 2048)+`"`, 1)
	code, _, body := ts.do("POST", "/agents/backend", auth("secret"), big)
	if code != 413 || !strings.Contains(body, "1 KiB") {
		t.Errorf("big body = %d %s", code, body)
	}
	if len(ts.be.tasks) != 0 {
		t.Error("a task was created")
	}
}

func TestCORS(t *testing.T) {
	ts := newTestServer(t, basicA2A, map[string]string{"TOK": "secret"})
	h := auth("secret")
	h["Origin"] = "http://localhost:3000"
	if code, hdr, _ := ts.do("POST", "/agents/backend", h, sendBody); code != 403 || hdr.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("no cors list: %d %q", code, hdr.Get("Access-Control-Allow-Origin"))
	}

	ts = newTestServer(t, basicA2A+"  cors: [http://localhost:3000]\n", map[string]string{"TOK": "secret"})
	code, hdr, _ := ts.do("OPTIONS", "/agents/backend", map[string]string{"Origin": "http://localhost:3000", "Access-Control-Request-Method": "POST"}, "")
	if code != 204 || hdr.Get("Access-Control-Allow-Origin") != "http://localhost:3000" || !strings.Contains(hdr.Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Errorf("preflight = %d %v", code, hdr)
	}
	if code, hdr, _ := ts.do("POST", "/agents/backend", h, sendBody); code != 200 || hdr.Get("Access-Control-Allow-Origin") != "http://localhost:3000" {
		t.Errorf("allowed origin = %d %v", code, hdr)
	}
	h["Origin"] = "https://evil.example"
	if code, _, _ := ts.do("POST", "/agents/backend", h, sendBody); code != 403 {
		t.Errorf("other origin = %d", code)
	}
}

func TestVersionsAndHosts(t *testing.T) {
	ts := newTestServer(t, basicA2A, map[string]string{"TOK": "secret"})
	old := `{"jsonrpc":"2.0","id":1,"method":"message/send","params":{}}`
	if _, _, body := ts.do("POST", "/agents/backend", auth("secret"), old); rpcCode(t, body) != codeMethodNotFound || !strings.Contains(body, "use SendMessage") {
		t.Errorf("0.3 method = %s", body)
	}
	h := auth("secret")
	h["A2A-Version"] = "0.3"
	if _, _, body := ts.do("POST", "/agents/backend", h, sendBody); rpcCode(t, body) != codeVersionNotSupported {
		t.Errorf("A2A-Version 0.3 = %s", body)
	}
	h["A2A-Version"] = "1.0"
	if _, _, body := ts.do("POST", "/agents/backend", h, sendBody); rpcCode(t, body) != 0 {
		t.Errorf("A2A-Version 1.0 = %s", body)
	}
	for _, host := range []string{"localhost", "[::1]:7841", "127.0.0.1"} {
		h["Host"] = host
		if code, _, _ := ts.do("GET", "/.well-known/agent-card.json", h, ""); code != 200 {
			t.Errorf("Host %s = %d", host, code)
		}
	}
	h["Host"] = "attacker.example"
	if code, _, _ := ts.do("GET", "/.well-known/agent-card.json", h, ""); code != http.StatusMisdirectedRequest {
		t.Errorf("Host attacker.example = %d", code)
	}
}

// The listen address must be loopback unless allow_remote, and even then
// every call needs the token.
func TestNonLoopback(t *testing.T) {
	_, err := config.ParseMesh("mesh.yaml", []byte("version: 1\na2a:\n  listen: 0.0.0.0:7841\n"), "/home/me")
	if err == nil || !strings.Contains(err.Error(), "allow_remote") {
		t.Fatalf("0.0.0.0 without allow_remote: %v", err)
	}
	for _, addr := range []string{"0.0.0.0:0", ":0", "192.168.1.10:7841"} {
		if _, err := Listen(&config.A2A{Listen: addr}); err == nil || !strings.Contains(err.Error(), "not loopback") {
			t.Errorf("Listen(%s) = %v", addr, err)
		}
	}
	ln, err := Listen(&config.A2A{Listen: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()

	ts := newTestServer(t, "a2a:\n  listen: 0.0.0.0:7841\n  allow_remote: true\n  token: env:TOK\n  clients:\n    webtool: { peers: [backend] }\n", map[string]string{"TOK": "secret"})
	h := map[string]string{"Host": "devbox.lan:7841"}
	if code, _, _ := ts.do("POST", "/agents/backend", h, sendBody); code != 401 {
		t.Errorf("remote without a token = %d, want 401", code)
	}
	h["Authorization"] = "Bearer secret"
	code, _, body := ts.do("GET", "/agents/backend/.well-known/agent-card.json", h, "")
	if code != 200 || !strings.Contains(body, "http://devbox.lan:7841/agents/backend") {
		t.Errorf("remote card = %d %s", code, body)
	}
}

func TestStreamLimit(t *testing.T) {
	ts := newTestServer(t, basicA2A+"  limits: { max_streams: 1 }\n", map[string]string{"TOK": "secret"})
	stream := `{"jsonrpc":"2.0","id":1,"method":"SendStreamingMessage","params":{"message":{"role":"ROLE_USER","messageId":"m1","parts":[{"text":"hi"}]}}}`
	req, _ := http.NewRequest("POST", ts.srv.URL+"/agents/backend", strings.NewReader(stream))
	req.Header.Set("Authorization", "Bearer secret")
	resp, err := ts.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 128)
	if _, err := io.ReadAtLeast(resp.Body, buf, 64); err != nil || !bytes.Contains(buf, []byte("data:")) {
		t.Fatalf("first stream: %q %v", buf, err)
	}
	if code, _, body := ts.do("POST", "/agents/backend", auth("secret"), stream); code != 429 || !strings.Contains(body, "max_streams") {
		t.Errorf("second stream = %d %s", code, body)
	}
	resp.Body.Close()
	_ = ts.s.Shutdown(context.Background())
}

func TestEnsureToken(t *testing.T) {
	dir := t.TempDir()
	tok, gen, err := EnsureToken(context.Background(), dir, &config.A2A{}, Secrets{})
	if err != nil || !gen || !strings.HasPrefix(tok, "agentyard-a2a-") || len(tok) < 50 {
		t.Fatalf("EnsureToken = %q %v %v", tok, gen, err)
	}
	fi, err := os.Stat(TokenFile(dir))
	if err != nil || (testpath.UnixModes && fi.Mode().Perm() != 0o600) {
		t.Fatalf("token file: %v %v", fi.Mode(), err)
	}
	if di, _ := os.Stat(filepath.Dir(TokenFile(dir))); testpath.UnixModes && di.Mode().Perm() != 0o700 {
		t.Errorf("secrets dir mode %v", di.Mode())
	}
	again, gen, err := EnsureToken(context.Background(), dir, &config.A2A{}, Secrets{})
	if err != nil || gen || again != tok {
		t.Errorf("second EnsureToken = %q %v %v", again, gen, err)
	}
	// An explicit ref is read, never generated.
	_, _, err = EnsureToken(context.Background(), dir, &config.A2A{Token: &config.SecretRef{Scheme: "file", Name: filepath.Join(dir, "missing")}}, Secrets{})
	if err == nil {
		t.Error("a missing explicit token file was generated")
	}
	got, _, _ := EnsureToken(context.Background(), dir, &config.A2A{Token: &config.SecretRef{Scheme: "env", Name: "X"}}, Secrets{Getenv: func(string) string { return " env-tok \n" }})
	if got != "env-tok" {
		t.Errorf("env token = %q", got)
	}
}

// The token never reaches the log.
func TestTokenNotLogged(t *testing.T) {
	var buf bytes.Buffer
	var mu sync.Mutex
	be := &fakeBackend{mesh: meshWith(t, basicA2A)}
	s := New(Options{Backend: be, Dir: t.TempDir(), Secrets: Secrets{Getenv: func(string) string { return "topsecret-value" }},
		Log: newTestLogger(&buf, &mu)})
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	for _, tok := range []string{"topsecret-value", "wrong-guess-value"} {
		req, _ := http.NewRequest("POST", srv.URL+"/agents/backend", strings.NewReader(sendBody))
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Contains(buf.String(), "topsecret") || strings.Contains(buf.String(), "wrong-guess") {
		t.Errorf("a token was logged:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "bad token") || !strings.Contains(buf.String(), "sent t-1") {
		t.Errorf("log = %s", buf.String())
	}
}

type lockedWriter struct {
	w  io.Writer
	mu *sync.Mutex
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func newTestLogger(w io.Writer, mu *sync.Mutex) *slog.Logger {
	return slog.New(slog.NewJSONHandler(lockedWriter{w, mu}, &slog.HandlerOptions{Level: slog.LevelDebug}))
}
