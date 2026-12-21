package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness/agy"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// p9Turn is P9's recorded tool turn: the hooks agy 1.5.32 fired for one
// prompt that called mcp_agentyard_a2a_ping, in order, with their stdin.
func p9Turn(t *testing.T) []struct {
	Label string          `json:"label"`
	Stdin json.RawMessage `json:"stdin"`
} {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "agy-hooks-tool-turn.json"))
	if err != nil {
		t.Fatal(err)
	}
	var turn []struct {
		Label string          `json:"label"`
		Stdin json.RawMessage `json:"stdin"`
	}
	if err := json.Unmarshal(b, &turn); err != nil {
		t.Fatal(err)
	}
	return turn
}

// agyEvent is the hook's command-line event (the label minus P9's suffix).
func agyEvent(label string) string { e, _, _ := strings.Cut(label, "-"); return e }

func TestTranslateAgyP9Turn(t *testing.T) {
	var events []string
	var ins []map[string]any
	for _, h := range p9Turn(t) {
		ev, in := agy.TranslateHook(agyEvent(h.Label), h.Stdin)
		events = append(events, ev)
		var m map[string]any
		if err := json.Unmarshal(in, &m); err != nil {
			t.Fatalf("%s: %v", h.Label, err)
		}
		ins = append(ins, m)
	}
	want := []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PostInvocation", "PreInvocation", "PostInvocation", "Stop"}
	if !slices.Equal(events, want) {
		t.Fatalf("events %v, want %v", events, want)
	}
	if ins[1]["prompt"] != `CALL:a2a_ping:{"toolSummary":"ping the broker"}` {
		t.Errorf("prompt %v: delivery confirmation needs lastUserInput", ins[1]["prompt"])
	}
	if ins[2]["tool_name"] != "mcp_agentyard_a2a_ping" || ins[2]["tool_use_id"] != "ba77bbae-0cfd-4084-894d-0b587ca423a7" {
		t.Errorf("PreToolUse %v", ins[2])
	}
	for i, m := range ins {
		if m["harness"] != "agy" || m["session_id"] != "18ab9600-af07-4d0a-a7fb-0be4ef870931" || m["agent_id"] != nil {
			t.Errorf("%s: %v", events[i], m)
		}
		if i != 1 && m["prompt"] != nil {
			t.Errorf("%s carries the prompt", events[i])
		}
	}
	if bg, ok := ins[7]["background_tasks"].([]any); !ok || len(bg) != 0 {
		t.Errorf("Stop %v", ins[7])
	}
}

// TestAgyStateMap runs P9's turn, plus the other Stop endings, through the
// state machine: SessionStart idle → working through the turn → Stop idle;
// fullyIdle false waiting; ERROR error; USER_CANCELED idle.
func TestAgyStateMap(t *testing.T) {
	m := state.New()
	at := time.Unix(1000, 0)
	var got []state.State
	apply := func(ev string, in json.RawMessage) {
		at = at.Add(time.Second)
		e, tin := agy.TranslateHook(ev, in)
		m.Apply(state.Hook{Event: e, Input: tin, At: at})
		m.Apply(state.Screen{Box: state.BoxEmpty, At: at}) // past the start check
		got = append(got, m.State(at))
	}
	for _, h := range p9Turn(t) {
		apply(agyEvent(h.Label), h.Stdin)
	}
	want := []state.State{state.Idle, state.Working, state.Working, state.Working, state.Working, state.Working, state.Working, state.Idle}
	if !slices.Equal(got, want) {
		t.Errorf("P9 turn: %v, want %v", got, want)
	}
	for _, c := range []struct {
		in   string
		want state.State
	}{
		{`{"hookEventName":"Stop","terminationReason":"NO_TOOL_CALL","fullyIdle":false}`, state.Waiting},
		{`{"hookEventName":"Stop","terminationReason":"NO_TOOL_CALL","fullyIdle":true}`, state.Idle},
		{`{"hookEventName":"Stop","terminationReason":"ERROR","error":"generating and executing: Error 400, API key not valid"}`, state.Error},
		{`{"hookEventName":"PreInvocation","invocationNum":0,"lastUserInput":"[a2a · from x · task t-1] hi"}`, state.Working},
		{`{"hookEventName":"Stop","terminationReason":"USER_CANCELED"}`, state.Idle},
		{`{"hookEventName":"Stop","terminationReason":"INJECTED_RESPONSE","fullyIdle":true}`, state.Idle},
	} {
		got = nil
		var in struct {
			Event string `json:"hookEventName"`
		}
		json.Unmarshal([]byte(c.in), &in)
		apply(in.Event, json.RawMessage(c.in))
		if got[0] != c.want {
			t.Errorf("%s → %s, want %s", c.in, got[0], c.want)
		}
	}
	// A subagent's (another conversation's) hooks don't move the state.
	before := m.State(at)
	apply("PreToolUse", json.RawMessage(`{"conversationId":"sub","rootConversationId":"root","toolCall":{"name":"x"}}`))
	if got[len(got)-1] != before {
		t.Errorf("subagent hook moved %s → %s", before, got[len(got)-1])
	}
}

func TestTranslateAgyEdges(t *testing.T) {
	ev, in := agy.TranslateHook("PostToolUse", json.RawMessage(`{"hookEventName":"PostToolUse","error":"MCP tool call to server \"agentyard\" timed out after 3m0s","toolCall":{"id":"x","name":"mcp_agentyard_a2a_send_task"}}`))
	if ev != "PostToolUseFailure" || !strings.Contains(string(in), "timed out") {
		t.Errorf("%s %s", ev, in)
	}
	ev, _ = agy.TranslateHook("", json.RawMessage(`{"hookEventName":"PreInvocation","invocationNum":3}`))
	if ev != "PreInvocation" {
		t.Errorf("event from the payload: %s", ev)
	}
	ev, in = agy.TranslateHook("Stop", json.RawMessage(`"not json"`))
	if ev != "Stop" || !json.Valid(in) {
		t.Errorf("non-object: %s %s", ev, in)
	}
}

func TestAgyOutput(t *testing.T) {
	if o := agy.Reply("Stop", "brief", ""); o != "{}" {
		t.Errorf("Stop printed %s", o)
	}
	if o := agy.Reply("SessionStart", "", ""); o != "{}" {
		t.Errorf("no brief: %s", o)
	}
	var v struct {
		Steps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal([]byte(agy.Reply("SessionStart", "agentyard brief: you are `a`", "Be terse.")), &v); err != nil || len(v.Steps) != 2 ||
		v.Steps[0].SystemMessage.SystemMessage != "agentyard brief: you are `a`" || v.Steps[1].SystemMessage.SystemMessage != "Be terse." {
		t.Errorf("injectSteps %+v %v", v, err)
	}
}

// TestHookAgy is the relay end to end against a fake broker: agy's camelCase
// payload goes out as the broker's event, the answer comes back as JSON
// (injectSteps for SessionStart, {} otherwise), and with no broker it still
// prints {} (agy needs JSON, and fails open).
func TestHookAgy(t *testing.T) {
	e := newHookEnv(t)
	b := newFakeBroker(t, e.dir)
	b.handle(wire.MethodHook, func(fc *fakeCall) (any, *wire.Error) {
		var p wire.HookParams
		fc.m.DecodeParams(&p)
		if p.Event == "SessionStart" && p.Harness == "agy" {
			return wire.HookResult{Stdout: "agentyard brief: you are `frontend`", Instructions: "Reply with diffs."}, nil
		}
		if p.Event == "UserPromptSubmit" { // the mesh changed: a new brief with the prompt
			return wire.HookResult{Stdout: "agentyard: your peers changed"}, nil
		}
		return wire.HookResult{}, nil
	})
	run := func(event, input string) string {
		var out bytes.Buffer
		Hook(context.Background(), HookOptions{Event: event, Harness: agy.Name, Stdin: strings.NewReader(input), Stdout: &out, Getenv: e.getenv, TTY: func() string { return e.tty }})
		return out.String()
	}
	out := run("SessionStart", `{"hookEventName":"SessionStart","conversationId":"c1","rootConversationId":"c1","lastUserInput":"hi"}`)
	if !strings.Contains(out, `"injectSteps"`) || !strings.Contains(out, "you are `frontend`") || !strings.Contains(out, "Reply with diffs.") || !json.Valid([]byte(out)) {
		t.Errorf("SessionStart printed %q", out)
	}
	if out := run("PreInvocation", `{"hookEventName":"PreInvocation","invocationNum":0,"lastUserInput":"[a2a · from b · task t-1] go"}`); !strings.Contains(out, `"injectSteps"`) || !strings.Contains(out, "peers changed") {
		t.Errorf("PreInvocation with a changed brief printed %q", out)
	}
	if got := b.hookEvents(); !slices.Equal(got, []string{"SessionStart", "UserPromptSubmit"}) {
		t.Fatalf("broker got %v", got)
	}
	b.mu.Lock()
	h := b.hooks[1]
	b.mu.Unlock()
	if h.Harness != "agy" || !strings.Contains(string(h.Input), `"prompt":"[a2a · from b · task t-1] go"`) {
		t.Errorf("hook params %+v %s", h, h.Input)
	}
	b.stop()
	if out := run("Stop", `{"hookEventName":"Stop","terminationReason":"NO_TOOL_CALL","fullyIdle":true}`); strings.TrimSpace(out) != "{}" {
		t.Errorf("broker down: printed %q", out)
	}
	if sp := e.spool(); len(sp) != 1 || sp[0].Event != "Stop" || sp[0].Harness != "agy" {
		t.Errorf("spool %+v", sp)
	}
}

func TestAgyToolDescriptions(t *testing.T) {
	for _, td := range adaptTools(agy.Tool, tools()) {
		schema, _ := json.Marshal(td.tool.InputSchema)
		d := td.tool.Description + string(schema)
		if strings.Contains(d, "Claude Code") {
			t.Errorf("%s mentions Claude Code: %s", td.tool.Name, d)
		}
		if td.tool.Name == wire.MethodSendTask && !strings.Contains(d, "up to about 2 minutes") {
			t.Errorf("send_task: %s", d)
		}
	}
	for _, td := range tools() { // Claude's are unchanged
		if td.tool.Name == wire.MethodSendTask && !strings.Contains(td.tool.Description, "Claude Code moves the call to the background") {
			t.Error("Claude's send_task description changed")
		}
	}
}
