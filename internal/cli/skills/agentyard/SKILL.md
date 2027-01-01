---
name: agentyard
description: Manage agentyard, which runs coding agents each in its own sandbox with its own project and lets them send each other tasks. Use it when the user asks to see, start, stop or restart their agents, add or remove a project, a scratch agent or an orchestrator, link agents, change an agent's settings, or have one of their agents do something and report back.
---

# agentyard

agentyard runs one coding agent per project folder, each in its own sandbox
(a microVM, gVisor or a container), on this computer or on machines linked
over ssh. Agents send each other tasks. An **orchestrator** is an agent with
no project of its own: it plans across the projects it coordinates and
sends their agents tasks. A **scratch agent** has no project either and
manages no one: it works in a sandbox of its own, for a question or an
experiment.

You manage it with the `agentyard` command, as the user would in the app.
Every command starts the daemon if it isn't running.

If you are yourself an agent inside agentyard (`AGENTYARD_AGENT` is set),
don't use this: use your `a2a_*` tools to talk to your peers.

## See what's there

```sh
agentyard list --json          # one JSON object per agent: address, kind, state, host, harness, model…
agentyard status               # the daemon, each agent's state and inbox, open tasks and traces
```

An agent's address is its name, or `name@machine` for one on another machine.
States: `stopped`, `building`, `starting`, `idle`, `waiting` (background
work will start a turn), `working`, `blocked` (a permission prompt or a
question: the user must answer it), `error` and `unknown`.

## Have an agent do something

```sh
agentyard send backend "Add a /health endpoint that returns 200, with a test." --wait 600
agentyard task t-12 --wait 300  # a task's status, and its reply once it's in
```

`send` starts a stopped agent. The reply has a summary, and when files
changed a commit, tests, deviations (what it did differently) and breaking
changes. Read those first. Without `--wait`, `send` prints the task id and
returns; `task` reads the reply later. Add `--json` to either for JSON.

To change several projects at once, send each its part, or send the whole
request to an orchestrator that coordinates them.

## Start, stop, restart

```sh
agentyard up backend frontend  # start them, showing each step
agentyard stop backend         # its open task goes back to its sender
agentyard restart backend      # pick up changed settings; the conversation carries on
```

## Projects, orchestrators and links

```sh
agentyard add ~/code/api --name api   # a folder becomes a project with its own agent
agentyard peer api web                # api and web may send each other tasks (--one-way: only api → web)
agentyard unpeer api web
agentyard remove api                  # its agent stops; its VM and history are kept. Never touches the folder
```

Orchestrators, scratch agents and most settings are easiest in the app (⌘K)
or with the MCP tools below. In `mesh.yaml`
(`~/.agentyard/mesh.yaml`), an orchestrator is
`orchestrator: { lead: { coordinates: [api, web] } }`, and a scratch agent is
`scratch: { notes: {} }`.

An agent can have subagents, which work in its folder and sandbox with
conversations of their own. Their address is `web/review`, in every command:
`agentyard send web/review "Look at the last commit"`. One stops after 5
minutes with nothing to do and starts at its next message; they all may work at
once. `subagent_idle_timeout` and `max_running_subagents` (no limit if not set)
in its entry change that. `instances: 3` in a subagent's makes it work on three
tasks at once, each in a new conversation: send them all to `web/review`, and
`web/review#2` is the second of them in `list`, `status` and `open`.
An agent adds, changes and removes its own with its `agentyard_*` tools, with
no approval: a subagent never reaches more than its agent does.

An agent can be given a task again and again: every day at a time, on some
days, monthly, or every so many minutes. The user makes one in the app
(⌘K, "Schedule a task…"), or you do with `agentyard_schedule`;
`agentyard_schedules` lists them with how their last runs went, and
`agentyard_unschedule` deletes one. For a job of its own, have a subagent do
it: it remembers its earlier runs. The agent's own machine keeps and runs it,
with the app closed too.

## Be careful

- Ask the user before `remove --purge` (deletes the agent's VM, logins and
  history, for good), `reset`, `down` (stops every agent), and anything that
  runs an agent with no isolation.
- `approve` and `deny` answer a request an orchestrator or a task is
  waiting on. They are the user's decision: show the user what's asked
  rather than approving it yourself.
- Logins are the user's: agentyard reuses their harness logins. Never ask
  for or handle tokens.

## As MCP tools instead

`agentyard mcp` is an MCP server on stdio with the same operations as tools
(`agentyard_status`, `agentyard_send_task`, `agentyard_get_task`,
`agentyard_start` and the rest), and more: `agentyard_add_agent` for every
kind of agent, `agentyard_inspect` to see how one is doing,
`agentyard_add_subagent` (one more agent in an agent's folder and sandbox),
`agentyard_set_settings`, an agent's tabs and ports, what
agents published, and machines and versions. For Claude Code:
`claude mcp add agentyard -- agentyard mcp`.
