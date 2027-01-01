package guest

import (
	"encoding/json"
	"maps"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/guptap504/agentyard/internal/wire"
)

// RoleOrchestrator is `agentyard guest mcp --role orchestrator`: the a2a
// tools and all the agentyard_* ones; any other agent gets those for its
// own agent and its subagents (selfTools). The broker checks every call, so the role only
// decides what's listed.
const RoleOrchestrator = "orchestrator"

const reasonDesc = "Why, in a sentence: the user sees it in agentyard's Activity, under your name."

func arr(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func boolean(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

// with adds more to a tool's arguments.
func with(args, more map[string]any) map[string]any {
	maps.Copy(args, more)
	return args
}

// adminDefFunc makes an agentyard_* tool.
type adminDefFunc func(name, title, desc string, schema map[string]any, readOnly, destructive bool) toolDef

// adminDef makes an agentyard_* tool: the broker gets the arguments as
// they are.
func adminDef() adminDefFunc {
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
			"Every agent agentyard runs, on this machine and the ones it's linked to, how many are in each state, and who waits for the user (need_user). Of each: address, state, harness, model, lifecycle, isolation, "+
				"whether it's yours (one of the projects you coordinate, which you may start, stop and restart), who it may send tasks to, "+
				"and whether a restart would apply changed settings (stale, changes) or replace its VM (new_vm). Also whether delivery is paused.",
			obj(map[string]any{}), true, false),
		def(wire.MethodInspect, "See how an agent is doing", wire.InspectAbout+" Yourself, or one of yours.", obj(wire.InspectArgs("as agentyard_status gives it"), "agent"), true, false),
		def(wire.MethodTasks, "See agents' tasks", wire.TasksAbout, obj(wire.TasksArgs("yours and your agents'")), true, false),
		def(wire.MethodActivity, "See what happened lately", wire.ActivityAbout, obj(wire.ActivityArgs("yours and your agents'")), true, false),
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
		def(wire.MethodAddAgent, "Add an agent",
			wire.AddAgentAbout+"A project or a scratch agent becomes one of yours unless coordinate is false. A project's agent starts with its first task; the others start at once. "+
				"It waits for the user's approval: a new agent is theirs to give. The home folder, folders above it, and hidden or "+
				"Library folders in it are the user's to add.",
			obj(with(wire.AddAgentArgs(), map[string]any{
				"coordinate": boolean("Make it one of yours, to manage (default true; not for an orchestrator)."),
				"reason":     str(reasonDesc),
			}), "reason"), false, false),
		addSubagent(def, "yours (default), or one of your projects'."),
		def(wire.MethodRemoveAgent, "Remove an agent",
			"Take an agent out of agentyard, a project's, a scratch one, an orchestrator or a subagent: it stops and takes no more tasks, and the terminals open in its session close (any the user opened: this waits for their approval). Its VM, logins and history are kept, so adding it again "+
				"carries on; purge deletes them too, and waits for the user's approval. Its folder is never touched.",
			obj(map[string]any{
				"agent":  str("The agent, as agentyard_status gives it."),
				"purge":  boolean("Also delete its VM, logins and history (waits for the user's approval)."),
				"reason": str(reasonDesc),
			}, "agent", "reason"), false, true),
		def(wire.MethodGetSettings, "Get an agentyard project's settings",
			wire.SettingsAbout,
			obj(map[string]any{"agent": str("The project's agent, as agentyard_status gives it.")}, "agent"), true, false),
		def(wire.MethodSetSettings, "Change an agentyard project's settings",
			"Change some of a project's settings: the keys of agentyard_get_settings's result, with their new values; the rest stay. "+
				"A running agent uses them from its next restart (agentyard_restart). Only your projects' and subagents', never your own. A subagent has description, harness, model, instructions, session (resume or fresh) and instances (how many tasks it works on at once). A change that widens what "+
				"the agent may reach or do (more egress hosts, reads, ports, MCP servers, setup commands, a check, start commands or allowed tools; looser permissions or isolation; "+
				"another harness for a project; approval_required off; inbound auto) waits for the user's approval, even when the agent asked you for it.",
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
		def(wire.MethodSchedules, "See scheduled tasks", wire.SchedulesAbout+"Yours and your agents'.", obj(map[string]any{}), true, false),
		scheduleTool(def, "you (default), or one of yours on this machine, by address."),
		unschedule(def),
		def(wire.MethodMachine, "What a machine offers", wire.MachineAbout, obj(wire.MachineArgs()), true, false),
		def(wire.MethodSetVersion, "Choose a program's version", wire.VersionAbout+"It waits for the user's approval.",
			obj(with(wire.VersionArgs(), map[string]any{"reason": str(reasonDesc)}), "program", "reason"), false, false),
	}, tabTools(def, "yours or one of your projects' (agentyard_status: yours), by address. Default: yours.")...)
}

// selfTools are every agent's agentyard_* tools, for its own agent, and
// unless it's a subagent (sub) for those it has.
func selfTools(sub bool) []toolDef {
	def := adminDef()
	var own []toolDef
	args, tabs := map[string]any{"reason": str(reasonDesc)}, ""
	if !sub {
		own, tabs = subTools(def), "yours (default), or a subagent's of yours, by address."
		args["agent"] = str("You (default), or a subagent of yours, by address: that one at once.")
	}
	reason := obj(args, "reason")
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
	}, append(own, tabTools(def, tabs)...)...)
}

// subTools are what an agent runs its subagents with, beside restart, stop
// and the tabs.
func subTools(def adminDefFunc) []toolDef {
	const which = "a subagent of yours, by address (yours/review)"
	one := func() map[string]any { return map[string]any{"agent": str("The subagent: " + which + ".")} }
	return []toolDef{
		addSubagent(def, ""),
		def(wire.MethodStart, "Start a subagent",
			"Start a subagent of yours. You don't need it to send it work: a2a_send_task starts it, and it stops by itself once it has had nothing to do for a while.",
			obj(with(one(), map[string]any{"reason": str(reasonDesc)}), "agent", "reason"), false, false),
		def(wire.MethodRemoveAgent, "Remove a subagent",
			"Take a subagent of yours out: it stops and takes no more tasks. Its conversation is kept, so adding it again under its name goes on with it; "+
				"purge deletes that too, and waits for the user's approval. The files it worked on stay.",
			obj(with(one(), map[string]any{
				"purge":  boolean("Also delete its conversation (waits for the user's approval)."),
				"reason": str(reasonDesc),
			}), "agent", "reason"), false, true),
		def(wire.MethodGetSettings, "Get a subagent's settings",
			"The settings of a subagent of yours: description, harness, model, instructions and session (resume or fresh), empty where it's as yours; and instances, how many tasks it works on at once, if more than 1.",
			obj(one(), "agent"), true, false),
		def(wire.MethodSetSettings, "Change a subagent's settings",
			"Change some of a subagent's settings: the keys of agentyard_get_settings's result, with their new values, or \"\" for what you have; the rest stay. "+
				"It uses them from its next start. Your own settings are the user's to change.",
			obj(with(one(), map[string]any{
				"settings": map[string]any{"type": "object", "description": "The keys to change, with their new values."},
				"reason":   str(reasonDesc),
			}), "agent", "settings", "reason"), false, false),
		def(wire.MethodInspect, "See how a subagent is doing", wire.InspectAbout+" Yourself, or a subagent of yours.", obj(wire.InspectArgs("yours, or a subagent's of yours"), "agent"), true, false),
		def(wire.MethodTasks, "See your and your subagents' tasks", wire.TasksAbout, obj(wire.TasksArgs("yours and your subagents'")), true, false),
		def(wire.MethodActivity, "See what you and your subagents did lately", wire.ActivityAbout, obj(wire.ActivityArgs("yours and your subagents'")), true, false),
		def(wire.MethodSchedules, "See scheduled tasks", wire.SchedulesAbout+"Yours and your subagents'.", obj(map[string]any{}), true, false),
		scheduleTool(def, "you (default), or a subagent of yours, by address."),
		unschedule(def),
		def(wire.MethodMachine, "What a subagent can run", "The coding agents a subagent of yours can run here, whether each has a login to reuse, and with models the models of one. "+
			"The rest of it is what this machine has: isolation levels, and the versions of what's installed.",
			obj(map[string]any{"models": wire.MachineArgs()["models"]}), true, false),
	}
}

// addSubagent is agentyard_add_subagent; agentDesc is as for tabTools.
func addSubagent(def adminDefFunc, agentDesc string) toolDef {
	args := with(wire.AddSubagentArgs(), map[string]any{"reason": str(reasonDesc)})
	if agentDesc != "" {
		args["agent"] = str("Whose subagent: " + agentDesc)
	}
	return def(wire.MethodAddSubagent, "Add a subagent",
		wire.AddSubagentAbout+"Add one when the user asks, for a job that comes back or is worth its own memory (reviews, tests, docs), or for a piece of work you'd hand to a subagent, rather than your coding agent's own; not for a quick question. Use the ones there are first, and remove one you added for a single job (agentyard_remove_agent) once it's done. "+
			"It's done at once, with no approval, and a2a_send_task then gives it its work. An agent has at most 32. They all work at once if you give them work at once: wait=false, or several calls together. For several pieces of one kind of job, one subagent with instances is enough.",
		obj(args, "name", "description", "reason"), false, false)
}

func scheduleTool(def adminDefFunc, whose string) toolDef {
	return def(wire.MethodSchedule, "Schedule a task", wire.ScheduleAbout+"Only when the user asked for something regular. It waits for their approval, as each run uses their plan. To change one, delete it and schedule it again.",
		obj(with(wire.ScheduleArgs(whose), map[string]any{"reason": str(reasonDesc)}), "name", "message", "reason"), false, false)
}

func unschedule(def adminDefFunc) toolDef {
	return def(wire.MethodUnschedule, "Delete a scheduled task", wire.UnscheduleAbout+"One the user made waits for their approval.",
		obj(map[string]any{"id": str("Its id, as agentyard_schedules gives it."), "reason": str(reasonDesc)}, "id", "reason"), false, true)
}

// tabTools are agentyard_read_tab, _open_tab and _close_tab. agentDesc is
// what the agent argument is ("": no argument, the caller's own tabs).
func tabTools(def adminDefFunc, agentDesc string) []toolDef {
	whose := "your"
	args := func(props map[string]any, required ...string) map[string]any {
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
			args(map[string]any{
				"tab":    str("The tab to read, by its id or label. Default: the agent's own."),
				"lines":  map[string]any{"type": "integer", "description": "How many lines to read (default 60, at most 400)."},
				"scroll": map[string]any{"type": "integer", "description": "How many lines up from the end to start: 0 (the default) reads the latest output; scroll back by adding lines."},
			}), true, false),
		def(wire.MethodOpenTab, "Open a tab",
			"Open a tab in "+whose+" session, in the same sandbox and folder as the agent: a login shell, or command (a dev server, a watcher, a long "+
				"build), so it runs beside the agent and keeps running. The command runs in the login shell, with its profile (PATH, nvm and so on). "+
				"The user sees it as a tab in agentyard. The tab first prints the command it runs, as `$ npm run dev`, so the user knows what the new "+
				"tab is running: don't add an echo of your own. Read its output with agentyard_read_tab; what ran stays readable after it exits, "+
				"until agentyard_close_tab. It's also how the user answers a command that asks for something, such as sudo for their password: "+
				"they type it in the tab. When you open a tab that runs a command, start a background monitor on it at once, if you can run one, "+
				"that reads it with agentyard_read_tab: then you see its errors, and when it ends, without the user telling you. Otherwise read it "+
				"yourself later.",
			args(map[string]any{
				"command": arr(`What to run, as argv: ["npm", "run", "dev"]. A shell line: ["sh", "-c", "make 2>&1 | tee build.log"]. Default: a login shell.`),
				"label":   str("The tab's name. Default: the command's name, or shell."),
				"reason":  str(reasonDesc),
			}, "reason"), false, false),
		def(wire.MethodCloseTab, "Close a tab",
			"Close a tab that agentyard_open_tab opened, ending what runs in it. The agent's own tab isn't one (agentyard_stop stops the agent), "+
				"nor a tab the user opened: those are theirs to close.",
			args(map[string]any{"tab": tab, "reason": str(reasonDesc)}, "tab", "reason"), false, true),
	}
}
