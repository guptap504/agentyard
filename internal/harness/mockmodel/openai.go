package mockmodel

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// parseResponses reads a Responses request. prior holds earlier input and
// output items for a WebSocket continuation (previous_response_id). It
// returns the full input, prior items included.
func parseResponses(body []byte, prior []any) (*conv, []any, error) {
	m, err := decode(body)
	if err != nil {
		return nil, nil, err
	}
	c := &conv{model: str(m, "model")}
	c.stream, _ = m["stream"].(bool)
	c.declare(list(m, "tools"))
	if f := obj(obj(m["text"])["format"]); str(f, "type") == "json_schema" {
		c.schema = obj(f["schema"])
	}
	var items []any
	items = append(items, prior...)
	switch in := m["input"].(type) {
	case string:
		items = append(items, map[string]any{"type": "message", "role": "user", "content": in})
	case []any:
		items = append(items, in...)
	}
	names := map[string]string{}
	for _, raw := range items {
		it := obj(raw)
		typ := str(it, "type")
		if typ == "" && str(it, "role") != "" {
			typ = "message"
		}
		switch typ {
		case "additional_tools": // what newer models have beside the request's own
			c.declare(list(it, "tools"))
		case "message":
			c.add(msg{role: str(it, "role"), text: textOf(it["content"])})
		case "function_call", "custom_tool_call", "local_shell_call", "tool_search_call", "web_search_call":
			names[str(it, "call_id")] = str(it, "name")
			if typ == "tool_search_call" {
				names[str(it, "call_id")] = "tool_search"
			}
			c.add(msg{role: "assistant", calls: 1})
		case "reasoning":
			c.add(msg{role: "assistant"})
		case "function_call_output", "custom_tool_call_output", "local_shell_call_output", "tool_search_output":
			id := str(it, "call_id")
			if typ == "tool_search_output" {
				c.declare(list(it, "tools")) // found: they can be called from now on
			}
			out := it["output"]
			res := ToolResult{CallID: id, Name: names[id]}
			if o := obj(out); o != nil {
				if ok, isBool := o["success"].(bool); isBool {
					res.IsError = !ok
				}
				if o["content"] != nil {
					out = o["content"]
				}
			}
			res.Content = textOf(out)
			c.addResult(res)
		}
	}
	return c, items, nil
}

// declare adds a Responses tools list.
func (c *conv) declare(ts []any) {
	for _, t := range ts {
		tt := obj(t)
		typ := str(tt, "type")
		switch typ {
		case "namespace":
			for _, in := range list(tt, "tools") {
				it := obj(in)
				k := str(it, "type")
				if k == "" {
					k = "function"
				}
				if n := str(it, "name"); n != "" {
					c.tools = append(c.tools, tool{name: n, ns: str(tt, "name"), kind: k})
				}
			}
		default:
			n := str(tt, "name")
			if n == "" {
				n = typ // built-ins such as web_search or local_shell
			}
			if n != "" {
				c.tools = append(c.tools, tool{name: n, kind: typ})
			}
		}
	}
}

// addResult adds a tool result, to the trailing tool message if there is one.
func (c *conv) addResult(res ToolResult) {
	if n := len(c.msgs); n > 0 && c.msgs[n-1].role == "tool" {
		c.msgs[n-1].results = append(c.msgs[n-1].results, res)
		return
	}
	c.add(msg{role: "tool", results: []ToolResult{res}})
}

// responsesOutput builds the output items and their stream events: head goes
// out before the turn's delay, body after it, then done (response.completed).
func (s *Server) responsesOutput(c *conv, p plan, respID string) (head, body []map[string]any, output []any, done map[string]any) {
	model := c.model
	if model == "" {
		model = s.script.Models[0]
	}
	created := time.Now().Unix()
	resp := func(status string, out []any, usage any) map[string]any {
		return map[string]any{"id": respID, "object": "response", "created_at": created, "status": status,
			"model": model, "output": out, "usage": usage, "error": nil, "incomplete_details": nil,
			"parallel_tool_calls": true, "tool_choice": "auto", "tools": []any{}}
	}
	head = []map[string]any{
		{"type": "response.created", "response": resp("in_progress", []any{}, nil)},
		{"type": "response.in_progress", "response": resp("in_progress", []any{}, nil)},
	}
	idx := 0
	if p.text != "" {
		id := s.id("msg")
		part := func(text string) map[string]any {
			return map[string]any{"type": "output_text", "text": text, "annotations": []any{}, "logprobs": []any{}}
		}
		item := map[string]any{"id": id, "type": "message", "status": "completed", "role": "assistant",
			"content": []any{part(p.text)}}
		body = append(body,
			map[string]any{"type": "response.output_item.added", "output_index": idx, "item": map[string]any{
				"id": id, "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}}},
			map[string]any{"type": "response.content_part.added", "item_id": id, "output_index": idx, "content_index": 0, "part": part("")})
		for _, wd := range words(p.text) {
			body = append(body, map[string]any{"type": "response.output_text.delta", "item_id": id, "output_index": idx,
				"content_index": 0, "delta": wd, "logprobs": []any{}})
		}
		body = append(body,
			map[string]any{"type": "response.output_text.done", "item_id": id, "output_index": idx, "content_index": 0,
				"text": p.text, "logprobs": []any{}},
			map[string]any{"type": "response.content_part.done", "item_id": id, "output_index": idx, "content_index": 0, "part": part(p.text)},
			map[string]any{"type": "response.output_item.done", "output_index": idx, "item": item})
		output = append(output, item)
		idx++
	}
	if p.call != nil {
		if p.call.id == "" {
			p.call.id = s.id("call")
		}
	}
	if p.call != nil && p.call.tool.kind == "tool_search" { // the client runs it, and answers with the tools
		var args any
		_ = json.Unmarshal([]byte(p.call.args), &args)
		item := func(status string) map[string]any {
			return map[string]any{"id": s.id("tsc"), "type": "tool_search_call", "status": status, "call_id": p.call.id, "execution": "client", "arguments": args}
		}
		done := item("completed")
		added := item("in_progress")
		added["id"] = done["id"]
		body = append(body,
			map[string]any{"type": "response.output_item.added", "output_index": idx, "item": added},
			map[string]any{"type": "response.output_item.done", "output_index": idx, "item": done})
		output = append(output, done)
	} else if p.call != nil {
		t := p.call.tool
		typ, field, prefix, delta, doneEv := "function_call", "arguments", "fc",
			"response.function_call_arguments.delta", "response.function_call_arguments.done"
		if t.kind == "custom" {
			typ, field, prefix, delta, doneEv = "custom_tool_call", "input", "ctc",
				"response.custom_tool_call_input.delta", "response.custom_tool_call_input.done"
		}
		id := s.id(prefix)
		item := map[string]any{"id": id, "type": typ, "status": "completed", "call_id": p.call.id, "name": t.name, field: p.call.args}
		added := map[string]any{"id": id, "type": typ, "status": "in_progress", "call_id": p.call.id, "name": t.name, field: ""}
		if t.ns != "" {
			item["namespace"], added["namespace"] = t.ns, t.ns
		}
		body = append(body,
			map[string]any{"type": "response.output_item.added", "output_index": idx, "item": added},
			map[string]any{"type": delta, "item_id": id, "output_index": idx, "delta": p.call.args},
			map[string]any{"type": doneEv, "item_id": id, "output_index": idx, field: p.call.args},
			map[string]any{"type": "response.output_item.done", "output_index": idx, "item": item})
		output = append(output, item)
	}
	if output == nil {
		output = []any{}
	}
	usage := map[string]any{"input_tokens": 10, "input_tokens_details": map[string]any{"cached_tokens": 0},
		"output_tokens": 5, "output_tokens_details": map[string]any{"reasoning_tokens": 0}, "total_tokens": 15}
	done = map[string]any{"type": "response.completed", "response": resp("completed", output, usage)}
	return head, body, output, done
}

// emitResponses sends a Responses reply as numbered events. It returns the
// output items and whether the reply went out in full.
func (s *Server) emitResponses(ctx context.Context, send func(map[string]any) error, c *conv, p plan, respID string) ([]any, bool) {
	head, body, output, done := s.responsesOutput(c, p, respID)
	seq := 0
	ok := true
	emit := func(ev map[string]any) {
		ev["sequence_number"] = seq
		seq++
		if ok && send(ev) != nil {
			ok = false
		}
	}
	for _, ev := range head {
		emit(ev)
	}
	if !s.sleep(ctx, p.delay) {
		return output, false
	}
	for _, ev := range body {
		emit(ev)
	}
	emit(done)
	return output, ok && ctx.Err() == nil
}

func (s *Server) writeResponses(w http.ResponseWriter, r *http.Request, c *conv, p plan) bool {
	respID := s.id("resp")
	if !c.stream {
		if !s.sleep(r.Context(), p.delay) {
			return false
		}
		_, _, _, done := s.responsesOutput(c, p, respID)
		writeJSON(w, http.StatusOK, done["response"])
		return true
	}
	e := startSSE(w)
	_, ok := s.emitResponses(r.Context(), func(ev map[string]any) error {
		e.event(ev["type"].(string), ev)
		return nil
	}, c, p, respID)
	return ok
}

// parseChat reads a Chat Completions request.
func parseChat(body []byte) (*conv, error) {
	m, err := decode(body)
	if err != nil {
		return nil, err
	}
	c := &conv{model: str(m, "model")}
	c.stream, _ = m["stream"].(bool)
	for _, t := range list(m, "tools") {
		if n := str(obj(obj(t)["function"]), "name"); n != "" {
			c.tools = append(c.tools, tool{name: n, kind: "function"})
		}
	}
	for _, f := range list(m, "functions") {
		if n := str(obj(f), "name"); n != "" {
			c.tools = append(c.tools, tool{name: n, kind: "function"})
		}
	}
	if rf := obj(m["response_format"]); str(rf, "type") == "json_schema" {
		c.schema = obj(obj(rf["json_schema"])["schema"])
	}
	if b, _ := obj(m["stream_options"])["include_usage"].(bool); b {
		c.usage = true
	}
	names := map[string]string{}
	for _, raw := range list(m, "messages") {
		mm := obj(raw)
		switch role := str(mm, "role"); role {
		case "assistant":
			calls := list(mm, "tool_calls")
			for _, tc := range calls {
				names[str(obj(tc), "id")] = str(obj(obj(tc)["function"]), "name")
			}
			n := len(calls)
			if mm["function_call"] != nil {
				n++
			}
			c.add(msg{role: "assistant", text: textOf(mm["content"]), calls: n})
		case "tool", "function":
			id := str(mm, "tool_call_id")
			name := str(mm, "name")
			if name == "" {
				name = names[id]
			}
			c.addResult(ToolResult{CallID: id, Name: name, Content: textOf(mm["content"])})
		default:
			c.add(msg{role: role, text: textOf(mm["content"])})
		}
	}
	return c, nil
}

func (s *Server) writeChat(w http.ResponseWriter, r *http.Request, c *conv, p plan) bool {
	ctx := r.Context()
	id := s.id("chatcmpl")
	model := c.model
	if model == "" {
		model = s.script.Models[0]
	}
	created := time.Now().Unix()
	finish := "stop"
	if p.call != nil {
		p.call.id = s.id("call")
		finish = "tool_calls"
	}
	usage := map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
	if !c.stream {
		if !s.sleep(ctx, p.delay) {
			return false
		}
		message := map[string]any{"role": "assistant", "content": nil}
		if p.text != "" {
			message["content"] = p.text
		}
		if p.call != nil {
			message["tool_calls"] = []any{map[string]any{"id": p.call.id, "type": "function",
				"function": map[string]any{"name": p.call.tool.full(), "arguments": p.call.args}}}
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "object": "chat.completion", "created": created, "model": model,
			"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish, "logprobs": nil}},
			"usage":   usage})
		return true
	}
	e := startSSE(w)
	chunk := func(delta map[string]any, fin any) {
		e.raw(mustJSON(map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": fin, "logprobs": nil}}}))
	}
	chunk(map[string]any{"role": "assistant", "content": ""}, nil)
	if !s.sleep(ctx, p.delay) {
		return false
	}
	for _, wd := range words(p.text) {
		chunk(map[string]any{"content": wd}, nil)
	}
	if p.call != nil {
		chunk(map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": p.call.id, "type": "function",
			"function": map[string]any{"name": p.call.tool.full(), "arguments": ""}}}}, nil)
		chunk(map[string]any{"tool_calls": []any{map[string]any{"index": 0,
			"function": map[string]any{"arguments": p.call.args}}}}, nil)
	}
	chunk(map[string]any{}, finish)
	if c.usage {
		e.raw(mustJSON(map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
			"choices": []any{}, "usage": usage}))
	}
	e.raw("[DONE]")
	return ctx.Err() == nil
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
