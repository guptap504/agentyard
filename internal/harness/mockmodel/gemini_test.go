package mockmodel

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

// agyHeaders are what agy sends in API-key mode.
var agyHeaders = map[string]string{
	"X-Goog-Api-Key":    "SMOL_PLACEHOLDER_gemini",
	"X-Goog-Api-Client": "google-genai-sdk/1.30.0 gl-go/1.26",
	"User-Agent":        "antigravity-cli/1.6.1",
}

func geminiRequest(contents ...any) map[string]any {
	return map[string]any{
		"contents":          contents,
		"systemInstruction": map[string]any{"parts": []any{map[string]any{"text": "You are Antigravity."}}},
		"tools": []any{map[string]any{"functionDeclarations": []any{
			map[string]any{"name": "run_command", "parameters": map[string]any{"type": "OBJECT"}},
			map[string]any{"name": "call_mcp_tool", "parameters": map[string]any{"type": "OBJECT"}},
		}}},
		"generationConfig": map[string]any{"temperature": 1, "thinkingConfig": map[string]any{"includeThoughts": true}},
	}
}

func gUser(texts ...string) map[string]any {
	var parts []any
	for _, t := range texts {
		parts = append(parts, map[string]any{"text": t})
	}
	return map[string]any{"role": "user", "parts": parts}
}

// geminiStream joins a streamGenerateContent SSE stream.
func geminiStream(t *testing.T, evs []sseEvent) (text string, calls []map[string]any, finish string) {
	t.Helper()
	for _, e := range evs {
		m := e.obj(t)
		if m["modelVersion"] != "gemini-3.1-pro-preview" {
			t.Fatalf("chunk %v", m)
		}
		if f, ok := at(m, "candidates", 0, "finishReason").(string); ok {
			finish = f
			if m["usageMetadata"] == nil {
				t.Fatal("last chunk has no usageMetadata")
			}
		}
		parts, _ := at(m, "candidates", 0, "content", "parts").([]any)
		for _, p := range parts {
			if s, ok := at(p, "text").(string); ok {
				text += s
			}
			if fc, ok := at(p, "functionCall").(map[string]any); ok {
				calls = append(calls, fc)
			}
		}
	}
	return text, calls, finish
}

func TestGeminiFunctionCallThenResponse(t *testing.T) {
	s := New(Script{Turns: []Turn{
		Call("call_mcp_tool", map[string]any{"server": "agentyard", "tool": "a2a_list_peers", "arguments": map[string]any{}}).On("list peers"),
		Say("Two peers.").On("list peers").After(50 * time.Millisecond),
	}})
	defer s.Close()
	url := s.URL() + "/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent?alt=sse"

	// agy adds its own system messages as extra user contents after the prompt.
	prompt := gUser("please list peers")
	sysMsg := gUser("<system_message>the user is in /workspace</system_message>")
	text, calls, finish := geminiStream(t, readSSE(t, post(t, url, agyHeaders, geminiRequest(prompt, sysMsg))))
	if text != "" || finish != "STOP" || len(calls) != 1 || calls[0]["name"] != "call_mcp_tool" || at(calls[0], "args", "tool") != "a2a_list_peers" {
		t.Fatalf("text %q finish %q calls %v", text, finish, calls)
	}
	r := lastRequest(t, s)
	if r.API != APIGemini || r.Model != "gemini-3.1-pro-preview" || !r.Stream || !strings.Contains(r.UserText, "system_message") ||
		!r.Auth.Is("SMOL_PLACEHOLDER_gemini") || r.Auth.Header != "X-Goog-Api-Key" || r.Header.Get("X-Goog-Api-Key") != "SMOL_PLA…" {
		t.Fatalf("request %+v", r)
	}

	model := map[string]any{"role": "model", "parts": []any{
		map[string]any{"text": "thinking…", "thought": true},
		map[string]any{"functionCall": calls[0], "thoughtSignature": "c2ln"},
	}}
	resp := map[string]any{"role": "user", "parts": []any{map[string]any{"functionResponse": map[string]any{
		"name": "call_mcp_tool", "response": map[string]any{"output": "backend, frontend"}}}}}
	text, calls, finish = geminiStream(t, readSSE(t, post(t, url, agyHeaders, geminiRequest(prompt, sysMsg, model, resp, gUser("<system_message>step 2</system_message>")))))
	if text != "Two peers." || len(calls) != 0 || finish != "STOP" {
		t.Fatalf("text %q calls %v finish %q", text, calls, finish)
	}
	r = lastRequest(t, s)
	if r.Turn != 1 || len(r.ToolResults) != 1 || r.ToolResults[0].Name != "call_mcp_tool" || r.ToolResults[0].Content != "backend, frontend" {
		t.Fatalf("request %+v", r)
	}
}

func TestGeminiNonStreamArrayAndCountTokens(t *testing.T) {
	s := New(Script{Default: Say("hello there")})
	defer s.Close()
	base := s.URL() + "/v1beta/models/gemini-3.1-pro-preview"

	m := readJSON(t, post(t, base+":generateContent", agyHeaders, geminiRequest(gUser("hi"))), 200)
	if at(m, "candidates", 0, "content", "parts", 0, "text") != "hello there" || at(m, "candidates", 0, "finishReason") != "STOP" {
		t.Fatalf("generateContent %v", m)
	}
	if r := lastRequest(t, s); r.Stream || r.Turn != TurnDefault {
		t.Fatalf("request %+v", r)
	}

	// streamGenerateContent without alt=sse answers one JSON array; the key
	// may come as a query parameter.
	resp := post(t, base+":streamGenerateContent?key=SMOL_PLACEHOLDER_query", nil, geminiRequest(gUser("hi")))
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var arr []map[string]any
	if err := json.Unmarshal(b, &arr); err != nil || len(arr) != 2 {
		t.Fatalf("array %s: %v", b, err)
	}
	if at(arr[0], "candidates", 0, "content", "parts", 0, "text").(string)+at(arr[1], "candidates", 0, "content", "parts", 0, "text").(string) != "hello there" {
		t.Fatalf("array %s", b)
	}
	r := lastRequest(t, s)
	if r.Auth.Header != "key" || !r.Auth.Is("SMOL_PLACEHOLDER_query") || strings.Contains(r.Query, "SMOL_PLACEHOLDER_query") {
		t.Fatalf("auth %+v query %q", r.Auth, r.Query)
	}

	m = readJSON(t, post(t, base+":countTokens", agyHeaders, geminiRequest(gUser("hi"))), 200)
	if n, _ := m["totalTokens"].(float64); n < 1 {
		t.Fatalf("countTokens %v", m)
	}
}

func TestGeminiErrorTurn(t *testing.T) {
	s := New(Script{Turns: []Turn{{Status: 429}}})
	defer s.Close()
	m := readJSON(t, post(t, s.URL()+"/v1beta/models/g:streamGenerateContent?alt=sse", agyHeaders, geminiRequest(gUser("hi"))), 429)
	if at(m, "error", "status") != "RESOURCE_EXHAUSTED" || at(m, "error", "code") != float64(429) {
		t.Fatalf("error %v", m)
	}
}
