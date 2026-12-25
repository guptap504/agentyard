package mockmodel

import (
	"net/http"
	"strings"
	"testing"
)

var codexHeaders = map[string]string{
	"Authorization": "Bearer SMOL_PLACEHOLDER_codexkey",
	"Accept":        "text/event-stream",
	"originator":    "codex_cli_rs",
	"User-Agent":    "codex_cli_rs/0.179.0",
	"session_id":    "0199-mock",
}

var codexTools = []any{
	map[string]any{"type": "function", "name": "shell", "parameters": map[string]any{"type": "object"}, "strict": false},
	map[string]any{"type": "custom", "name": "apply_patch", "format": map[string]any{"type": "grammar"}},
	map[string]any{"type": "namespace", "name": "mcp__agentyard", "tools": []any{
		map[string]any{"type": "function", "name": "slow_echo", "parameters": map[string]any{"type": "object"}},
	}},
	map[string]any{"type": "web_search"},
}

func inputText(role, text string) map[string]any {
	kind := "input_text"
	if role == "assistant" {
		kind = "output_text"
	}
	return map[string]any{"type": "message", "role": role, "content": []any{map[string]any{"type": kind, "text": text}}}
}

func codexRequest(input ...any) map[string]any {
	return map[string]any{
		"model":               "gpt-mock",
		"instructions":        "You are Codex.",
		"input":               input,
		"tools":               codexTools,
		"tool_choice":         "auto",
		"parallel_tool_calls": false,
		"reasoning":           map[string]any{"effort": "medium"},
		"store":               false,
		"stream":              true,
		"include":             []any{"reasoning.encrypted_content"},
		"prompt_cache_key":    "0199-mock",
	}
}

// codexPreamble is what Codex puts before the user's prompt.
func codexPreamble() []any {
	return []any{
		inputText("developer", "<permissions instructions>…</permissions instructions>"),
		inputText("user", "<environment_context><cwd>/workspace</cwd></environment_context>"),
	}
}

// responsesStream checks a Responses event stream and returns its
// completed output items.
func responsesStream(t *testing.T, evs []sseEvent) []any {
	t.Helper()
	if len(evs) < 3 || evs[0].name != "response.created" || evs[len(evs)-1].name != "response.completed" {
		t.Fatalf("stream does not run response.created … response.completed: %v", evs)
	}
	var done []any
	text := ""
	for i, e := range evs {
		m := e.obj(t)
		if m["type"] != e.name {
			t.Fatalf("event %q carries type %v", e.name, m["type"])
		}
		if m["sequence_number"] != float64(i) {
			t.Fatalf("event %d sequence_number %v", i, m["sequence_number"])
		}
		switch e.name {
		case "response.created":
			if at(m, "response", "id") == nil || at(m, "response", "model") != "gpt-mock" || at(m, "response", "created_at") == nil {
				t.Fatalf("created %v", m)
			}
		case "response.output_text.delta":
			if m["item_id"] == nil {
				t.Fatal("delta without item_id")
			}
			text += m["delta"].(string)
		case "response.output_item.done":
			done = append(done, m["item"])
		case "response.completed":
			if at(m, "response", "usage", "input_tokens") == nil || at(m, "response", "status") != "completed" {
				t.Fatalf("completed %v", m)
			}
			if out, _ := at(m, "response", "output").([]any); len(out) != len(done) {
				t.Fatalf("completed output %v, items done %v", out, done)
			}
		}
	}
	for _, it := range done {
		if at(it, "type") == "message" && at(it, "content", 0, "text") != text {
			t.Fatalf("deltas %q, final %v", text, it)
		}
	}
	return done
}

func TestResponsesNamespacedToolCallThenOutput(t *testing.T) {
	s := New(Script{Turns: []Turn{
		Call("mcp__agentyard__slow_echo", `{"text":"hi","seconds":1}`).On("echo hi"),
		Say("Echoed hi.").On("echo hi"),
	}})
	defer s.Close()
	url := s.URL() + "/v1/responses"

	in := append(codexPreamble(), inputText("user", "please echo hi"))
	items := responsesStream(t, readSSE(t, post(t, url, codexHeaders, codexRequest(in...))))
	if len(items) != 1 {
		t.Fatalf("items %v", items)
	}
	fc := items[0]
	if at(fc, "type") != "function_call" || at(fc, "name") != "slow_echo" || at(fc, "namespace") != "mcp__agentyard" {
		t.Fatalf("function call %v", fc)
	}
	jsonEq(t, at(fc, "arguments").(string), `{"text":"hi","seconds":1}`)
	r := lastRequest(t, s)
	if r.ToolCalled != "mcp__agentyard__slow_echo" || r.Turn != 0 || !strings.Contains(r.UserText, "please echo hi") ||
		!strings.Contains(r.UserText, "environment_context") || strings.Contains(r.UserText, "permissions") {
		t.Fatalf("request %+v", r)
	}
	if strings.Join(r.Tools, ",") != "shell,apply_patch,mcp__agentyard__slow_echo,web_search" {
		t.Fatalf("tools %v", r.Tools)
	}
	if !r.Auth.Is("SMOL_PLACEHOLDER_codexkey") || r.Auth.Scheme != "Bearer" || r.Header.Get("Authorization") != "Bearer SMOL_PLA…" {
		t.Fatalf("auth %+v, header %q", r.Auth, r.Header.Get("Authorization"))
	}

	// Codex sends the whole history back (store=false), with the call's output.
	callID := at(fc, "call_id").(string)
	in = append(in,
		map[string]any{"type": "reasoning", "summary": []any{}, "encrypted_content": "xyz"},
		map[string]any{"type": "function_call", "name": "slow_echo", "namespace": "mcp__agentyard", "arguments": `{"text":"hi"}`, "call_id": callID},
		map[string]any{"type": "function_call_output", "call_id": callID, "output": "hi"},
	)
	items = responsesStream(t, readSSE(t, post(t, url, codexHeaders, codexRequest(in...))))
	if len(items) != 1 || at(items[0], "type") != "message" || at(items[0], "content", 0, "text") != "Echoed hi." {
		t.Fatalf("items %v", items)
	}
	r = lastRequest(t, s)
	if r.Turn != 1 || len(r.ToolResults) != 1 || r.ToolResults[0].CallID != callID || r.ToolResults[0].Name != "slow_echo" || r.ToolResults[0].Content != "hi" {
		t.Fatalf("request %+v", r)
	}
}

func TestResponsesCustomToolAndStructuredOutput(t *testing.T) {
	s := New(Script{Turns: []Turn{Call("apply_patch", `"*** Begin Patch\n*** End Patch"`)}})
	defer s.Close()
	url := s.URL() + "/v1/responses"
	items := responsesStream(t, readSSE(t, post(t, url, codexHeaders, codexRequest(inputText("user", "patch it")))))
	if at(items[0], "type") != "custom_tool_call" || at(items[0], "name") != "apply_patch" || at(items[0], "input") != "*** Begin Patch\n*** End Patch" {
		t.Fatalf("custom call %v", items)
	}

	// The hidden title request: no tools, a JSON schema output.
	title := map[string]any{"model": "gpt-mock", "stream": true, "input": []any{inputText("user", "patch it")},
		"text": map[string]any{"format": map[string]any{"type": "json_schema", "name": "title", "strict": true, "schema": map[string]any{
			"type": "object", "required": []any{"title"}, "properties": map[string]any{"title": map[string]any{"type": "string"}},
		}}}}
	items = responsesStream(t, readSSE(t, post(t, url, codexHeaders, title)))
	jsonEq(t, at(items[0], "content", 0, "text").(string), `{"title":"Mock title"}`)
	if lastRequest(t, s).Turn != TurnSide {
		t.Fatal("title request was not a side request")
	}
}

func TestResponsesNonStreamAndStringInput(t *testing.T) {
	s := New(Script{Turns: []Turn{Say("plain")}})
	defer s.Close()
	req := map[string]any{"model": "gpt-mock", "input": "hello", "tools": codexTools}
	m := readJSON(t, post(t, s.URL()+"/v1/responses", nil, req), 200)
	if m["object"] != "response" || m["status"] != "completed" || at(m, "output", 0, "content", 0, "text") != "plain" {
		t.Fatalf("response %v", m)
	}
	if r := lastRequest(t, s); r.UserText != "hello" || r.Stream {
		t.Fatalf("request %+v", r)
	}
}

func TestResponsesWebSocketRefused(t *testing.T) {
	s := New(Script{})
	defer s.Close()
	req, _ := http.NewRequest(http.MethodGet, s.URL()+"/v1/responses", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	req.Header.Set("openai-beta", "responses_websockets=2026-02-06")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	readJSON(t, resp, http.StatusUpgradeRequired)
	if r := lastRequest(t, s); !r.WebSocket || r.API != APIResponses {
		t.Fatalf("request %+v", r)
	}
}

// Codex's newer models get their tools in the input, and an MCP server's
// only within exec, which runs a script.
func TestResponsesCallsAToolInAScript(t *testing.T) {
	s := New(Script{Turns: []Turn{Call("a2a_reply", map[string]any{"task_id": "t-1"}).On("go")}})
	defer s.Close()
	body := map[string]any{"model": "m", "stream": false, "input": []any{
		map[string]any{"type": "additional_tools", "role": "developer", "tools": []any{map[string]any{"type": "namespace", "name": "functions", "tools": []any{map[string]any{"type": "custom", "name": "exec"}}}}},
		map[string]any{"type": "message", "role": "user", "content": "go"},
	}}
	out := readJSON(t, post(t, s.URL()+"/v1/responses", nil, body), 200)
	input, _ := at(out, "output", 0, "input").(string)
	if at(out, "output", 0, "type") != "custom_tool_call" || !strings.Contains(input, `endsWith("a2a_reply")`) || !strings.Contains(input, `{"task_id":"t-1"}`) {
		t.Errorf("answered %v", out)
	}
}

// Codex has some models look for an MCP server's tools with its own
// tool_search first.
func TestResponsesSearchesForATool(t *testing.T) {
	s := New(Script{Turns: []Turn{Call("a2a_reply", map[string]any{"task_id": "t-1"}).On("go")}})
	defer s.Close()
	input := []any{map[string]any{"type": "message", "role": "user", "content": "go"}}
	body := map[string]any{"model": "m", "stream": false, "tools": []any{map[string]any{"type": "tool_search", "execution": "client"}}, "input": input}
	out := readJSON(t, post(t, s.URL()+"/v1/responses", nil, body), 200)
	if at(out, "output", 0, "type") != "tool_search_call" || at(out, "output", 0, "arguments", "query") != "a2a_reply" {
		t.Fatalf("answered %v", out)
	}
	body["input"] = append(input, at(out, "output", 0), map[string]any{"type": "tool_search_output", "call_id": at(out, "output", 0, "call_id"), "tools": []any{
		map[string]any{"type": "namespace", "name": "mcp__agentyard__", "tools": []any{map[string]any{"type": "function", "name": "a2a_reply"}}}}})
	out = readJSON(t, post(t, s.URL()+"/v1/responses", nil, body), 200)
	if at(out, "output", 0, "type") != "function_call" || at(out, "output", 0, "namespace") != "mcp__agentyard__" || at(out, "output", 0, "name") != "a2a_reply" {
		t.Errorf("then answered %v", out)
	}
}
