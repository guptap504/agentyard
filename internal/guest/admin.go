package guest

import (
	"encoding/json"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/wire"
)

// RoleOrchestrator is `agentyard guest mcp --role orchestrator`: the a2a
// tools and all the agentyard_* ones; any other agent gets those for its
// own agent (selfTools). The broker checks every call, so the role only
// decides what's listed.
const RoleOrchestrator = "orchestrator"

const reasonDesc = "Why, in a sentence: the user sees it in agentyard's Activity, under your name."

func arr(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func boolean(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

// adminDef makes an agentyard_* tool: the broker gets the arguments as
// they are.
func adminDef() func(name, title, desc string, schema map[string]any, readOnly, destructive bool) toolDef {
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
		return "It may or may not have happened. Once the broker is back (in a few seconds), agentyard_read_tab or the result of your task shows whether it did, before trying again."
	}
	return func(name, title, desc string, schema map[string]any, readOnly, destructive bool) toolDef {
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
}

// adminTools are the orchestrator's agentyard_* tools.
func adminTools() []toolDef {
	agent := func(what string) map[string]any {
		return obj(map[string]any{"agent": str(what), "reason": str(reasonDesc)}, "agent", "reason")
	}
	def := adminDef()
	return append([]toolDef{
		def(wire.MethodStatus, "agentyard status",
			"Every agent agentyard runs, on this machine and the ones it's linked to: address, state, harness, model, lifecycle, isolation, "+
				"whether it's yours (one of the projects you coordinate, which you may start, stop and restart), who it may send tasks to, "+
				"and whether a restart would apply changed settings (stale, changes) or replace its VM (new_vm). Also whether delivery is paused.",
			obj(map[string]any{}), true, false),
		def(wire.MethodStart, "Start an agentyard agent",
			"Start one of your projects' agents (agentyard_status: yours). It starts with its harness and session where it left off. "+
				"You don't need it to send a task: a2a_send_task starts a stopped peer itself.",
			agent("The agent's address, as agentyard_status gives it."), false, false),
		def(wire.MethodStop, "Stop an agentyard agent",
			"Stop one of your projects' agents, or yourself: its harness, and its VM if it has one. The task it's working on is cut off and goes back to its sender; "+
				"a new task starts it again. Use it to free a machine's memory, or before changing what it runs. Stopping yourself happens a few seconds "+
				"after the result, so reply to your task first.",
			agent("The agent's address, as agentyard_status gives it (yours to stop yourself)."), false, true),
		def(wire.MethodRestart, "Restart an agentyard agent",
			"Restart one of your projects' agents, or yourself: its harness starts again, continuing its conversation, from its current settings (so a stale agent picks up "+
				"changed settings). When that would replace its VM (agentyard_status: new_vm), it waits for the user's approval. Restarting yourself happens a "+
				"few seconds after the result, and this conversation carries on.",
			agent("The agent's address, as agentyard_status gives it (yours to restart yourself)."), false, true),
		def(wire.MethodAddProject, "Add an agentyard project",
			"Add a folder as a project with its own agent, as the user would in agentyard's Add a project: on this machine, or on host "+
				"(a machine agentyard_status lists). It becomes one of yours unless coordinate is false. Its agent starts with its first task. "+
				"It waits for the user's approval: a new folder for an agent is theirs to give. The home folder, folders above it, and hidden or "+
				"Library folders in it are the user's to add.",
			obj(map[string]any{
				"path":        str("The folder: absolute, or starting with ~/."),
				"name":        str("Its agent's name ([a-z0-9-], unique). Default: from the folder's name."),
				"host":        str("Another machine to add it on, by the name agentyard_status gives it. Default: this machine."),
				"description": str("What the project is, in a line, for its peers."),
				"harness":     str(harnessChoices()),
				"model":       str("The model. Default: the harness's."),
				"isolation":   str("vm, gvisor, container or none. Default: the machine's best."),
				"toolchains":  arr("Toolchains its sandbox gets: go, node, python, rust, ruby, java, cmake. Default: what the folder's files call for."),
				"coordinate":  boolean("Make it one of your projects (default true)."),
				"reason":      str(reasonDesc),
			}, "path", "reason"), false, false),
		def(wire.MethodRemoveProject, "Remove an agentyard project",
			"Take a project out of agentyard: its agent stops and takes no more tasks, and the terminals open in its session close (any the user opened: this waits for their approval). Its VM, logins and history are kept, so adding it again "+
				"carries on; purge deletes them too, and waits for the user's approval. Its folder is never touched.",
			obj(map[string]any{
				"agent":  str("The project's agent, as agentyard_status gives it."),
				"purge":  boolean("Also delete its VM, logins and history (waits for the user's approval)."),
				"reason": str(reasonDesc),
			}, "agent", "reason"), false, true),
		def(wire.MethodGetSettings, "Get an agentyard project's settings",
			"A project's settings, as agentyard's settings sheet shows them: description, harness, model, isolation, lifecycle, inbound, "+
				"approval_required, toolchains, egress, mounts and the rest. agentyard_set_settings takes the same keys.",
			obj(map[string]any{"agent": str("The project's agent, as agentyard_status gives it.")}, "agent"), true, false),
		def(wire.MethodSetSettings, "Change an agentyard project's settings",
			"Change some of a project's settings: the keys of agentyard_get_settings's result, with their new values; the rest stay. "+
				"A running agent uses them from its next restart (agentyard_restart). Only your projects', never your own. A change that widens what "+
				"the agent may reach or do (more egress hosts, reads, ports, MCP servers, setup commands or allowed tools; looser permissions or isolation; "+
				"another harness; approval_required off; inbound auto) waits for the user's approval, even when the agent asked you for it.",
			obj(map[string]any{
				"agent":    str("The project's agent, as agentyard_status gives it."),
				"settings": map[string]any{"type": "object", "description": "The keys to change, as agentyard_get_settings names them, with their new values."},
				"reason":   str(reasonDesc),
			}, "agent", "settings", "reason"), false, false),
		def(wire.MethodLink, "Link agentyard agents",
			"Let from send tasks to to (and to to from, unless one_way). A link from you to a project makes it one of yours; "+
				"a link to you is one way only: you take tasks from the user alone. Between two of your projects it's done at once; "+
				"any other link waits for the user's approval.",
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
	}, tabTools(def, "yours or one of your projects' (agentyard_status: yours), by address. Default: yours.")...)
}

// selfTools are every agent's agentyard_* tools, for its own agent.
func selfTools() []toolDef {
	def := adminDef()
	reason := obj(map[string]any{"reason": str(reasonDesc)}, "reason")
	return append([]toolDef{
		def(wire.MethodRestart, "Restart yourself",
			"Restart your own agent: your harness starts again, continuing this conversation, from your current settings "+
				"(a changed setting or MCP server applies). It happens a few seconds after this returns. When it would replace your VM, it waits for "+
				"the user's approval. What your project's .agentyard.yaml asks for that the user hasn't approved (more hosts, ports, MCP servers, "+
				"setup commands, host windows, looser permissions) is left out, and the user is asked; you're told once they decide.",
			reason, false, true),
		def(wire.MethodStop, "Stop yourself",
			"Stop your own agent: your harness, and your sandbox if you have one, a few seconds after this returns. Reply to your task first: the "+
				"task you're on goes back to its sender. A new task, or the user, starts you again.",
			reason, false, true),
	}, tabTools(def, "")...)
}

// tabTools are agentyard_read_tab, _open_tab and _close_tab. agentDesc is
// what the agent argument is ("": no argument, the caller's own tabs).
func tabTools(def func(name, title, desc string, schema map[string]any, readOnly, destructive bool) toolDef, agentDesc string) []toolDef {
	whose := "your"
	with := func(props map[string]any, required ...string) map[string]any {
		if agentDesc != "" {
			props["agent"] = str("Whose tabs: " + agentDesc)
		}
		return obj(props, required...)
	}
	if agentDesc != "" {
		whose = "an agent's"
	}
	tab := str("The tab, by its id or label, as agentyard_read_tab lists them.")
	return []toolDef{
		def(wire.MethodReadTab, "Read a tab",
			"List the tabs of "+whose+" session (the agent's own, where its harness runs, and the shells and programs beside it) and read one's "+
				"output as text: its last lines, or with scroll further back. earlier says there's more above: scroll by lines to read it. "+
				"Default tab: the agent's own.",
			with(map[string]any{
				"tab":    str("The tab to read, by its id or label. Default: the agent's own."),
				"lines":  map[string]any{"type": "integer", "description": "How many lines to read (default 60, at most 400)."},
				"scroll": map[string]any{"type": "integer", "description": "How many lines up from the end to start: 0 (the default) reads the latest output; scroll back by adding lines."},
			}), true, false),
		def(wire.MethodOpenTab, "Open a tab",
			"Open a tab in "+whose+" session, in the same sandbox and folder as the agent: a login shell, or command (a dev server, a watcher, a long "+
				"build), so it runs beside the agent and keeps running. The command runs in the login shell, with its profile (PATH, nvm and so on). "+
				"The user sees it as a tab in agentyard. The tab first prints the command it runs, as `$ npm run dev`, so the user knows what the new "+
				"tab is running: don't add an echo of your own. Read its output with agentyard_read_tab; what ran stays readable after it exits, "+
				"until agentyard_close_tab. When you open a tab that runs a command, start a background monitor on it at once, if you can run one, "+
				"that reads it with agentyard_read_tab: then you see its errors, and when it ends, without the user telling you. Otherwise read it "+
				"yourself later.",
			with(map[string]any{
				"command": arr(`What to run, as argv: ["npm", "run", "dev"]. A shell line: ["sh", "-c", "make 2>&1 | tee build.log"]. Default: a login shell.`),
				"label":   str("The tab's name. Default: the command's name, or shell."),
				"reason":  str(reasonDesc),
			}, "reason"), false, false),
		def(wire.MethodCloseTab, "Close a tab",
			"Close a tab that agentyard_open_tab opened, ending what runs in it. The agent's own tab isn't one (agentyard_stop stops the agent), "+
				"nor a tab the user opened: those are theirs to close.",
			with(map[string]any{"tab": tab, "reason": str(reasonDesc)}, "tab", "reason"), false, true),
	}
}

// harnessChoices is the harness argument's description: "claude (the
// default) or agy.".
func harnessChoices() string {
	names := harness.Names()
	if len(names) == 0 {
		return ""
	}
	names[0] += " (the default)"
	if len(names) == 1 {
		return names[0] + "."
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1] + "."
}
