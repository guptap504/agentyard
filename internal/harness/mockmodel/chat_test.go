package mockmodel

import (
	"encoding/json"
	"strings"
	"testing"
)

// copilotHeaders are what Copilot sends to COPILOT_PROVIDER_BASE_URL.
var copilotHeaders = map[string]string{
	"Authorization": "Bearer SMOL_PLACEHOLDER_copilot",
	"User-Agent":    "copilot/1.0.129",
	"Accept":        "text/event-stream",
}

func chatTools(names ...string) []any {
	var out []any
	for _, n := range names {
		out = append(out, map[string]any{"type": "function", "function": map[string]any{
			"name": n, "description": n, "parameters": map[string]any{"type": "object"}}})
	}
	return out
}

func chatRequest(stream bool, messages ...any) map[string]any {
	return map[string]any{
		"model":          "mock-model",
		"stream":         stream,
		"stream_options": map[string]any{"include_usage": true},
		"tools":          chatTools("bash", "view", "agentyard-a2a_send_task"),
		"messages":       messages,
	}
}

// chatStream folds a Chat Completions stream.
func chatStream(t *testing.T, evs []sseEvent) (text string, calls map[int]map[string]string, finish string, usage bool) {
	t.Helper()
	if len(evs) == 0 || evs[len(evs)-1].data != "[DONE]" {
		t.Fatalf("stream does not end with [DONE]: %v", evs)
	}
	calls = map[int]map[string]string{}
	for _, e := range evs[:len(evs)-1] {
		m := e.obj(t)
		if m["object"] != "chat.completion.chunk" || m["id"] == nil || m["model"] != "mock-model" {
			t.Fatalf("chunk %v", m)
		}
		if m["usage"] != nil {
			usage = true
		}
		ch, _ := m["choices"].([]any)
		if len(ch) == 0 {
			continue
		}
		if f, ok := at(ch, 0, "finish_reason").(string); ok {
			finish = f
		}
		d := at(ch, 0, "delta").(map[string]any)
		if c, ok := d["content"].(string); ok {
			text += c
		}
		tcs, _ := d["tool_calls"].([]any)
		for _, tc := range tcs {
			i := int(at(tc, "index").(float64))
			if calls[i] == nil {
				calls[i] = map[string]string{}
			}
			if id, ok := at(tc, "id").(string); ok {
				calls[i]["id"] = id
			}
			if n, ok := at(tc, "function", "name").(string); ok {
				calls[i]["name"] = n
			}
			if a, ok := at(tc, "function", "arguments").(string); ok {
				calls[i]["arguments"] += a
			}
		}
	}
	return text, calls, finish, usage
}

func TestChatToolCallThenToolMessage(t *testing.T) {
	s := New(Script{Turns: []Turn{
		Call("a2a_send_task", map[string]any{"to": "frontend"}).On("ask frontend"),
		Say("Frontend answered.").On("ask frontend"),
	}})
	defer s.Close()
	url := s.URL() + "/v1/chat/completions"
	sys := map[string]any{"role": "system", "content": "You are the GitHub Copilot CLI."}
	user := map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "ask frontend for the time"}}}

	text, calls, finish, usage := chatStream(t, readSSE(t, post(t, url, copilotHeaders, chatRequest(true, sys, user))))
	if text != "" || finish != "tool_calls" || len(calls) != 1 || calls[0]["name"] != "agentyard-a2a_send_task" || !usage {
		t.Fatalf("text %q finish %q calls %v usage %v", text, finish, calls, usage)
	}
	jsonEq(t, calls[0]["arguments"], `{"to":"frontend"}`)

	id := calls[0]["id"]
	asst := map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
		"id": id, "type": "function", "function": map[string]any{"name": "agentyard-a2a_send_task", "arguments": calls[0]["arguments"]}}}}
	toolMsg := map[string]any{"role": "tool", "tool_call_id": id, "content": "frontend: 12:00"}
	text, calls, finish, _ = chatStream(t, readSSE(t, post(t, url, copilotHeaders, chatRequest(true, sys, user, asst, toolMsg))))
	if text != "Frontend answered." || finish != "stop" || len(calls) != 0 {
		t.Fatalf("text %q finish %q calls %v", text, finish, calls)
	}
	r := lastRequest(t, s)
	if r.API != APIChat || r.Turn != 1 || r.UserText != "ask frontend for the time" || len(r.ToolResults) != 1 ||
		r.ToolResults[0].Name != "agentyard-a2a_send_task" || r.ToolResults[0].Content != "frontend: 12:00" {
		t.Fatalf("request %+v", r)
	}
	if !r.Auth.Is("SMOL_PLACEHOLDER_copilot") || r.Auth.Is("SMOL_PLACEHOLDER_other") || r.Auth.Prefix != "SMOL_PLA" {
		t.Fatalf("auth %+v", r.Auth)
	}
}

func TestChatNonStream(t *testing.T) {
	s := New(Script{Turns: []Turn{{Text: "Let me look.", Tool: "view", Args: `{"path":"a.go"}`}}})
	defer s.Close()
	m := readJSON(t, post(t, s.URL()+"/v1/chat/completions", copilotHeaders,
		chatRequest(false, map[string]any{"role": "user", "content": "read a.go"})), 200)
	if at(m, "object") != "chat.completion" || at(m, "choices", 0, "finish_reason") != "tool_calls" ||
		at(m, "choices", 0, "message", "content") != "Let me look." ||
		at(m, "choices", 0, "message", "tool_calls", 0, "function", "name") != "view" {
		t.Fatalf("completion %v", m)
	}
	var args map[string]any
	json.Unmarshal([]byte(at(m, "choices", 0, "message", "tool_calls", 0, "function", "arguments").(string)), &args)
	if args["path"] != "a.go" {
		t.Fatalf("args %v", args)
	}
}

func TestChatStructuredSide(t *testing.T) {
	s := New(Script{})
	defer s.Close()
	req := map[string]any{"model": "mock-model", "messages": []any{map[string]any{"role": "user", "content": "title this"}},
		"response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "t", "schema": map[string]any{
			"type": "object", "properties": map[string]any{"title": map[string]any{"type": "string"},
				"tags": map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []any{"a", "b"}}}}}}}}
	m := readJSON(t, post(t, s.URL()+"/v1/chat/completions", nil, req), 200)
	jsonEq(t, at(m, "choices", 0, "message", "content").(string), `{"title":"Mock title","tags":["a"]}`)
	if !strings.Contains(lastRequest(t, s).UserText, "title this") {
		t.Fatal("user text not logged")
	}
}
