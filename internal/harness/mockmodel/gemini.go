package mockmodel

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// geminiModel splits …/models/{model}:{action}.
func geminiModel(path string) (model, action string) {
	i := strings.LastIndex(path, "/models/")
	if i < 0 {
		return "", ""
	}
	rest, _ := url.PathUnescape(path[i+len("/models/"):])
	model, action, _ = strings.Cut(rest, ":")
	return model, action
}

func geminiAction(path string) string {
	_, a := geminiModel(path)
	return a
}

// parseGemini reads a generateContent or streamGenerateContent request.
func parseGemini(r *http.Request, body []byte) (*conv, error) {
	m, err := decode(body)
	if err != nil {
		return nil, err
	}
	model, action := geminiModel(r.URL.Path)
	c := &conv{model: model, stream: action == "streamGenerateContent"}
	for _, t := range list(m, "tools") {
		tt := obj(t)
		decls := list(tt, "functionDeclarations")
		if decls == nil {
			decls = list(tt, "function_declarations")
		}
		for _, d := range decls {
			if n := str(obj(d), "name"); n != "" {
				c.tools = append(c.tools, tool{name: n, kind: "function"})
			}
		}
		for k := range tt {
			if k != "functionDeclarations" && k != "function_declarations" {
				c.tools = append(c.tools, tool{name: k, kind: k}) // googleSearch, codeExecution, …
			}
		}
	}
	gc := obj(m["generationConfig"])
	if sc := obj(gc["responseJsonSchema"]); sc != nil {
		c.schema = sc
	} else if sc := obj(gc["responseSchema"]); sc != nil {
		c.schema = sc
	}
	for _, raw := range list(m, "contents") {
		cc := obj(raw)
		role := str(cc, "role")
		if role == "model" || role == "assistant" {
			role = "assistant"
		} else {
			role = "user"
		}
		out := msg{role: role}
		var texts []string
		for _, pp := range list(cc, "parts") {
			p := obj(pp)
			if t, ok := p["text"].(string); ok {
				if th, _ := p["thought"].(bool); !th {
					texts = append(texts, t)
				}
			}
			if p["functionCall"] != nil {
				out.calls++
			}
			if fr := obj(p["functionResponse"]); fr != nil {
				out.results = append(out.results, ToolResult{CallID: str(fr, "id"), Name: str(fr, "name"), Content: geminiResult(fr["response"])})
			}
		}
		if len(out.results) > 0 {
			out.role = "tool"
		} else {
			out.text = strings.Join(texts, "\n")
		}
		c.add(out)
	}
	return c, nil
}

// geminiResult is a functionResponse's response: its one string field if it
// has exactly one, else its JSON.
func geminiResult(v any) string {
	if m := obj(v); len(m) == 1 {
		for _, x := range m {
			if s, ok := x.(string); ok {
				return s
			}
		}
	}
	return textOf(v)
}

func (s *Server) writeGemini(w http.ResponseWriter, r *http.Request, c *conv, p plan) bool {
	ctx := r.Context()
	model := c.model
	if model == "" {
		model = s.script.Models[0]
	}
	id := s.id("resp")
	var call map[string]any
	if p.call != nil {
		var args any = map[string]any{}
		_ = json.Unmarshal([]byte(p.call.args), &args)
		call = map[string]any{"functionCall": map[string]any{"name": p.call.tool.full(), "args": args}}
	}
	usage := map[string]any{"promptTokenCount": 10, "candidatesTokenCount": 5, "totalTokenCount": 15}
	chunk := func(parts []any, last bool) map[string]any {
		cand := map[string]any{"content": map[string]any{"role": "model", "parts": parts}, "index": 0}
		out := map[string]any{"candidates": []any{cand}, "modelVersion": model, "responseId": id}
		if last {
			cand["finishReason"] = "STOP"
			out["usageMetadata"] = usage
		}
		return out
	}
	var chunks []map[string]any
	for _, wd := range words(p.text) {
		chunks = append(chunks, chunk([]any{map[string]any{"text": wd}}, false))
	}
	if call != nil {
		chunks = append(chunks, chunk([]any{call}, false))
	}
	if len(chunks) == 0 {
		chunks = append(chunks, chunk([]any{map[string]any{"text": ""}}, false))
	}
	last := chunks[len(chunks)-1]
	last["usageMetadata"] = usage
	obj(list(last, "candidates")[0])["finishReason"] = "STOP"

	if !c.stream {
		if !s.sleep(ctx, p.delay) {
			return false
		}
		var parts []any
		if p.text != "" {
			parts = append(parts, map[string]any{"text": p.text})
		}
		if call != nil {
			parts = append(parts, call)
		}
		if parts == nil {
			parts = []any{map[string]any{"text": ""}}
		}
		writeJSON(w, http.StatusOK, chunk(parts, true))
		return true
	}
	if r.URL.Query().Get("alt") != "sse" {
		// streamGenerateContent without alt=sse is one JSON array of chunks.
		if !s.sleep(ctx, p.delay) {
			return false
		}
		writeJSON(w, http.StatusOK, chunks)
		return true
	}
	e := startSSE(w)
	if !s.sleep(ctx, p.delay) {
		return false
	}
	for _, ch := range chunks {
		e.event("", ch)
	}
	return ctx.Err() == nil
}
