package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/wire"
)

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
		if p.Event == "PreInvocation" { // the mesh changed: a new brief with the prompt
			return wire.HookResult{Stdout: "agentyard: your peers changed"}, nil
		}
		return wire.HookResult{}, nil
	})
	run := func(event, input string) string {
		var out bytes.Buffer
		Hook(context.Background(), HookOptions{Event: event, Harness: "agy", Stdin: strings.NewReader(input), Stdout: &out, Getenv: e.getenv, TTY: func() string { return e.tty }})
		return out.String()
	}
	out := run("SessionStart", `{"hookEventName":"SessionStart","conversationId":"c1","rootConversationId":"c1","lastUserInput":"hi"}`)
	if !strings.Contains(out, `"injectSteps"`) || !strings.Contains(out, "you are `frontend`") || !strings.Contains(out, "Reply with diffs.") || !json.Valid([]byte(out)) {
		t.Errorf("SessionStart printed %q", out)
	}
	if out := run("PreInvocation", `{"hookEventName":"PreInvocation","invocationNum":0,"lastUserInput":"[a2a · from b · task t-1] go"}`); !strings.Contains(out, `"injectSteps"`) || !strings.Contains(out, "peers changed") {
		t.Errorf("PreInvocation with a changed brief printed %q", out)
	}
	if got := b.hookEvents(); !slices.Equal(got, []string{"SessionStart", "PreInvocation"}) {
		t.Fatalf("broker got %v", got)
	}
	b.mu.Lock()
	h := b.hooks[1]
	b.mu.Unlock()
	if h.Harness != "agy" || len(h.Events) != 1 || h.Events[0].Kind != harness.PromptSubmitted || h.Events[0].Prompt != "[a2a · from b · task t-1] go" {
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
	a, _ := harness.Get("agy")
	for _, td := range adaptTools(a.Context().Tools, tools()) {
		schema, _ := json.Marshal(td.tool.InputSchema)
		d := td.tool.Description + string(schema)
		if strings.Contains(d, "Claude Code") {
			t.Errorf("%s mentions Claude Code: %s", td.tool.Name, d)
		}
		if td.tool.Name == wire.MethodSendTask && !strings.Contains(d, "as an agy background task until the peer replies") {
			t.Errorf("send_task: %s", d)
		}
	}
	for _, td := range tools() { // Claude's are unchanged
		if td.tool.Name == wire.MethodSendTask && !strings.Contains(td.tool.Description, "Claude Code moves the call to the background") {
			t.Error("Claude's send_task description changed")
		}
	}
}
