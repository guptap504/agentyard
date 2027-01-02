# The client protocol

For writing an app that shows and drives agentyard's agents: a phone app, a web app, a script. The app connects to a computer that runs agentyard and gets what agentyard's own app shows there: the same agents, live, their terminals and their tasks. Any number of apps can be connected at once.

A sample that uses only what's written here is in [`examples/client`](../examples/client/main.go).

## Connecting

Run this on the computer, over ssh:

```
ssh me@server '~/.agentyard/bin/agentyard client --stdio'
```

What the command reads and writes is the protocol. The ssh key is the login: whoever may log in to the account may drive its agents, and nothing listens on the network. agentyard is started if it isn't running, unless the user stopped it. The connection ends when its input does; the agents go on.

`--home DIR` names another agentyard folder on that computer.

A login script that prints something puts it before the first message. Skip lines until one is a JSON object with `"jsonrpc"`.

## Messages

[JSON-RPC 2.0](https://www.jsonrpc.org/specification), one message a line, in UTF-8. The app sends requests; agentyard sends their answers, in any order, and notifications.

```
→ {"jsonrpc":"2.0","id":1,"method":"hello","params":{"min":1,"max":1,"name":"my app"}}
← {"jsonrpc":"2.0","id":1,"result":{"protocol":1,"agentyard":"0.9.2","computer":"devbox","platform":"linux/arm64","id":"…","methods":["agent.add",…]}}
→ {"jsonrpc":"2.0","id":2,"method":"state.watch"}
← {"jsonrpc":"2.0","id":2,"result":{"agents":[{"address":"api","state":"idle",…}],…}}
← {"jsonrpc":"2.0","method":"state","params":{"agents":[{"address":"api","state":"working",…}],…}}
```

A message from the app is at most 4 MB. A request sent without an `id` is done and not answered, which saves traffic for `terminal.input` and `terminal.ack`.

## Versions

`hello` comes first. The app gives the lowest and highest protocol version it speaks (`min`, `max`), and the answer's `protocol` is the one this connection uses. With none in common the error's kind is `version`.

Within a version, nothing an app relies on goes away: no method, field or notification is removed, renamed or given another type, and nothing optional becomes required. New ones may be added, so an app must:

- ignore fields and notifications it doesn't know;
- show a state, a status or an error kind it doesn't know as it is, rather than fail;
- look in `methods` before it offers something newer than version 1's first release.

## hello

| Param | |
|---|---|
| `min`, `max` | the versions the app speaks |
| `name`, `version` | the app's own, optional |

| Result | |
|---|---|
| `protocol` | the version in use |
| `agentyard` | agentyard's version |
| `computer`, `platform` | the computer's name, and its system, such as `linux/arm64` |
| `id` | this agentyard, the same whatever address it's reached by |
| `methods` | what it can be asked |

## The agents, live

`state.watch` answers with the state, and from then on a `state` notification brings it whole whenever it changes. `state.get` answers once.

| State | |
|---|---|
| `agents` | every agent, in the user's order |
| `tasks` | open and recent tasks; long messages are cut |
| `machines` | other computers linked to this one: `name`, `up`, `error` |
| `paused` | delivery of every task is held |
| `running` | agentyard runs. If not, it's starting or was stopped by the user; starting an agent starts it |
| `problem` | why some of this couldn't be read, in words, such as a mistake in `mesh.yaml`. The agents are then the last that were known; on a new connection there may be none |

| Agent | |
|---|---|
| `address` | names it in every call: `api`, or `api@devbox` for one on a linked machine. `api/review` is a subagent of `api` |
| `name`, `machine` | the address's two parts; no machine for this computer's |
| `parent` | a subagent's: the address of the agent it's one of. It works in that one's folder and sandbox, with a conversation, state, terminal and tasks of its own. After v0.12.3 |
| `instances`, `instances_working` | a subagent's that works on several tasks at once: how many it can, and how many it does. Each further one that runs is an agent too, `api/review#2`, whose `instance_of` is `api/review`: it has a state and a terminal of its own, and tasks are sent to `api/review`. After v0.12.5 |
| `awaits` | its turn is over, and it's waiting for this many of its subagents: `state` is `waiting`, `reason` is `subagents`. After v0.12.5; up to v0.12.9 it was how many tasks it gave them |
| `silent` | it's `working`, and has said nothing for 15 minutes, so it may be stuck: `since` when, and the `tool` it was in, if that's known. After v0.13.1 |
| `reserved` | the files it's changing, which the others in its folder leave alone: for each its `path` (in the folder, or a full one), `why` and `since` when. After v0.13.1 |
| `kind` | `project`, `scratch` (no folder, and it manages no others), `orchestrator` or `worker` |
| `path`, `description` | its folder, and what it's for |
| `harness`, `model` | the coding agent it runs |
| `state` | `stopped`, `building`, `starting`, `idle`, `waiting`, `working`, `blocked`, `error` or `unknown` |
| `reason`, `error` | why, as a word; what went wrong, in words |
| `running` | it has terminals |
| `needs_you` | it waits for a person, at a prompt or with a task to accept or approve |
| `changed`, `changes` | its settings changed since it started; a restart applies them |
| `task`, `queued` | the task it works on, and how many wait |
| `peers` | whom it may send tasks to |

`events.watch` adds an `event` notification for each step of what's under way, such as an agent's start: `time`, `agent`, `step`, `status` (`start`, `ok`, `fail`, `info`, `skip`), `message` for people and, for a download, `done` and `total` bytes.

## Starting, stopping, adding, removing

| Method | Params | |
|---|---|---|
| `agent.start` | `agent` | answered once it's under way; the state says how it goes |
| `agent.stop` | `agent` | |
| `agent.restart` | `agent` | it goes on with its conversation |
| `agent.add` | `path`, and optionally `machine`, `name`, `description`, `harness`, `model`, `isolation` | adds a folder as a project; the result's `agent` is its address. After v0.12.0 also `kind`: `scratch` (give a `name`) or `orchestrator` (and the agents it manages, as `coordinates`), without `path` and `machine` |
| `agent.remove` | `agent`, `purge` | off the list, stopped. `purge` also deletes its sandbox, logins and history, for good: ask first. The folder is never touched |
| `folders.list` | `path`, `machine` | a folder's subfolders, to pick one: `path`, `parent`, `git`, and `folders` with `name` and `git` |
| `agent.options` | `machine` | the choices for a new agent: `harnesses` and `isolations`, each with `id` (what `agent.add` takes), `label`, `detail`, `default`, `available` and `why` it isn't |

A subagent is started, stopped, restarted and removed as any agent.

An agent added or removed by one app is in the next `state` of every other, and on every computer that lists this one's agents.

## Tasks

| Method | Params | |
|---|---|---|
| `task.send` | `to`, `message` | a task from the user; the agent is started if it's stopped. Answers with the task |
| `task.get` | `task` | one task, whole |
| `task.approve`, `task.deny` | `task` | for one held for `approval` |
| `task.send_now` | `task` | types a `queued` message in now, whatever its agent is doing. Returns `note`: what it still waits for, if it does |
| `task.accept`, `task.defer` | `task` | for one held for `accept`: hand it over now, or once nobody is at the agent's terminal |

A task has `id`, `status`, `from`, `to`, `message`, `held` (why it isn't delivered: `approval`, `accept`, `deferred` or `paused`), `queued` (its `message` or its `reply` still waits to be typed in), `created` and `updated`; when it's done `reply`, `commit`, `branch`, `files`, `tests`, `deviations` and `breaking`; and `error` if it failed. `check` is how the checks agentyard ran of the finished work went (`running`, `passed`, `fixing`: failed and being fixed, `failed` or `not_run`), and `check_note` has a line for each project. With `show_first`, approving it approves a change of a project's settings that `message` describes: show all of it, from `task.get`, before asking.

## Terminals

| Method | Params | |
|---|---|---|
| `tab.list` | `agent` | `tabs`, each with `id`, `label` and `agent` (true: the agent's own). Its own is first. A subagent has only that; shells are its main agent's |
| `tab.open` | `agent`, `command`, `label` | a login shell, or a command given as an array, in the agent's sandbox and folder |
| `tab.close` | `agent`, `tab` | ends what runs in it. The agent's own can't be closed: stop the agent |
| `terminal.attach` | `agent`, `tab`, `cols`, `rows`, `read_only`, `history`, `window` | shows a tab (none: the agent's own). Answers with `terminal`, which names it from here on, and `tab` |
| `terminal.input` | `terminal`, `data` | what was typed, in base64: a key as an xterm sends it |
| `terminal.resize` | `terminal`, `cols`, `rows` | |
| `terminal.focus` | `terminal`, `focused` | whether the user looks at it |
| `terminal.ack` | `terminal`, `bytes` | see below |
| `terminal.detach` | `terminal` | what runs in it goes on |

After `terminal.attach` come:

- `terminal.output`: `data`, in base64, for a VT emulator such as xterm.js (`xterm-256color`). A character may be split between two. It starts with the screen as it is and `history` lines before it (0: agentyard's choice), in place of what the emulator held.
- `terminal.resized`: the output from here on is laid out for `cols` by `rows`.
- `terminal.ended`: the last one, with the `reason` in words. `closed` says that the tab is gone; otherwise attaching again may work.

**Size.** A terminal has one size, however many apps show it: the one that attached or took the focus last has its own. Send `terminal.focus` with false when the app goes to the background and with true when it's back. An app that only watches uses `read_only` and draws at the size of `terminal.resized`.

**Typing.** While a user is in focus on an agent's own terminal, a task isn't typed over what they're writing.

**Slow connections.** With a `window`, at most that many bytes of output are sent that weren't acknowledged; send `terminal.ack` with the number of bytes shown since the last. What the connection can't keep up with is then skipped and the screen sent anew, so Ctrl-C works at once in a flood. 256 KB is a good size. Without a `window` no acks are needed.

## Errors

An error has a `message` for people. Its `code` is JSON-RPC's own for a message that's wrong in itself (`-32601`: no such method; `-32602`: bad params), and otherwise `-32000` with `data.kind`:

| `kind` | |
|---|---|
| `failed` | it didn't work: the message says why |
| `not_running` | the agent isn't running |
| `no_terminal` | the terminal or tab ended, or was detached |
| `busy` | too much at once: over 64 requests unanswered, 32 terminals, or 1 MB typed and not taken |
| `hello_first` | `hello` has to come first |
| `version` | no version in common: `min` and `max` are agentyard's |

## After a dropped connection

Connect again, say `hello`, `state.watch`, and attach again. Nothing on the computer was lost; the terminal comes back with its history. A request that wasn't answered may have been done: look at the state before sending it again.
