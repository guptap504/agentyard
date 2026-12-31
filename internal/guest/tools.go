package guest

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/guptap504/agentyard/internal/wire"
)

// The tool descriptions are written for the model: they are all it knows
// about when to wait, which id to pass, and what ends a peer's work.

// instructions are the MCP server instructions (Claude Code adds them to the
// system prompt). The SessionStart brief says who the peers are.
const instructions = `agentyard links you to peer agents, each working in its own project in its own VM. ` +
	`Delegate changes in a peer's project with a2a_send_task instead of making them yourself. ` +
	`agentyard task ids look like t-N; Claude Code's own background task ids are different and agentyard doesn't know them. ` +
	`Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call a2a_reply once.`

type toolDef struct {
	tool *mcp.Tool
	// params turns the model's arguments plus Claude's tool-use id into
	// the broker's params.
	params func(args json.RawMessage, toolUseID string) (any, error)
	// local answers the call here, without the broker.
	local func(ctx context.Context, params any) (any, error)
	// first does what the call needs before it's made, with calls of its
	// own (send), and returns its params (nil: nothing).
	first func(params any, send func(method string, params any) (json.RawMessage, error)) (any, error)
	// lost is what to do when the connection died mid-call. taskID is the
	// agentyard task id, if the call learnt one.
	lost func(taskID string) string
	// result is what the model gets of the broker's answer (nil: its JSON).
	result func(raw json.RawMessage) *mcp.CallToolResult
}

var (
	no  = false
	yes = true
)

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

const taskIDDesc = "The agentyard task id, like t-12: from an a2a_send_task result or progress message, or from the header of an [a2a …] message. Never Claude Code's background task id."

func decode(args json.RawMessage, v any) error {
	if len(args) == 0 || string(args) == "null" {
		return nil
	}
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("invalid arguments: %v", err)
	}
	return nil
}

func tools() []toolDef {
	return []toolDef{
		{
			tool: &mcp.Tool{
				Name: wire.MethodListPeers,
				Description: "List the agents you may delegate to in this agentyard mesh: name, address, project description, harness, " +
					"live state (stopped, starting, idle, working, waiting, blocked, error) and how each accepts messages. " +
					"Only peers you're allowed to message are listed. A stopped peer can still be sent a task: agentyard starts it. " +
					"Use it for fresh state; your session brief already names your peers.",
				InputSchema: obj(map[string]any{}),
				Annotations: &mcp.ToolAnnotations{Title: "List agentyard peers", ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &no},
			},
			params: func(args json.RawMessage, _ string) (any, error) { return struct{}{}, nil },
			lost:   func(string) string { return "It only reads, so it's safe to call again." },
		},
		{
			tool: &mcp.Tool{
				Name: wire.MethodSendTask,
				Description: "Delegate work to a peer agent. The peer works in its own project (its own repo, in its own VM) and replies with " +
					"a summary, the commit, test results, and any deviations from what you asked or breaking changes: read those first. " +
					"Use it whenever you need a change in a peer's project, instead of making the change or working around it yourself. " +
					"The peer can't see your conversation, so the message must stand alone: say exactly what you need, why, and how you'll check it.\n\n" +
					"wait=true (the default): the call waits for the reply and returns it as its result. Use it when your next step depends on the reply. " +
					"If the peer takes longer than about 2 minutes, Claude Code moves the call to the background and you're notified with the result when " +
					"it arrives: carry on with other work or end your turn; don't poll and don't send the task again.\n\n" +
					"wait=false: returns the agentyard task id (t-N) at once, and the reply is later typed into your conversation as a message " +
					"starting [a2a reply · from <peer> · task t-N]. Use it when you have other work to do meanwhile, or are sending tasks to several peers at once.\n\n" +
					"Ending a wait (Esc, stopping the background task, the timeout) never stops the peer's work: the reply still comes, typed in. " +
					"Only a2a_cancel_task stops it.",
				InputSchema: obj(map[string]any{
					"peer":    str("The peer's name, as in your brief or a2a_list_peers (e.g. backend)."),
					"message": str("What you need the peer to do, self-contained: the peer sees only this."),
					"wait": map[string]any{"type": "boolean", "default": true,
						"description": "true (default): wait in this call for the reply. false: return the task id now; the reply is typed in later."},
					"timeout": map[string]any{"type": "integer", "minimum": 1, "maximum": 3600,
						"description": "With wait=true, the longest to wait, in seconds (default 1800, at most 3600). At the cap the result says status working, and the reply is typed in later."},
				}, "peer", "message"),
				Annotations: &mcp.ToolAnnotations{Title: "Delegate a task to an agentyard peer", DestructiveHint: &no, OpenWorldHint: &no},
			},
			params: func(args json.RawMessage, tu string) (any, error) {
				var p wire.SendTaskParams
				if err := decode(args, &p); err != nil {
					return nil, err
				}
				p.ToolUseID = tu
				return p, nil
			},
			lost: func(id string) string {
				if id != "" {
					return fmt.Sprintf("The broker had already created task %s and still owns it: the peer goes on with it, and its reply will reach you. "+
						"Don't send it again. Once the broker is back, call a2a_get_task with task_id %q to see where it is.", id, id)
				}
				return "The task may or may not have been created. Don't send it again blindly: once the broker is back (in a few seconds), " +
					"call a2a_get_task with no task_id to list your open tasks, and send it only if it isn't there."
			},
		},
		{
			tool: &mcp.Tool{
				Name: wire.MethodGetTask,
				Description: "Status and result of an agentyard task you sent or received, by its agentyard task id. agentyard task ids look like t-12: " +
					"they're in a2a_send_task's result, its first progress message, and the header of every [a2a …] message. " +
					"Claude Code's own background task ids (random letters, like kstrsmzou) are not agentyard ids: for a backgrounded a2a_send_task, " +
					"just wait for its notification, or call this with no task_id. With no task_id, or an id agentyard doesn't know, it lists your open tasks.",
				InputSchema: obj(map[string]any{"task_id": str(taskIDDesc + " Leave it out to list your open tasks.")}),
				Annotations: &mcp.ToolAnnotations{Title: "Get an agentyard task", ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &no},
			},
			params: func(args json.RawMessage, tu string) (any, error) {
				var p wire.TaskIDParams
				if err := decode(args, &p); err != nil {
					return nil, err
				}
				p.ToolUseID = tu
				return p, nil
			},
			lost: func(string) string { return "It only reads, so it's safe to call again." },
		},
		{
			tool: &mcp.Tool{
				Name: wire.MethodCheckInbox,
				Description: "Full bodies of your agentyard messages: open tasks sent to you, replies to your tasks you haven't read yet, " +
					"and the tasks you sent that are still open. Use it when a typed message says to, when a message looks cut short, or to catch up after a restart.",
				InputSchema: obj(map[string]any{}),
				Annotations: &mcp.ToolAnnotations{Title: "Check the agentyard inbox", ReadOnlyHint: true, OpenWorldHint: &no},
			},
			params: func(json.RawMessage, string) (any, error) { return struct{}{}, nil },
			lost: func(string) string {
				return "Replies it was returning may now count as read; they stay available by id. Once the broker is back, call a2a_check_inbox again, " +
					"and a2a_get_task with no task_id for your open tasks."
			},
		},
		{
			tool: &mcp.Tool{
				Name: wire.MethodReply,
				Description: "Finish a task sent to you (the messages that start [a2a · from <agent> · task t-N]): call it once, when the work is done " +
					"or you can't do it, with the task_id from the header and a summary the sender can act on. Put the details in artifacts: the files you changed, " +
					"the commit SHA or branch, the test result, deviations (anything you did differently from what was asked, and why) and breaking " +
					"(contract changes the sender must adapt to; leave it out if none). The reply goes straight back to the sender. A task takes one reply.",
				InputSchema: obj(map[string]any{
					"task_id": str("The task you're finishing, from its [a2a · from <agent> · task t-N] header."),
					"summary": str("What you did (or why you couldn't), so the sender can carry on without asking."),
					"artifacts": obj(map[string]any{
						"files":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Files you changed, relative to your project."},
						"commit":     str("The commit SHA with the change."),
						"branch":     str("The branch it's on, if not the current one."),
						"tests":      str("What you ran and the result, e.g. \"go test ./... ok\"."),
						"deviations": str("What you did differently from what was asked, and why."),
						"breaking":   str("Contract changes the sender must adapt to (API shape, renamed fields). Leave it out if none."),
					}),
				}, "task_id", "summary"),
				Annotations: &mcp.ToolAnnotations{Title: "Reply to an agentyard task", DestructiveHint: &no, OpenWorldHint: &no},
			},
			params: func(args json.RawMessage, tu string) (any, error) {
				var p wire.ReplyParams
				if err := decode(args, &p); err != nil {
					return nil, err
				}
				p.ToolUseID = tu
				return p, nil
			},
			lost: func(string) string {
				return "The reply may or may not have been recorded. Once the broker is back (in a few seconds), call a2a_get_task with this task_id: " +
					"if it's completed, the reply went through; if it's still open, reply again."
			},
		},
		{
			tool: &mcp.Tool{
				Name: wire.MethodCancelTask,
				Description: "Cancel a task you delegated, by its agentyard task id (t-N): it closes the task and tells the peer to stop working on it. " +
					"It's the only thing that does: ending an a2a_send_task wait, or stopping Claude Code's background task for it, leaves the peer working.",
				InputSchema: obj(map[string]any{"task_id": str(taskIDDesc)}, "task_id"),
				Annotations: &mcp.ToolAnnotations{Title: "Cancel an agentyard task", DestructiveHint: &yes, OpenWorldHint: &no},
			},
			params: func(args json.RawMessage, tu string) (any, error) {
				var p wire.TaskIDParams
				if err := decode(args, &p); err != nil {
					return nil, err
				}
				p.ToolUseID = tu
				return p, nil
			},
			lost: func(string) string {
				return "Once the broker is back (in a few seconds), call a2a_get_task with this task_id: if it isn't canceled yet, cancel it again."
			},
		},
	}
}
