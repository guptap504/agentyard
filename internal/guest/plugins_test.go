package guest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/wire"
)

// The plugin tools need no broker, and take what models write as text.
func TestPluginTools(t *testing.T) {
	e := newMCPEnv(t)
	dir := filepath.Join(t.TempDir(), "notes")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := `connector { name = "notes", about = "Notes", hosts = { "api.notes.example" } }
tool { name = "add", about = "Add <one>", input = { { name = "text" } }, run = function(a) return http.post("https://api.notes.example/notes", { json = a }).id end }`
	if err := os.WriteFile(filepath.Join(dir, "notes.lua"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	call := func(name string, args map[string]any, isError bool, wants ...string) {
		t.Helper()
		r, err := e.call(context.Background(), name, args, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if r.IsError != isError {
			t.Errorf("%s %v: error %v: %s", name, args, r.IsError, text(r))
		}
		for _, w := range wants {
			if !strings.Contains(text(r), w) {
				t.Errorf("%s %v lacks %s: %s", name, args, w, text(r))
			}
		}
	}
	call(wire.ToolPluginCheck, map[string]any{}, false, `"with_problems":0`, `"plugin":"notes"`, "Add <one>")
	call(wire.ToolPluginCheck, map[string]any{"path": "nowhere"}, true, "nowhere")
	answer := map[string]any{"address": "https://api.notes.example/notes", "body": `{"id":"n-1"}`}
	call(wire.ToolPluginTry, map[string]any{"path": "notes.lua", "tool": "add", "input": map[string]any{"text": "x"}, "answers": []any{answer}}, false, `"output":"n-1"`, `"body":"{\"text\":\"x\"}"`, `"with_sign_in":false`)
	answer["body"] = map[string]any{"id": "n-2"}
	call(wire.ToolPluginTry, map[string]any{"path": ".", "tool": "add", "input": `{"text":"x"}`, "answers": []any{answer}}, false, `"output":"n-2"`)
	call(wire.ToolPluginTry, map[string]any{"path": ".", "tool": "add", "input": map[string]any{"text": "x"}}, false, "answers has none that fits POST")
	call(wire.ToolPluginTry, map[string]any{"path": ".", "tool": "add", "answers": []any{map[string]any{"address": "/notes"}}}, true, "answers, number 1", "give all of it")
	call(wire.ToolPluginTry, map[string]any{"tool": "add"}, true, "either tool or chat")
	call(wire.ToolPluginTry, map[string]any{"path": ".", "tool": "add", "chat": "open"}, true, "either tool or chat")
	call(wire.ToolPluginTry, map[string]any{"path": ".", "chat": "open"}, true, "no chat")
	talk := filepath.Join(filepath.Dir(dir), "talk")
	if err := os.MkdirAll(talk, 0o755); err != nil {
		t.Fatal(err)
	}
	src = `connector { api = 5, name = "talk", about = "Talk", hosts = { "api.talk.example" }, sign_in = key {} }
chat { open = function() return { id = "b" } end, poll = function(at, from) return { messages = json.list({}), next = from .. at.chat } end,
  send = function(at, m) return m.text end, edit = function() end, busy = function(at, thread) return thread end }
tool { name = "me", about = "Me", run = function() return "me" end }`
	if err := os.WriteFile(filepath.Join(talk, "talk.lua"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	at := map[string]any{"chat": "c1"}
	call(wire.ToolPluginTry, map[string]any{"path": talk, "chat": "poll", "at": at, "args": `["5", 30]`}, false, `"next":"5c1"`, `"messages":[]`)
	call(wire.ToolPluginTry, map[string]any{"path": talk, "chat": "send", "at": at, "args": []any{map[string]any{"text": "hi"}}}, false, `"gave":"hi"`)
	call(wire.ToolPluginTry, map[string]any{"path": talk, "chat": "send", "args": `[{"text":`}, true, "args is a JSON list")
	call(wire.ToolPluginTry, map[string]any{"path": talk, "chat": "busy", "args": "t1"}, false, `"gave":"t1"`)
}
