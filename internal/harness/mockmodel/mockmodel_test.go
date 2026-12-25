package mockmodel

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func chatSay(t *testing.T, s *Server, prompt string) (string, Request) {
	t.Helper()
	m := readJSON(t, post(t, s.URL()+"/v1/chat/completions", nil,
		chatRequest(false, map[string]any{"role": "user", "content": prompt})), 200)
	text, _ := at(m, "choices", 0, "message", "content").(string)
	return text, lastRequest(t, s)
}

func TestScriptOrderMatchAndDefault(t *testing.T) {
	s := New(Script{Turns: []Turn{
		Say("for alpha").On("alpha"),
		Say("any one"),
		Say("for alpha again").On("alpha"),
	}})
	defer s.Close()
	for _, c := range []struct {
		prompt, want string
		turn         int
	}{
		{"beta", "any one", 1},              // turn 0 doesn't match; the first unused that fits wins
		{"alpha", "for alpha", 0},           //
		{"beta", "mock reply", TurnDefault}, // nothing left fits
		{"alpha", "for alpha again", 2},     //
		{"alpha", "mock reply", TurnDefault},
	} {
		got, r := chatSay(t, s, c.prompt)
		if got != c.want || r.Turn != c.turn {
			t.Fatalf("%q: got %q turn %d, want %q turn %d", c.prompt, got, r.Turn, c.want, c.turn)
		}
	}
	if s.Remaining() != 0 {
		t.Fatal("turns left")
	}
}

func TestSideRequestsAndIncludeToolless(t *testing.T) {
	toolless := map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": "hi"}}}
	s := New(Script{Turns: []Turn{Say("scripted")}, Side: Say("custom side")})
	defer s.Close()
	m := readJSON(t, post(t, s.URL()+"/v1/chat/completions", nil, toolless), 200)
	if at(m, "choices", 0, "message", "content") != "custom side" || s.Remaining() != 1 {
		t.Fatalf("side %v", m)
	}
	s2 := New(Script{Turns: []Turn{Say("scripted")}, IncludeToolless: true})
	defer s2.Close()
	m = readJSON(t, post(t, s2.URL()+"/v1/chat/completions", nil, toolless), 200)
	if at(m, "choices", 0, "message", "content") != "scripted" || lastRequest(t, s2).Turn != 0 {
		t.Fatalf("toolless %v", m)
	}
}

func TestToolResolution(t *testing.T) {
	c := &conv{tools: []tool{{name: "Bash"}, {name: "mcp__agentyard__a2a_send_task"}, {name: "slow_echo", ns: "mcp__other"}, {name: "x_reply_y"}}}
	for want, full := range map[string]string{
		"Bash":                    "Bash",
		"a2a_send_task":           "mcp__agentyard__a2a_send_task",
		"slow_echo":               "mcp__other__slow_echo",
		"mcp__other__slow_echo":   "mcp__other__slow_echo",
		"reply":                   "x_reply_y",
		"not_declared":            "not_declared",
		"mcp__agentyard__a2a_sen": "mcp__agentyard__a2a_send_task",
	} {
		if got := c.resolve(want).full(); got != full {
			t.Errorf("resolve(%q) = %q, want %q", want, got, full)
		}
	}
}

func TestRequestLogRedactsCredentials(t *testing.T) {
	s := New(Script{})
	defer s.Close()
	post(t, s.URL()+"/v1/chat/completions", map[string]string{
		"Authorization":       "Bearer sk-real-looking-secret-123",
		"X-Api-Key":           "another-secret-value",
		"Proxy-Authorization": "Basic dXNlcjpwYXNz",
		"X-Custom":            "kept",
	}, chatRequest(false, map[string]any{"role": "user", "content": "hi"})).Body.Close()
	r := lastRequest(t, s)
	if r.Header.Get("Authorization") != "Bearer sk-real-…" || r.Header.Get("X-Api-Key") != "another-…" ||
		r.Header.Get("Proxy-Authorization") != "Basic dX…" || r.Header.Get("X-Custom") != "kept" {
		t.Fatalf("headers %v", r.Header)
	}
	if r.Auth.Header != "Authorization" || r.Auth.Scheme != "Bearer" || r.Auth.Prefix != "sk-real-" ||
		!r.Auth.Is("sk-real-looking-secret-123") || r.Auth.Is("sk-real-") {
		t.Fatalf("auth %+v", r.Auth)
	}
	if bytes.Contains(r.Body, []byte("secret")) || r.Method != "POST" || r.Path != "/v1/chat/completions" || r.Time.IsZero() {
		t.Fatalf("request %+v", r)
	}
	// No credential at all.
	post(t, s.URL()+"/v1/chat/completions", nil, chatRequest(false)).Body.Close()
	if a := lastRequest(t, s).Auth; a.Header != "" || a.Is("") {
		t.Fatalf("auth %+v", a)
	}
}

func TestDelayStreamsHeadFirst(t *testing.T) {
	const delay = 300 * time.Millisecond
	s := New(Script{Turns: []Turn{Say("slow reply").After(delay)}})
	defer s.Close()
	start := time.Now()
	resp := post(t, s.URL()+"/v1/messages", claudeHeaders, claudeRequest(true, userBlocks("hi")))
	defer resp.Body.Close()
	br := bufio.NewReader(resp.Body)
	line, err := br.ReadString('\n')
	if err != nil || line != "event: message_start\n" {
		t.Fatalf("first line %q %v", line, err)
	}
	if time.Since(start) >= delay {
		t.Fatal("message_start waited for the delay")
	}
	rest, _ := io.ReadAll(br)
	if time.Since(start) < delay || !strings.Contains(string(rest), "slow") {
		t.Fatalf("content came after %v: %s", time.Since(start), rest)
	}
}

func TestCancelDuringDelay(t *testing.T) {
	s := New(Script{Turns: []Turn{Say("never").After(5 * time.Second)}})
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	b, _ := json.Marshal(chatRequest(true, map[string]any{"role": "user", "content": "hi"}))
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.URL()+"/v1/chat/completions", bytes.NewReader(b))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	// The role chunk is out before the delay, so the harness sees a stream start.
	line, _ := bufio.NewReader(resp.Body).ReadString('\n')
	if !strings.Contains(line, `"role":"assistant"`) {
		t.Fatalf("first chunk %q", line)
	}
	cancel()
	resp.Body.Close()
	wctx, wcancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer wcancel()
	if _, err := s.Wait(wctx, func(r Request) bool { return r.Canceled }); err != nil {
		t.Fatalf("no canceled request: %v", err)
	}
}

func TestWaitSeesLaterRequests(t *testing.T) {
	s := New(Script{})
	defer s.Close()
	b, _ := json.Marshal(chatRequest(false, map[string]any{"role": "user", "content": "the magic word"}))
	go func() {
		time.Sleep(50 * time.Millisecond)
		if resp, err := http.Post(s.URL()+"/v1/chat/completions", "application/json", bytes.NewReader(b)); err == nil {
			resp.Body.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := s.Wait(ctx, func(r Request) bool { return strings.Contains(r.UserText, "magic") })
	if err != nil || r.API != APIChat {
		t.Fatalf("wait: %v %+v", err, r)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel2()
	if _, err := s.Wait(ctx2, func(Request) bool { return false }); err == nil {
		t.Fatal("wait for nothing returned")
	}
}

func TestBodyEncodings(t *testing.T) {
	s := New(Script{Default: Say("decoded")})
	defer s.Close()
	b, _ := json.Marshal(chatRequest(false, map[string]any{"role": "user", "content": "zipped"}))
	var zb bytes.Buffer
	zw := gzip.NewWriter(&zb)
	zw.Write(b)
	zw.Close()
	m := readJSON(t, post(t, s.URL()+"/v1/chat/completions", map[string]string{"Content-Encoding": "gzip"}, zb.Bytes()), 200)
	if at(m, "choices", 0, "message", "content") != "decoded" || lastRequest(t, s).UserText != "zipped" {
		t.Fatalf("gzip %v", m)
	}
	// zstd (Copilot's and Codex's ChatGPT paths) has no stdlib decoder.
	readJSON(t, post(t, s.URL()+"/v1/responses", map[string]string{"Content-Encoding": "zstd"}, []byte{0x28, 0xb5, 0x2f, 0xfd}), 415)
	if r := lastRequest(t, s); !strings.Contains(r.Err, "zstd") || r.Turn != TurnNone {
		t.Fatalf("zstd request %+v", r)
	}
	readJSON(t, post(t, s.URL()+"/v1/messages", nil, "not json"), 400)
	if r := lastRequest(t, s); r.Err == "" {
		t.Fatal("bad JSON not recorded")
	}
}

func TestModelsAndUnknownPaths(t *testing.T) {
	s := New(Script{Models: []string{"gpt-mock", "claude-mock"}})
	defer s.Close()
	get := func(path string, hdr map[string]string) *http.Response {
		req, _ := http.NewRequest(http.MethodGet, s.URL()+path, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	m := readJSON(t, get("/v1/models", map[string]string{"Authorization": "Bearer x"}), 200)
	if m["object"] != "list" || at(m, "data", 0, "id") != "gpt-mock" || at(m, "data", 1, "type") != "model" || m["has_more"] != false {
		t.Fatalf("models %v", m)
	}
	m = readJSON(t, get("/v1/models/claude-mock", claudeHeaders), 200)
	if m["id"] != "claude-mock" {
		t.Fatalf("model %v", m)
	}
	m = readJSON(t, get("/v1beta/models", agyHeaders), 200)
	if at(m, "models", 1, "name") != "models/claude-mock" {
		t.Fatalf("gemini models %v", m)
	}
	if r := lastRequest(t, s); r.API != APIModels {
		t.Fatalf("request %+v", r)
	}
	readJSON(t, get("/api/hello", nil), 404)
	if r := lastRequest(t, s); r.API != "" || r.Path != "/api/hello" {
		t.Fatalf("unknown %+v", r)
	}
}

func TestListenRejectsBadArgs(t *testing.T) {
	if _, err := Listen("127.0.0.1:0", Script{Turns: []Turn{{Tool: "x", Args: "{nope"}}}); err == nil {
		t.Fatal("bad args accepted")
	}
	s, err := Listen("0.0.0.0:0", Script{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !strings.HasPrefix(s.URL(), "http://127.0.0.1:") {
		t.Fatalf("url %q", s.URL())
	}
	s.Close() // twice is fine
}

func TestTurnHelpers(t *testing.T) {
	c := Call("t", map[string]int{"n": 1}).On("m").After(time.Second)
	if c.Tool != "t" || c.Args != `{"n":1}` || c.Match != "m" || c.Delay != time.Second {
		t.Fatalf("%+v", c)
	}
	if Call("t", `{"a":1}`).Args != `{"a":1}` || Call("t", nil).Args != "" || Call("t", json.RawMessage(`{}`)).Args != "{}" {
		t.Fatal("Call args")
	}
	if got := strings.Join(words("a bb  c"), "|"); got != "a| bb| | c" {
		t.Fatalf("words %q", got)
	}
}

// Claude Code drops a tool call, and its result, whose id is in its
// conversation already: one that it continues with another server than the one
// that began it.
func TestIDsAreOneServersOwn(t *testing.T) {
	seen := map[string]bool{}
	for range 3 {
		s := New(Script{})
		for range 3 {
			id := s.id("toolu")
			if seen[id] || len(id) > 64 {
				t.Errorf("id %s", id)
			}
			seen[id] = true
		}
		s.Close()
	}
}
