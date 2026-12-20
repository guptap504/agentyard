package guest

import (
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/guptap504/agentyard/internal/wire"
)

// RoleOrchestrator is `agentyard guest mcp --role orchestrator`: the a2a
// tools and the agentyard_* ones. The broker checks every call, so the
// role only decides what's listed.
const RoleOrchestrator = "orchestrator"

const reasonDesc = "Why, in a sentence: the user sees it in agentyard's Activity, under your name."

func arr(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func boolean(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

// adminTools are the orchestrator's agentyard_* tools.
func adminTools() []toolDef {
	pass := func(args json.RawMessage, _ string) (any, error) {
		if len(args) == 0 || string(args) == "null" {
			return struct{}{}, nil
		}
		var v map[string]any
		if err := decode(args, &v); err != nil {
			return nil, err
		}
		return json.RawMessage(args), nil
	}
	reads := func(string) string { return "It only reads, so it's safe to call again." }
	changes := func(string) string {
		return "It may or may not have happened. Once the broker is back (in a few seconds), call agentyard_status to see, before trying again."
	}
	agent := func(what string) map[string]any {
		return obj(map[string]any{"agent": str(what), "reason": str(reasonDesc)}, "agent", "reason")
	}
	def := func(name, title, desc string, schema map[string]any, readOnly, destructive bool) toolDef {
		ann := &mcp.ToolAnnotations{Title: title, OpenWorldHint: &no}
		if readOnly {
			ann.ReadOnlyHint, ann.IdempotentHint = true, true
		} else if destructive {
			ann.DestructiveHint = &yes
		} else {
			ann.DestructiveHint = &no
		}
		lost := changes
		if readOnly {
			lost = reads
		}
		return toolDef{tool: &mcp.Tool{Name: name, Description: desc, InputSchema: schema, Annotations: ann}, params: pass, lost: lost}
	}
	return []toolDef{
		def(wire.MethodStatus, "agentyard status",
			"Every agent agentyard runs, on this machine and the ones it's linked to: address, state, harness, model, lifecycle, isolation, "+
				"whether it's yours (one of the projects you coordinate, which you may start, stop and restart), who it may send tasks to, "+
				"and whether a restart would apply changed settings (stale, changes) or replace its VM (new_vm). Also whether delivery is paused.",
			obj(map[string]any{}), true, false),
		def(wire.MethodStart, "Start a agentyard agent",
			"Start one of your projects' agents (agentyard_status: yours). It starts with its harness and session where it left off. "+
				"You don't need it to send a task: a2a_send_task starts a stopped peer itself.",
			agent("The agent's address, as agentyard_status gives it."), false, false),
		def(wire.MethodStop, "Stop a agentyard agent",
			"Stop one of your projects' agents: its harness, and its VM if it has one. The task it's working on is cut off and goes back to its sender; "+
				"a new task starts it again. Use it to free a machine's memory, or before changing what it runs.",
			agent("The agent's address, as agentyard_status gives it."), false, true),
		def(wire.MethodRestart, "Restart a agentyard agent",
			"Restart one of your projects' agents: its harness starts again with --continue, from its current settings (so a stale agent picks up "+
				"changed settings). When that would replace its VM (agentyard_status: new_vm), it waits for the user's approval.",
			agent("The agent's address, as agentyard_status gives it."), false, true),
		def(wire.MethodAddProject, "Add a agentyard project",
			"Add a folder as a project with its own agent, as the user would in agentyard's Add a project: on this machine, or on host "+
				"(a machine agentyard_status lists). It becomes one of yours unless coordinate is false. Its agent starts with its first task. "+
				"The home folder, folders above it, and hidden or Library folders in it are the user's to add. No isolation waits for the user's approval.",
			obj(map[string]any{
				"path":        str("The folder: absolute, or starting with ~/."),
				"name":        str("Its agent's name ([a-z0-9-], unique). Default: from the folder's name."),
				"host":        str("Another machine to add it on, by the name agentyard_status gives it. Default: this machine."),
				"description": str("What the project is, in a line, for its peers."),
				"harness":     str("claude (the default) or agy."),
				"model":       str("The model. Default: the harness's."),
				"isolation":   str("vm, gvisor, container or none. Default: the machine's best. none waits for the user's approval."),
				"toolchains":  arr("Toolchains its sandbox gets: go, node, python, rust, ruby, java, cmake. Default: what the folder's files call for."),
				"coordinate":  boolean("Make it one of your projects (default true)."),
				"reason":      str(reasonDesc),
			}, "path", "reason"), false, false),
		def(wire.MethodRemoveProject, "Remove a agentyard project",
			"Take a project out of agentyard: its agent stops and takes no more tasks. Its VM, logins and history are kept, so adding it again "+
				"carries on; purge deletes them too, and waits for the user's approval. Its folder is never touched.",
			obj(map[string]any{
				"agent":  str("The project's agent, as agentyard_status gives it."),
				"purge":  boolean("Also delete its VM, logins and history (waits for the user's approval)."),
				"reason": str(reasonDesc),
			}, "agent", "reason"), false, true),
		def(wire.MethodGetSettings, "Get a agentyard project's settings",
			"A project's settings, as agentyard's settings sheet shows them: description, harness, model, isolation, lifecycle, inbound, "+
				"approval_required, toolchains, egress, mounts and the rest. agentyard_set_settings takes the same keys.",
			obj(map[string]any{"agent": str("The project's agent, as agentyard_status gives it.")}, "agent"), true, false),
		def(wire.MethodSetSettings, "Change a agentyard project's settings",
			"Change some of a project's settings: the keys of agentyard_get_settings's result, with their new values; the rest stay. "+
				"A running agent uses them from its next restart (agentyard_restart). Isolation none waits for the user's approval. You can't change your own.",
			obj(map[string]any{
				"agent":    str("The project's agent, as agentyard_status gives it."),
				"settings": map[string]any{"type": "object", "description": "The keys to change, as agentyard_get_settings names them, with their new values."},
				"reason":   str(reasonDesc),
			}, "agent", "settings", "reason"), false, false),
		def(wire.MethodLink, "Link agentyard agents",
			"Let from send tasks to to (and to to from, unless one_way). A link from you to a project makes it one of yours; "+
				"a link to you is one way only: you take tasks from the user alone.",
			obj(map[string]any{"from": str("An agent's address."), "to": str("Another agent's address."), "one_way": boolean("Only from sends to to."), "reason": str(reasonDesc)}, "from", "to", "reason"), false, false),
		def(wire.MethodUnlink, "Unlink agentyard agents",
			"Take back a link: from may no longer send tasks to to (nor to to from, unless one_way). Tasks already sent carry on. "+
				"Unlinking a project from you makes it no longer yours; you keep at least one.",
			obj(map[string]any{"from": str("An agent's address."), "to": str("Another agent's address."), "one_way": boolean("Only from's link to to."), "reason": str(reasonDesc)}, "from", "to", "reason"), false, false),
		def(wire.MethodPause, "Pause agentyard delivery",
			"Hold new tasks on this machine until agentyard_resume: one trace (tr-N), or with none all of them. Work already delivered carries on.",
			obj(map[string]any{"trace": str("The trace to pause, like tr-3. Default: all delivery."), "reason": str(reasonDesc)}, "reason"), false, false),
		def(wire.MethodResume, "Resume agentyard delivery",
			"Deliver again what agentyard_pause held: one trace, or with none all of them.",
			obj(map[string]any{"trace": str("The trace to resume. Default: all delivery."), "reason": str(reasonDesc)}, "reason"), false, false),
	}
}
