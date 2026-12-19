package guest

import (
	"bytes"
	"encoding/json"
	"strings"
)

// agy (Google Antigravity CLI) hooks (P9 Results 5). agy's handlers get
// camelCase JSON and must print JSON; its events aren't Claude's. The relay
// translates each one into the broker's hook wire, which speaks Claude's
// event names and snake_case inputs, so one state machine serves both:
//
//	SessionStart                      → SessionStart (source startup)
//	PreInvocation, invocationNum 0    → UserPromptSubmit, prompt = lastUserInput (delivery confirmation)
//	PreInvocation n>0, PostInvocation → PreInvocation, PostInvocation (working)
//	PreToolUse                        → PreToolUse
//	PostToolUse                       → PostToolUse, or PostToolUseFailure with its error
//	Stop ERROR                        → StopFailure (error)
//	Stop USER_CANCELED                → Interrupt (idle)
//	Stop, fullyIdle false             → Stop with one background task (waiting)
//	Stop, otherwise                   → Stop (idle)
//
// A hook from a conversation other than the root one (a subagent's) gets
// agent_id, which the state machine ignores, as for Claude's subagents.
// Every translated input keeps harness "agy" and the original event name.

// HarnessAgy names agy in `agentyard guest hook --harness agy`.
const HarnessAgy = "agy"

type agyHookInput struct {
	Event              string `json:"hookEventName"`
	ConversationID     string `json:"conversationId"`
	RootConversationID string `json:"rootConversationId"`
	LastUserInput      string `json:"lastUserInput"`
	InvocationNum      *int   `json:"invocationNum"`
	ToolCall           *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"toolCall"`
	Error             string `json:"error"`
	TerminationReason string `json:"terminationReason"`
	FullyIdle         *bool  `json:"fullyIdle"`
	ModelName         string `json:"modelName"`
	Cwd               string `json:"cwd"`
}

// TranslateAgyHook turns one agy hook (event from the command line, ""
// for the payload's hookEventName) into the broker's event and input.
func TranslateAgyHook(event string, raw json.RawMessage) (string, json.RawMessage) {
	var in agyHookInput
	_ = json.Unmarshal(raw, &in) // a non-object input has no fields
	if event == "" {
		event = in.Event
	}
	out := map[string]any{"harness": HarnessAgy, "agy_event": event}
	if in.ConversationID != "" {
		out["session_id"] = in.ConversationID
	}
	if in.RootConversationID != "" && in.ConversationID != "" && in.RootConversationID != in.ConversationID {
		out["agent_id"] = in.ConversationID
	}
	if in.ModelName != "" {
		out["model"] = in.ModelName
	}
	if in.Cwd != "" {
		out["cwd"] = in.Cwd
	}
	ev := event
	switch event {
	case "SessionStart":
		out["source"] = "startup"
	case "PreInvocation":
		if in.InvocationNum != nil {
			out["invocation"] = *in.InvocationNum
		}
		if in.InvocationNum != nil && *in.InvocationNum == 0 {
			ev = "UserPromptSubmit"
			out["prompt"] = in.LastUserInput
		}
	case "PostInvocation":
		if in.InvocationNum != nil {
			out["invocation"] = *in.InvocationNum
		}
	case "PreToolUse", "PostToolUse":
		if in.ToolCall != nil {
			out["tool_name"], out["tool_use_id"] = in.ToolCall.Name, in.ToolCall.ID
		}
		if event == "PostToolUse" && in.Error != "" {
			ev = "PostToolUseFailure"
			out["error"] = in.Error
		}
	case "Stop":
		out["termination_reason"] = in.TerminationReason
		switch {
		case in.TerminationReason == "ERROR":
			ev = "StopFailure"
			out["error"] = in.Error
		case in.TerminationReason == "USER_CANCELED":
			ev = "Interrupt"
		default:
			bg := []any{}
			if in.FullyIdle != nil && !*in.FullyIdle {
				bg = append(bg, map[string]any{"source": "agy", "why": "not fully idle"})
			}
			out["background_tasks"] = bg
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return ev, raw
	}
	return ev, b
}

// agyOutput is what an agy hook prints (agy needs JSON): for SessionStart
// the broker's brief and the spec's instructions as injectSteps system
// messages, otherwise {}.
func agyOutput(event, brief, instructions string) string {
	// SessionStart's brief, or a changed one with a prompt (PreInvocation
	// 0: the broker answers that only when the mesh changed).
	if event != "SessionStart" && (event != "PreInvocation" || brief == "") {
		return "{}"
	}
	var steps []any
	for _, m := range []string{brief, instructions} {
		if m = strings.TrimSpace(m); m != "" {
			steps = append(steps, map[string]any{"systemMessage": map[string]any{"systemMessage": m}})
		}
	}
	if len(steps) == 0 {
		return "{}"
	}
	b, err := json.Marshal(map[string]any{"injectSteps": steps})
	if err != nil {
		return "{}"
	}
	return string(b)
}

// agyInstructions are the MCP server instructions for agy, which names
// the tools mcp_agentyard_<tool> and has no background hand-off.
const agyInstructions = `agentyard links you to peer agents, each working in its own project in its own VM. ` +
	`Delegate changes in a peer's project with mcp_agentyard_a2a_send_task instead of making them yourself. ` +
	`agentyard task ids look like t-N. ` +
	`Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call mcp_agentyard_a2a_reply once.`

// agySendTaskWait replaces the wait paragraph of a2a_send_task's
// description: agy cancels MCP calls at 3 minutes and can't move one to
// the background, so agentyard returns a long wait at about 2 minutes.
const agySendTaskWait = "wait=true (the default): the call waits for the reply and returns it as its result, for up to about 2 minutes. " +
	"If the peer takes longer, the call returns status working with the task id, and the reply is typed into your conversation later as a message " +
	"starting [a2a reply · from <peer> · task t-N]: carry on with other work or end your turn; don't poll and don't send the task again."

// agyTools adapts the tool descriptions to agy: no Claude Code background
// tasks, and the wait cap above.
func agyTools(defs []toolDef) []toolDef {
	for i := range defs {
		t := *defs[i].tool
		d := t.Description
		if t.Name == "a2a_send_task" {
			if a := strings.Index(d, "wait=true (the default)"); a >= 0 {
				if e := strings.Index(d[a:], "\n\n"); e >= 0 {
					d = d[:a] + agySendTaskWait + d[a+e:]
				}
			}
			d = strings.ReplaceAll(d, "Ending a wait (Esc, stopping the background task, the timeout)", "Ending a wait (Esc, the timeout)")
		}
		d = strings.ReplaceAll(d, " Never Claude Code's background task id.", "")
		d = strings.ReplaceAll(d, ", or stopping Claude Code's background task for it,", "")
		if t.Name == "a2a_get_task" {
			if a := strings.Index(d, "Claude Code's own background task ids"); a >= 0 {
				if e := strings.Index(d[a:], "With no task_id"); e >= 0 {
					d = d[:a] + d[a+e:]
				}
			}
		}
		t.Description = d
		// The task_id descriptions in the schemas say the same.
		if b, err := json.Marshal(t.InputSchema); err == nil {
			b = bytes.ReplaceAll(b, []byte(" Never Claude Code's background task id."), nil)
			var schema map[string]any
			if json.Unmarshal(b, &schema) == nil {
				t.InputSchema = schema
			}
		}
		defs[i].tool = &t
	}
	return defs
}
