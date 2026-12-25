package mockmodel

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// parseAnthropic reads a Messages request. One that continues a thread (pi
// since 1.10) says only what's new: its tools and the conversation before
// are those of the message it goes on from.
func (s *Server) parseAnthropic(body []byte) (*conv, error) {
	m, err := decode(body)
	if err != nil {
		return nil, err
	}
	c := &conv{model: str(m, "model"), names: map[string]string{}}
	c.stream, _ = m["stream"].(bool)
	if th := obj(m["thread"]); str(th, "type") == "continue" {
		id := str(th, "previous_message_id")
		s.mu.Lock()
		prev := s.threads[id]
		s.mu.Unlock()
		if prev == nil {
			return nil, fmt.Errorf("thread.previous_message_id %q is no message of this server's", id)
		}
		c.tools, c.msgs, c.names = slices.Clone(prev.tools), slices.Clone(prev.msgs), maps.Clone(prev.names)
	}
	if len(list(m, "tools")) > 0 {
		c.tools = nil
	}
	for _, t := range list(m, "tools") {
		if n := str(obj(t), "name"); n != "" {
			c.tools = append(c.tools, tool{name: n, kind: "function"})
		}
	}
	if of := obj(m["output_format"]); str(of, "type") == "json_schema" {
		c.schema = obj(of["schema"])
	}
	for _, raw := range list(m, "messages") {
		mm := obj(raw)
		role := str(mm, "role")
		blocks, isList := mm["content"].([]any)
		if !isList {
			c.add(msg{role: role, text: textOf(mm["content"])})
			continue
		}
		out := msg{role: role}
		var texts []string
		for _, b := range blocks {
			bb := obj(b)
			switch str(bb, "type") {
			case "text":
				texts = append(texts, str(bb, "text"))
			case "tool_use", "server_tool_use":
				out.calls++
				c.names[str(bb, "id")] = str(bb, "name")
			case "tool_result":
				id := str(bb, "tool_use_id")
				isErr, _ := bb["is_error"].(bool)
				out.results = append(out.results, ToolResult{CallID: id, Name: c.names[id], Content: textOf(bb["content"]), IsError: isErr})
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

func (s *Server) writeAnthropic(w http.ResponseWriter, r *http.Request, c *conv, p plan) bool {
	ctx := r.Context()
	id := s.id("msg")
	model := c.model
	if model == "" {
		model = s.script.Models[0]
	}
	var content []any
	if p.text != "" {
		content = append(content, map[string]any{"type": "text", "text": p.text})
	}
	stop := "end_turn"
	if p.call != nil {
		p.call.id = s.id("toolu")
		var input any = map[string]any{}
		json.Unmarshal([]byte(p.call.args), &input)
		content = append(content, map[string]any{"type": "tool_use", "id": p.call.id, "name": p.call.tool.full(), "input": input})
		stop = "tool_use"
	}
	said, names := msg{role: "assistant", text: p.text}, maps.Clone(c.names)
	if p.call != nil {
		said.calls, names[p.call.id] = 1, p.call.tool.full()
	}
	upTo := &conv{tools: c.tools, msgs: slices.Clone(c.msgs), names: names}
	upTo.add(said)
	s.mu.Lock()
	s.threads[id] = upTo
	s.mu.Unlock()
	usage := map[string]any{"input_tokens": 10, "output_tokens": 5, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0}
	if !c.stream {
		if !s.sleep(ctx, p.delay) {
			return false
		}
		if content == nil {
			content = []any{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id": id, "type": "message", "role": "assistant", "model": model, "content": content,
			"stop_reason": stop, "stop_sequence": nil, "usage": usage,
		})
		return true
	}
	e := startSSE(w)
	e.event("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": id, "type": "message", "role": "assistant", "model": model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 10, "output_tokens": 1, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0},
	}})
	e.event("ping", map[string]any{"type": "ping"})
	if !s.sleep(ctx, p.delay) {
		return false
	}
	idx := 0
	if p.text != "" {
		e.event("content_block_start", map[string]any{"type": "content_block_start", "index": idx,
			"content_block": map[string]any{"type": "text", "text": ""}})
		for _, wd := range words(p.text) {
			e.event("content_block_delta", map[string]any{"type": "content_block_delta", "index": idx,
				"delta": map[string]any{"type": "text_delta", "text": wd}})
		}
		e.event("content_block_stop", map[string]any{"type": "content_block_stop", "index": idx})
		idx++
	}
	if p.call != nil {
		e.event("content_block_start", map[string]any{"type": "content_block_start", "index": idx,
			"content_block": map[string]any{"type": "tool_use", "id": p.call.id, "name": p.call.tool.full(), "input": map[string]any{}}})
		e.event("content_block_delta", map[string]any{"type": "content_block_delta", "index": idx,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": p.call.args}})
		e.event("content_block_stop", map[string]any{"type": "content_block_stop", "index": idx})
	}
	e.event("message_delta", map[string]any{"type": "message_delta",
		"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": 5}})
	e.event("message_stop", map[string]any{"type": "message_stop"})
	return ctx.Err() == nil
}
