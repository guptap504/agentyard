package guest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/wire"
)

// pluginInstructions are added to the server instructions.
const pluginInstructions = ` If you write a plugin for agentyard (a connector, a Lua script such as github/github.lua), check it with plugin_check and run its tools, and the functions of its chat, against answers you make up with plugin_try: neither calls the service or needs a sign-in.`

const pluginGuide = "https://github.com/guptap504/agentyard/blob/main/docs/connectors.md"

type pluginTry struct {
	Path  string          `json:"path"`
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input"`
	Chat  string          `json:"chat"`
	Args  json.RawMessage `json:"args"`
	At    struct {
		Chat    string   `json:"chat"`
		User    string   `json:"user"`
		Threads []string `json:"threads"`
	} `json:"at"`
	Kept    map[string]any `json:"kept"`
	Answers []pluginAnswer `json:"answers"`
}

type pluginAnswer struct {
	Method  string            `json:"method"`
	Address string            `json:"address"`
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body"`
}

// pluginTools are plugin_check and plugin_try. They run here, where the
// agent's files are, so an agent's scripts never run outside its sandbox.
func pluginTools() []toolDef {
	def := adminDef()
	check := def(wire.ToolPluginCheck, "Check agentyard plugins",
		"Check plugins for agentyard (connectors: Lua scripts, each <name>/<name>.lua) by the rules agentyard and the plugins repository have. "+
			"Of one plugin you get what it declares, or its mistake with the line; of a folder of them, such as a clone of the repository, how each did. How to write one: "+pluginGuide,
		obj(map[string]any{
			"path": str("A plugin's .lua file or folder, or a folder of plugins, relative to your current folder or absolute. Left out: your current folder."),
		}), true, false)
	check.params = func(args json.RawMessage, _ string) (any, error) {
		var p struct {
			Path string `json:"path"`
		}
		err := decode(args, &p)
		if p.Path == "" {
			p.Path = "."
		}
		return p.Path, err
	}
	check.local = func(ctx context.Context, params any) (any, error) {
		l, err := connectors.CheckAt(ctx, params.(string))
		if err != nil {
			return nil, err
		}
		bad := 0
		for _, x := range l {
			if !x.OK {
				bad++
			}
		}
		return map[string]any{"checked": len(l), "with_problems": bad, "plugins": l}, nil
	}
	answer := obj(map[string]any{
		"method":  str("GET, POST… Left out: any."),
		"address": str("The whole address, such as https://api.example.com/items. A query in it has to be in the request too; without one, any query fits. Leave the key out of it, also where it goes in the path. Left out: any address."),
		"status":  map[string]any{"type": "integer", "description": "200 if left out."},
		"headers": map[string]any{"type": "object", "description": "Such as Location for a redirect.", "additionalProperties": map[string]any{"type": "string"}},
		"body":    str("What it answers with. JSON is written as text."),
	})
	try := def(wire.ToolPluginTry, "Try a tool or a chat function of an agentyard plugin",
		"Run a tool of a plugin's script, or a function of its chat { … }, as agentyard would, with answers you give in place of the service: nothing is called, and no sign-in is used. "+
			"You get what an agent would, what the script printed, and each request it made, with its body and whether the sign-in was on it. "+
			"Of a chat's function you get what it gave, its fail { … }, what it kept, and for receive and beat what it sent, heard and said of the socket. "+
			"Without a fitting answer the run ends there and shows the request, so you can start with none and add them one by one. "+
			"Try what goes wrong too: an error's status, an empty list, odd input. To try it on the real service, the user adds the file in the app (Connectors, Available, From a file…).",
		obj(map[string]any{
			"path":  str("The plugin's .lua file or folder, relative to your current folder or absolute."),
			"tool":  str("The tool's name. Give this or chat."),
			"input": map[string]any{"type": "object", "description": "What the tool takes, by name.", "additionalProperties": true},
			"chat":  str("The chat's function to run instead of a tool: open, poll, send, edit, receive…"),
			"args":  str("For chat: what the function gets after at, as a JSON list, such as [{\"text\":\"Hi\",\"plain\":\"Hi\"}] for send. What receive gets may be the JSON itself: [{\"op\":10}]."),
			"at": obj(map[string]any{
				"chat":    str("The chat's id. Left out: nobody connected yet."),
				"user":    str("The user's id."),
				"threads": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The threads' ids."},
			}),
			"kept":    map[string]any{"type": "object", "description": "For chat: what keep.get finds, by name. Each run starts with only this; what a run kept comes back as kept.", "additionalProperties": true},
			"answers": map[string]any{"type": "array", "description": "What the service says. A request gets the first that fits it and wasn't used yet, or else the last that fits.", "items": answer},
		}, "path"), true, false)
	try.params = func(args json.RawMessage, _ string) (any, error) {
		var p struct {
			pluginTry
			Answers json.RawMessage `json:"answers"`
		}
		if err := decode(args, &p); err != nil {
			return nil, err
		}
		if p.Path == "" || (p.Tool == "") == (p.Chat == "") {
			return nil, errors.New("give path, and either tool or chat")
		}
		out := p.pluginTry
		out.Input, out.Args = unquoted(p.Input), unquoted(p.Args)
		if err := decode(unquoted(p.Answers), &out.Answers); err != nil {
			return nil, fmt.Errorf("answers is a list of { address, status, body }: %v", err)
		}
		return out, nil
	}
	try.local = func(ctx context.Context, params any) (any, error) {
		p := params.(pluginTry)
		answers := make([]connectors.Answer, len(p.Answers))
		for i, a := range p.Answers {
			answers[i] = connectors.Answer{Method: a.Method, Address: a.Address, Status: a.Status, Headers: a.Headers, Body: string(a.Body)}
			var text string
			if json.Unmarshal(a.Body, &text) == nil {
				answers[i].Body = text
			}
			if err := answers[i].Check(); err != nil {
				return nil, fmt.Errorf("answers, number %d: %v", i+1, err)
			}
		}
		if p.Chat != "" {
			try := connectors.ChatTry{Function: p.Chat, At: connectors.ChatAt{Chat: p.At.Chat, User: p.At.User, Threads: p.At.Threads}, Kept: p.Kept}
			var text string
			if json.Unmarshal(p.Args, &text) == nil && strings.IndexAny(strings.TrimSpace(text), "[{") == 0 {
				return nil, errors.New("args is a JSON list, and this one isn't whole")
			}
			if err := try.Arguments(p.Args); err != nil {
				return nil, fmt.Errorf("args is a JSON list: %v", err)
			}
			return connectors.RehearseChat(ctx, p.Path, try, answers)
		}
		return connectors.Rehearse(ctx, p.Path, p.Tool, p.Input, answers)
	}
	return []toolDef{check, try}
}

// unquoted is JSON that a model wrote as a text inside JSON, as some do.
func unquoted(raw json.RawMessage) json.RawMessage {
	var text string
	if json.Unmarshal(raw, &text) == nil && json.Valid([]byte(text)) {
		return json.RawMessage(text)
	}
	return raw
}
