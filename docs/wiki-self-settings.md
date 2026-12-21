# An agent can't change its own settings

What an agent may reach and do (the hosts it may reach, the folders it gets, its ports, MCP servers, setup commands, tool permissions, isolation, logins) is yours to set. No agent can widen its own: not with the agentyard tools, not by asking an orchestrator to do it, and not by editing the `.agentyard.yaml` in its own folder. Narrowing (taking a host, a port or a server away) never waits for anyone.

This page says how, and where the line is.

## The agentyard tools

Every agent may restart and stop itself and use its own tabs. None of those change a setting.

An orchestrator manages the projects it coordinates. It can never change its own settings. For its projects:

| Tool | What waits for your approval |
| --- | --- |
| `agentyard_set_settings` | Any change that widens what the agent may reach or do: more egress hosts, reads, ports, MCP servers, setup commands, allowed tools or toolchains; looser permissions or isolation; another harness (it gets that harness's login); `approval_required` off; `inbound: auto`. Other changes (model, description, instructions, CPUs, memory, lifecycle, idle timeout) apply at once, and so does taking things away. Only its own projects: another project's settings are not its to read or change. |
| `agentyard_add_project` | Always: a new folder for an agent, read-write in its sandbox, and one more project the orchestrator manages. The approval says what the folder's `.agentyard.yaml` asks for. |
| `agentyard_link` | Any link except one between two of its own projects. A link from the orchestrator to a project makes that project its own, so the approval says so. |
| `agentyard_restart` | A restart that replaces the agent's VM (as before). The approval also says what the agent's `.agentyard.yaml` would let in, and approving it approves that. |
| `agentyard_remove_project` with purge | As before. |

The approval is an ordinary approval task ("Approve: change backend's settings: egress +api.example.com (a host it may reach) …"), with the orchestrator's reason. It shows in the app, in `agentyard status` under "Waiting for your approval", and in Activity. Approve it with `agentyard approve t-N` or deny it with `agentyard deny t-N`; either way the orchestrator is told.

An agent asking its orchestrator to widen it ("add evil.example to my egress") gets the same approval: the orchestrator's call waits for you, whoever asked for it.

## The repo spec in the agent's own folder

A project's `.agentyard.yaml` is in its folder, which its agent can write (and so can any agent the folder is shared into writable, or an agent whose folder contains it). Most of what a repo spec may set stays inside the sandbox. These keys reach past it, or past your say, so agentyard holds them to what you last approved:

- `access.egress`: hosts it may reach
- `access.ports`: ports of this machine forwarded into it
- `agent.mcp`: its MCP servers (a new one, or a changed command or URL)
- `toolchain.init` and `toolchain.mcp_packages`: run while its template is built, with the network open
- `toolchain.image`
- `agent.harness`: another harness gets that harness's login
- `agent.permissions`: a looser mode, or more allowed tools

agentyard keeps, per project, the repo spec as you last approved it, in its own store (not in the agent's folder or its state folder, which the sandbox can reach).

**Your own start or restart applies the repo spec as it is**: `agentyard up`, `open`, `restart`, `shell`, and the app's Start, Restart and Open. It's approved from then on, and Activity says what that start applied ("you started it, so what its .agentyard.yaml asks for applies, and is approved from now on: egress +api.example.com …").

**Any other start keeps what you approved**: the agent restarting itself, an orchestrator starting or restarting it, a task starting it, a recovery after a crash, an ephemeral project's workers. What's new in those keys is left out, the start says so in Activity, and an approval task asks you ("Approve: what backend's .agentyard.yaml asks for: egress +evil.example (a host it may reach)"). Approve it and the agent's next restart has it; the agent is told. Deny it and it isn't asked about again until the file changes; your own start still applies it. Starting the agent yourself also settles the task.

Taking things away (fewer hosts, ports or servers, a stricter permission mode) applies on any start.

Editing the file changes nothing that runs. A running agent shows as stale, with the change (`agentyard status`: "stale (spec changed: egress +evil.example)"), until it restarts.

When agentyard first sees a project (a new install, a project you add), it takes the repo spec as it is then as approved. A project an orchestrator adds is approved as its approval showed it.

### Across machines

An orchestrator on one machine starting or restarting an agent on another says that an agent asked for it, and the other machine keeps the agent's repo spec as its user approved it, asking them there. A machine with an older agentyard treats the request as its user's, as before.

## Out of scope

- **Agents with no isolation** (`isolation: none`, or a machine with no sandbox) run as you, with your files. Such an agent can edit `~/.agentyard/mesh.yaml` or run `agentyard` commands itself, so nothing here holds it, and agentyard doesn't pretend to: their repo specs apply as they are. Every start of one says it runs as you, and every `mesh.yaml` change is in the audit log and Activity, whoever made it.
- **The harness's own settings inside the sandbox.** An agent can change its harness's config files inside its sandbox (`~/.claude/settings.json` there, a project's `.claude/settings.json`). agentyard writes its own keys back at every start (permissions, hooks), and nothing in those files runs outside the sandbox, but between starts they are the harness's to enforce.
- **A window with `host: true` never comes from a repo.** It would run on this machine as you, outside any sandbox, so only the project's entry in `mesh.yaml` may set one. One in `.agentyard.yaml` is left out, with a warning in `agentyard spec` and the app, and no approval brings it in.
- **What's inside the sandbox** (a window without `host: true`, a model, instructions, CPUs and memory) applies from the repo spec as before: it doesn't reach past the sandbox.
