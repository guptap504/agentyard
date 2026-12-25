package mockmodel

import (
	"strings"
	"testing"
)

// claudeHeaders are what Claude Code (and opencode/pi, near enough) send.
var claudeHeaders = map[string]string{
	"x-api-key":         "sk-ant-api03-SMOL_PLACEHOLDER_abcdef",
	"anthropic-version": "2023-06-01",
	"anthropic-beta":    "claude-code-20250219,interleaved-thinking-2025-05-14",
	"User-Agent":        "claude-cli/2.1.351 (external, cli)",
	"x-app":             "cli",
}

var claudeTools = []any{
	map[string]any{"name": "Bash", "description": "Run a command", "input_schema": map[string]any{"type": "object"}},
	map[string]any{"name": "mcp__agentyard__a2a_send_task", "description": "Send a task", "input_schema": map[string]any{"type": "object"}},
}

func claudeRequest(stream bool, messages ...any) map[string]any {
	return map[string]any{
		"model":      "claude-opus-4-7",
		"max_tokens": 32000,
		"stream":     stream,
		"system": []any{
			map[string]any{"type": "text", "text": "You are Claude Code, Anthropic's official CLI for Claude."},
		},
		"tools":    claudeTools,
		"messages": messages,
		"thinking": map[string]any{"type": "enabled", "budget_tokens": 1024},
	}
}

func userBlocks(texts ...string) map[string]any {
	var c []any
	for _, t := range texts {
		c = append(c, map[string]any{"type": "text", "text": t})
	}
	return map[string]any{"role": "user", "content": c}
}

// anthropicStream folds a Messages stream into its blocks and stop reason.
func anthropicStream(t *testing.T, evs []sseEvent) (blocks []map[string]any, stop string) {
	t.Helper()
	if len(evs) == 0 || evs[0].name != "message_start" || evs[len(evs)-1].name != "message_stop" {
		t.Fatalf("stream does not run message_start … message_stop: %v", evs)
	}
	for _, e := range evs {
		m := e.obj(t)
		if m["type"] != e.name {
			t.Fatalf("event %q carries type %v", e.name, m["type"])
		}
		switch e.name {
		case "content_block_start":
			b := m["content_block"].(map[string]any)
			if b["type"] == "tool_use" {
				b["partial"] = ""
			}
			blocks = append(blocks, b)
		case "content_block_delta":
			b := blocks[int(m["index"].(float64))]
			d := m["delta"].(map[string]any)
			switch d["type"] {
			case "text_delta":
				b["text"] = b["text"].(string) + d["text"].(string)
			case "input_json_delta":
				b["partial"] = b["partial"].(string) + d["partial_json"].(string)
			}
		case "message_delta":
			stop, _ = at(m, "delta", "stop_reason").(string)
			if at(m, "usage", "output_tokens") == nil {
				t.Fatal("message_delta has no usage.output_tokens")
			}
		case "message_start":
			if at(m, "message", "usage", "input_tokens") == nil {
				t.Fatal("message_start has no usage")
			}
		}
	}
	return blocks, stop
}

func TestAnthropicToolCallThenToolResult(t *testing.T) {
	s := New(Script{Turns: []Turn{
		Call("a2a_send_task", map[string]any{"to": "backend", "message": "hi"}).On("ask backend"),
		Say("The backend says hello.").On("ask backend"),
	}})
	defer s.Close()
	url := s.URL() + "/v1/messages?beta=true"

	evs := readSSE(t, post(t, url, claudeHeaders, claudeRequest(true,
		userBlocks("<system-reminder>context</system-reminder>", "Please ask backend for a greeting."))))
	blocks, stop := anthropicStream(t, evs)
	if stop != "tool_use" || len(blocks) != 1 {
		t.Fatalf("stop %q, blocks %v", stop, blocks)
	}
	tu := blocks[0]
	if tu["type"] != "tool_use" || tu["name"] != "mcp__agentyard__a2a_send_task" || !strings.HasPrefix(tu["id"].(string), "toolu_") {
		t.Fatalf("tool_use block %v", tu)
	}
	jsonEq(t, tu["partial"].(string), `{"to":"backend","message":"hi"}`)
	r := lastRequest(t, s)
	if r.API != APIAnthropic || r.Turn != 0 || !r.Stream || r.Model != "claude-opus-4-7" ||
		r.ToolCalled != "mcp__agentyard__a2a_send_task" || len(r.Tools) != 2 || !strings.Contains(r.UserText, "ask backend") {
		t.Fatalf("request %+v", r)
	}

	// The follow-up carries the tool result, plus a reminder Claude Code adds
	// to the same user message.
	id := tu["id"].(string)
	evs = readSSE(t, post(t, url, claudeHeaders, claudeRequest(true,
		userBlocks("Please ask backend for a greeting."),
		map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "thinking", "thinking": "…", "signature": "x"},
			map[string]any{"type": "tool_use", "id": id, "name": "mcp__agentyard__a2a_send_task", "input": map[string]any{}},
		}},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": id, "content": []any{map[string]any{"type": "text", "text": "backend: hello"}}},
			map[string]any{"type": "text", "text": "<system-reminder>todo list is empty</system-reminder>"},
		}},
	)))
	blocks, stop = anthropicStream(t, evs)
	if stop != "end_turn" || len(blocks) != 1 || blocks[0]["text"] != "The backend says hello." {
		t.Fatalf("stop %q, blocks %v", stop, blocks)
	}
	r = lastRequest(t, s)
	if r.Turn != 1 || len(r.ToolResults) != 1 {
		t.Fatalf("request %+v", r)
	}
	if tr := r.ToolResults[0]; tr.CallID != id || tr.Name != "mcp__agentyard__a2a_send_task" || tr.Content != "backend: hello" || tr.IsError {
		t.Fatalf("tool result %+v", tr)
	}
	if r.UserText != "Please ask backend for a greeting." {
		t.Fatalf("user text %q", r.UserText)
	}
	if s.Remaining() != 0 {
		t.Fatalf("remaining %d", s.Remaining())
	}
}

func TestAnthropicTextWithToolAndNonStream(t *testing.T) {
	s := New(Script{Turns: []Turn{{Text: "Running it.", Tool: "Bash", Args: `{"command":"ls"}`}}})
	defer s.Close()
	m := readJSON(t, post(t, s.URL()+"/v1/messages", claudeHeaders, claudeRequest(false, map[string]any{"role": "user", "content": "list files"})), 200)
	if m["type"] != "message" || m["role"] != "assistant" || m["stop_reason"] != "tool_use" || m["model"] != "claude-opus-4-7" {
		t.Fatalf("message %v", m)
	}
	if at(m, "content", 0, "text") != "Running it." || at(m, "content", 1, "name") != "Bash" || at(m, "content", 1, "input", "command") != "ls" {
		t.Fatalf("content %v", m["content"])
	}
	if at(m, "usage", "input_tokens") == nil {
		t.Fatal("no usage")
	}
}

func TestAnthropicSideRequestsAndCountTokens(t *testing.T) {
	s := New(Script{Turns: []Turn{Say("real")}})
	defer s.Close()
	// Claude Code's quota probe and title requests declare no tools.
	req := map[string]any{"model": "claude-haiku-4-5", "max_tokens": 1, "messages": []any{map[string]any{"role": "user", "content": "quota"}}}
	m := readJSON(t, post(t, s.URL()+"/v1/messages", claudeHeaders, req), 200)
	if at(m, "content", 0, "text") != "Mock title" || lastRequest(t, s).Turn != TurnSide || s.Remaining() != 1 {
		t.Fatalf("side reply %v, turn %d", m, lastRequest(t, s).Turn)
	}
	req["output_format"] = map[string]any{"type": "json_schema", "schema": map[string]any{
		"type": "object", "properties": map[string]any{"title": map[string]any{"type": "string"}, "done": map[string]any{"type": "boolean"}},
	}}
	m = readJSON(t, post(t, s.URL()+"/v1/messages", claudeHeaders, req), 200)
	jsonEq(t, at(m, "content", 0, "text").(string), `{"title":"Mock title","done":false}`)

	m = readJSON(t, post(t, s.URL()+"/v1/messages/count_tokens?beta=true", claudeHeaders, claudeRequest(false, userBlocks("hi"))), 200)
	if n, _ := m["input_tokens"].(float64); n < 1 {
		t.Fatalf("count_tokens %v", m)
	}
	if r := lastRequest(t, s); r.API != APITokens || r.Model != "claude-opus-4-7" || r.Turn != TurnNone {
		t.Fatalf("count request %+v", r)
	}
}

func TestAnthropicErrorTurn(t *testing.T) {
	s := New(Script{Turns: []Turn{{Status: 529, Text: "Overloaded"}}})
	defer s.Close()
	m := readJSON(t, post(t, s.URL()+"/v1/messages", claudeHeaders, claudeRequest(true, userBlocks("hi"))), 529)
	if m["type"] != "error" || at(m, "error", "type") != "overloaded_error" || at(m, "error", "message") != "Overloaded" {
		t.Fatalf("error body %v", m)
	}
}

// Claude Code leaves an MCP server's tools out until the model searches
// for them: so does the mock, and the turn is kept for when it has them.
func TestAnthropicSearchesForAToolNotDeclared(t *testing.T) {
	s := New(Script{Turns: []Turn{Call("a2a_list_peers", nil).On("peers-please"), Say("listed").On("peers-please")}})
	defer s.Close()
	ask := userBlocks("peers-please")
	req := func(tool string, msgs ...any) map[string]any {
		return map[string]any{"model": "m", "max_tokens": 9, "messages": msgs, "tools": []any{map[string]any{"name": "ToolSearch", "input_schema": map[string]any{}}, map[string]any{"name": tool, "input_schema": map[string]any{}}}}
	}
	called := func(body any) string {
		readJSON(t, post(t, s.URL()+"/v1/messages", claudeHeaders, body), 200)
		return lastRequest(t, s).ToolCalled
	}
	if got := called(req("Read", ask)); got != "ToolSearch" {
		t.Fatalf("called %q first", got)
	}
	found := []any{ask, map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "a", "name": "ToolSearch", "input": map[string]any{}}}},
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "a", "content": "found"}}}}
	if got := called(req("mcp__agentyard__a2a_list_peers", found...)); got != "mcp__agentyard__a2a_list_peers" {
		t.Errorf("then called %q", got)
	}
}

// A prompt after a refused one isn't refused for it, though the request
// has both.
func TestRefusedOnlyWhenAskedLast(t *testing.T) {
	s := New(Script{Turns: []Turn{{Match: "refuse", Status: 401}, {Match: "refuse", Status: 401}, Say("pong").On("ping")}})
	defer s.Close()
	url := s.URL() + "/v1/messages"
	readJSON(t, post(t, url, claudeHeaders, claudeRequest(false, userBlocks("refuse this"))), 401)
	out := readJSON(t, post(t, url, claudeHeaders, claudeRequest(false, userBlocks("refuse this"), userBlocks("ping"))), 200)
	if at(out, "content", 0, "text") != "pong" {
		t.Errorf("answered %v", out)
	}
}

// A request that continues a thread says only what's new, as pi's do.
func TestAnthropicContinuedThread(t *testing.T) {
	s := New(Script{Turns: []Turn{Say("hi").On("hello"), Call("a2a_send_task", map[string]any{"peer": "b"}).On("ask"), Say("sent").On("ask")}})
	defer s.Close()
	next := func(prev any, m map[string]any) map[string]any {
		return map[string]any{"model": "m", "max_tokens": 9, "messages": []any{m}, "thread": map[string]any{"type": "continue", "previous_message_id": prev}}
	}
	url := s.URL() + "/v1/messages"
	first := readJSON(t, post(t, url, claudeHeaders, claudeRequest(false, userBlocks("hello"))), 200)
	call := readJSON(t, post(t, url, claudeHeaders, next(first["id"], userBlocks("ask"))), 200)
	if at(call, "content", 0, "name") != "mcp__agentyard__a2a_send_task" {
		t.Fatalf("no call: %v", call)
	}
	res := map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": at(call, "content", 0, "id"), "content": "ok"}}}
	if done := readJSON(t, post(t, url, claudeHeaders, next(call["id"], res)), 200); at(done, "content", 0, "text") != "sent" {
		t.Errorf("after the call: %v", done)
	}
	if r := lastRequest(t, s); len(r.ToolResults) != 1 || r.ToolResults[0].Name != "mcp__agentyard__a2a_send_task" || len(r.Tools) != 2 {
		t.Errorf("results %+v, tools %v", r.ToolResults, r.Tools)
	}
	readJSON(t, post(t, url, claudeHeaders, next("msg_nope", userBlocks("ask"))), 400)
}
