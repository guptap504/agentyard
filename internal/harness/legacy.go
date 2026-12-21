package harness

import "encoding/json"

// Legacy reads one hook in the wire's old dialect into neutral events: a
// guest from before neutral events sent every harness's hooks as Claude
// Code's event names and snake_case inputs (agy's translated into them,
// its model calls as PreInvocation and PostInvocation). A plain switch,
// kept so an older guest, or hooks it spooled, still count.
func Legacy(event string, raw json.RawMessage) []Event {
	var in struct {
		AgentID          string            `json:"agent_id"`
		SessionID        string            `json:"session_id"`
		Source           string            `json:"source"`
		Reason           string            `json:"reason"`
		Trigger          string            `json:"trigger"`
		NotificationType string            `json:"notification_type"`
		BackgroundTasks  []json.RawMessage `json:"background_tasks"`
		SessionCrons     []json.RawMessage `json:"session_crons"`
		Prompt           string            `json:"prompt"`
		ToolName         string            `json:"tool_name"`
		Error            string            `json:"error"`
	}
	_ = json.Unmarshal(raw, &in) // a non-object input just has no fields
	ev := Event{Kind: Other, Name: event, Subagent: in.AgentID != "", SessionID: in.SessionID, Source: in.Source, Reason: in.Reason, Tool: in.ToolName}
	switch event {
	case "SessionStart":
		ev.Kind = SessionStart
	case "UserPromptSubmit":
		ev.Kind, ev.Prompt = PromptSubmitted, in.Prompt
	case "PreToolUse":
		ev.Kind = ToolStart
	case "PostToolUse", "PostToolBatch":
		ev.Kind = ToolEnd
	case "PostToolUseFailure":
		ev.Kind, ev.Error = ToolEnd, in.Error
	case "PermissionDenied", "ElicitationResult":
		ev.Kind = PermissionAnswered
	case "PreInvocation", "PostInvocation":
		ev.Kind = Busy
	case "PermissionRequest":
		ev.Kind = PermissionAsked
	case "Elicitation":
		ev.Kind = Question
	case "Notification":
		switch in.NotificationType {
		case "permission_prompt", "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input":
			ev.Kind, ev.Late = PermissionAsked, true
		case "idle_prompt":
			ev.Kind = IdleNote
		}
	case "Stop":
		ev.Kind, ev.Background = TurnEnd, len(in.BackgroundTasks)+len(in.SessionCrons)
	case "Interrupt":
		ev.Kind = Interrupted
	case "StopFailure":
		ev.Kind, ev.Error = Error, in.Error
	case "PreCompact", "PostCompact":
		ev.Kind, ev.Manual, ev.Done = Compact, in.Trigger == "manual", event == "PostCompact"
	case "SessionEnd":
		ev.Kind = SessionEnd
		ev.Continues = in.Reason == "clear" || in.Reason == "resume"
		ev.UserExit = in.Reason == "prompt_input_exit"
	}
	return []Event{ev}
}
