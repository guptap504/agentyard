# agentyard — A Mesh of Project Agents on smolvm + Rex

## 1. Vision

Every project you work on has an **agent**: a coding harness (Claude Code, agy, Codex, opencode, GitHub Copilot CLI or pi) running in its own **smolvm** microVM, bound to that project's folder. It lives in that project's **Rex** session next to your editor and shells. agentyard links these agents into a **mesh**, so they can hand work to each other safely, on one machine or across machines over SSH.

Three ways it gets used:

1. **You drive one agent, and it reaches into another project.** You're in `frontend`, and Claude Code realises the API needs a change. It sends the request to the `backend` agent, which does the work in the backend repo and replies. Frontend picks up where it left off.
2. **Agents work while you're elsewhere.** A message arrives for a project you're not looking at. Its agent starts (or wakes), does the task and reports back. You see a badge in Rex.
3. **An orchestrator session coordinates projects.** You talk to one `lead` agent, which plans across projects and delegates to the project agents. Those agents may also be driven by you directly at the same time.

What agentyard is not: a terminal multiplexer (that's Rex) or a sandbox (that's smolvm). It is the **identity, delivery and policy layer** between project agents.

| Layer | Owner | Gives us |
|---|---|---|
| Workspace & terminals | **Rex** | A session per project, windows/panes, `rex send`/`capture`/`events`, agent status, persistence, remote hosts over `ssh://` |
| Isolation | **smolvm** | 1 microVM per agent, folder mounts, egress allowlist, credential substitution, host-socket bridging, checkpoints |
| Mesh | **agentyard** | Agent cards, peer ACLs, inboxes, delivery decisions, replies, loop/budget limits, approvals, audit, multi-host links |

---

## 2. Model

- **Project:** a folder on some host (`~/code/backend`), with an optional `.agentyard.yaml` checked into the repo.
- **Agent:** one per project, made of a harness, a smolvm machine (`<project>-agent`) with the folder mounted at `/workspace`, and a Rex window labelled `agent` in the project's Rex session.
- **Rex session per project:** e.g. `backend`, holding windows `agent`, `nvim` and `shell`. This is your existing tmux habit, moved to Rex.
- **Every tab in a project's session runs in that project's VM.** That includes tabs you open yourself with Rex's "new tab", not just the ones agentyard opens. A shell next to the agent must see what the agent sees: the same OS, tools, PATH and egress. Otherwise a command that works for the agent fails in your tab, or the reverse, with nothing on screen to say why. A Mac shell appears only if you ask for one (`agentyard shell --host`, or `host: true` on a `windows:` entry). See §5 for how, and open decision 7 for the build output both sides share.
- **Mesh:** the set of projects registered with your agentyard daemon(s), plus who may talk to whom. It is personal config, not checked into any repo.
- **Orchestrator:** an agent with no project of its own. It has read-only mounts of the projects it coordinates and may message all of them. It gets its own Rex session, `mesh`.
- **Scratch agent:** an agent with no project folder that manages no others, for a question or an experiment. It always runs in a sandbox, works in `/home/agent` there, and is any agent's peer as a project's is. It has a window in `mesh`, beside the orchestrators'.

### Agent lifecycle

| `lifecycle` | Behaviour |
|---|---|
| `resident` | Started by `agentyard up` (or when you open the project) and kept running. |
| `on-demand` (default) | Started when a message arrives or you open it, and then left running. Adding a project in the app starts it straight away (`agentyard add` doesn't). |
| `ephemeral` (later) | A fresh VM copy per task, discarded afterwards. For parallel throwaway workers. |

**agentyard never stops or restarts a running agent on its own.** Once an agent is up, whoever started it, it keeps running until you stop it (`agentyard stop <project>`, or by closing its window). One that a reboot ended is started again ("Stops and restarts" below):
- **Spec or template changes** never restart a live agent. `agentyard status` marks it `stale (spec changed)`, and the change applies on the next start or `agentyard restart <project>`. While it's stale, its status lists the changes (`changes`) and says whether applying them needs a new VM (`new_vm`, with the reason); the app shows both above its terminal.
- **A restart keeps the VM.** `restart` stops the harness and starts it again with `--continue` in the same VM, so its shells, servers and anything installed in it carry on. That covers model, permissions, instructions, MCP servers, session and auth. The VM is replaced only when the spec needs a different one:
  - **its template changed:** image, setup commands (`init`), `mcp_packages` or the harness version;
  - **its create args changed:** the folders it mounts (`reads`, tool layers), `egress`, `ports`, `cpus` or `memory`;
  - **`rex: vm` only:** the Rex server inside it died, and only a VM start brings it back.

  Then the VM is stopped and recreated from the template: its shells close, and anything installed outside `/workspace` and the agent's state is lost. The restart's first step says which case it is, and the app asks first. Apart from that, only `stop`, `down` and `idle_timeout` stop a VM (a stop keeps its disk), and stopping and starting is the way to reboot one on purpose.
- **Idle stop is opt-in.** `idle_timeout` is off by default. If you set it, it applies only to agents agentyard started for a message that you have never focused or typed into. An agent you've touched is never stopped automatically.
  - **What counts as a touch:** focusing its block, typing a prompt into it, or `agentyard open`. A touch lasts until the agent is stopped, and it survives daemon restarts.
  - **What blocks the stop:** any open task to or from the agent, or anything queued.
  - **Never stopped this way:** `resident` agents.
  - **The record:** the stop event reads "stopped after N min idle (idle_timeout)", with an `idle_stopped` audit entry.
- **Live sessions are left alone.** A message for a running agent always goes through delivery (§3), never through a spawn.

Starting an agent for a message stays **interactive**: `claude "<message>"` (or `claude --resume <id> "<message>"`) in a new Rex window, never `-p`. You can watch and take over any agent, and subscription logins work as usual (§6).

### 2.1 Agent spec → template → instance

Each project's agent is fully defined by its **spec**: harness, model, MCP servers, permissions, toolchain and access. Spawning a stopped agent always rebuilds it from the spec, so it comes up identical every time, on any host.

The spec splits into three tiers by how often each part changes, so a model change doesn't trigger an image rebuild and a rebuild doesn't wipe your logins:

| Tier | Contains | Lives in | Changes when |
|---|---|---|---|
| **Template** (slow, cached) | Base image, MCP server packages (the harness and language toolchains are tool layers, below) | A packed smolvm image, `~/.agentyard/templates/<hash>.smolmachine`, named by hash only so projects with the same toolchain share one. Built with Smolfile `init` then `pack create --from-vm` | `toolchain:` changes, except its layers and `harness_version` (keyed by hash) |
| **Rendered config** (fast, every start) | Model, MCP server list, permissions, hooks, extra instructions, mounts, egress, credentials, peers | Generated by the harness adapter into the agent's state dir, plus smolvm flags | Any spec edit. It applies on the next start, with no rebuild |
| **Agent state** (persistent) | Harness session history, `login`-mode credentials, harness memory, OAuth for remote MCP servers | Host dir `~/.agentyard/state/<project>/` (`0700`), mounted into the VM (e.g. `CLAUDE_CONFIG_DIR`) | Never reset by a rebuild. `agentyard reset <project>` wipes it |

Rules:
- **Templates never contain secrets or logins.** They hold toolchain only, so they're safe to cache, share and copy to other hosts.
- **`agentyard-guest` is mounted, not baked:** the host's own binary, mounted read-only at `/opt/agentyard`, as in the spikes. Guest and daemon then always speak the same wire version, and upgrading agentyard never rebuilds a template.
- **Tool layers are shared folders, not template content** (P13, P14). The harness, at the version in use (§2.2, "Always the newest version that works"), and the toolchains `detect` knows (Go, Node, pnpm, yarn, Rust, Python, uv) are layers: `toolchain.layers: [go@1.27.5, node@26.15.1, rust@1.100.1, python@3.13]`, plus the harness's own automatically. A running agent reaches its harness through `/state/bin`, so another version costs its download, not a template build or a new sandbox.
  - **Storage:** each layer is filled once into `~/.agentyard/layers/<name>-<version>-<arch>-<recipe hash>/` and mounted read-only at `/opt/layers` in every VM that uses it. The agent's `PATH` (and `AGENTYARD_PATH`, which the template's profile hook puts back for login shells) picks its own.
  - **Rust, Python and uv layers.** Rust: rustup's minimal profile with rustfmt and clippy, into a throwaway rustup home; the layer keeps the toolchain folder only, and agents run its `cargo` and `rustc` directly, with no rustup proxy that would write to the read-only folder. Crates go to the agent's own `~/.cargo`. Python: a standalone CPython installed by uv (a minor such as `3.13` caches its newest patch). It's marked `EXTERNALLY-MANAGED`, so `pip install` outside a venv says to make one instead of failing on the read-only folder. Its bundled terminfo is dropped, since it has both `x` and `X` and a case-insensitive host disk can't keep both; curses uses the system's. uv is its own layer, which also fixes detection's uv download, which was arm64-only. A Rust channel (`stable`, `nightly-…`) or a non-CPython `.python-version` still installs through `init`. Checked live on this Mac: Rust filled in 17 s (526 MB) and Python in 5 s (73 MB). A Rust and a Python project shared one template. `cargo run`, rustfmt and clippy worked, as did `venv`, ssl, sqlite3, curses and ctypes, and pip refused the layer with the externally-managed message.
  - **Python environments: uv, pyenv or conda**, each a layer. Detection picks conda for an `environment.yml`, else uv. The user can choose with `add --python`, `detect --python`, a Python choice in the add dialog, or one in the settings sheet's Advanced tab. Saving a different one there re-runs detection with it, which swaps the layers and hosts. `uv`: `python@` (standalone CPython) plus `uv@`. `pyenv@<3.x>`: pyenv v2.9.1 and CPython built by it (55 s, 349 MB), with pyenv's global version set. Its shims and the scripts' `#!` lines name its path, so it is a **fixed** layer: the fill installs straight into `/opt/layers/<key>` on the fill VM's disk (without the read-only `/opt/layers` mount) before the usual copy and compare. Its Python links readline, so `libreadline8t64` joined the base (format 8). Tk is left out, because agents have none. `conda@26.9.4-2`: Miniforge, also fixed, since conda writes its prefix into files (21 s, 437 MB). The base env is read-only; `CONDA_ENVS_PATH` and `CONDA_PKGS_DIRS` point at the agent's `~/.conda`, and `conda.anaconda.org` is added to its egress. Checked live: pyenv's stdlib all loads with no unlinked library, a venv's pip works, and pyenv follows `.python-version`. In a VM allowed only `conda.anaconda.org`, `conda create -n t python=3.12` made `~/.conda/envs/t` with 3.12.16.
  - **Base packages include `make`, `build-essential` and `vim`** (format 7). Seen live: tessera's template differed from a toolchain-less one only by `apt-get install make` (83 MB each), and every Rust project installed build-essential itself. Now detection doesn't ask for base packages, and an `init` step that only apt-installs them is left out of the template and its hash. The cost is 82 MB per template (165 MB instead of 83 MB); checked live, `cc` builds and runs a C program in it. Rust is now a layer too (below).
  - **Template:** only the image, base packages, your `init` and MCP packages. Agents with different toolchains share one template, and a new combination costs no build. Measured: template 79 MB instead of 228–303 MB, and 246 MB unpacked instead of 822 MB.
  - **Filling:** the recipe runs as root in a short-lived VM made from the template (`agentyard-layer-<key>`), with an egress allowlist of the recipe's hosts only. It installs onto the VM's own Linux disk first, then copies into the host folder. The copy must match file for file (type, mode, size, link target). A host whose folders can't keep what Linux wrote, such as one with names that differ only in case on a case-insensitive disk, fails the fill and says what differed. Measured: Claude 61 s (its installer's download), Go 18 s, each once.
  - **Kept in the template:** agy, Claude at `latest` or `stable`, and anything installed with `init`.
  - **`agentyard clean`** removes layers no agent lists, and a fill's leftovers. It keeps every layer while a running VM the mesh doesn't know might be using it.
- **`cpus` and `memory` are create-time settings** (`resources:`), not part of the template hash. Changing them recreates the instance (about 0.5 s) instead of rebuilding the template (about a minute).
- **The instance is disposable.** `<project>-agent` is created from the template plus runtime flags. It is started on demand and, if the template hash has changed, recreated at its next start, never while running. Nothing on its own disk matters except caches.
- **The repo's own harness config still applies.** `/workspace/.mcp.json`, `/workspace/.claude/settings.json` and `CLAUDE.md` are in the mounted folder, and the harness reads them as usual. The spec only adds agent-level settings on top. Don't duplicate them.
- **Harness adapters** install, configure, launch and read each harness: see §2.2.

#### Spawn sequence (message arrives for a stopped `backend`)

1. Resolve the spec: `backend/.agentyard.yaml`, then personal overrides in `mesh.yaml`, then defaults. Compute the template hash. The harness is a tool layer, keyed by its version, so it isn't part of the hash.
2. **Template missing or stale:** build it. This takes about a minute (P5), so the message waits in the queue and the sender sees `backend: building…`. Then fill any missing layer (seconds plus its download, once).
3. **Instance:** recreating costs about 0.5 s against 0.27 s for a warm start (P5). So `machine start` if the instance's `agentyard.template=<hash>` label matches. Otherwise delete it, `machine create --name backend-agent --from <template>`, then start. The runtime flags override what the pack carries, and these must always be passed:
   - `-u agent`, or exec defaults to root;
   - **an explicit egress allowlist**, since the pack carries network-on and there's no network-off instance;
   - `--label agentyard.template=<hash>`;
   - `-v` for the workspace, state and reads;
   - `--mount-socket`, which is create-only;
   - the credential flags from §6.
4. **Render the harness config into the state dir from the host, before the harness starts.** Host and guest don't share file locks (P5), so never render into a live session. For Claude:
   - `settings.json` with the agentyard hooks (§3) and an explicit permission mode, because Claude 2.1.351 defaults to auto mode. When permissions are skipped (`bypassPermissions`), also render `disableAutoMode: "disable"`, `skipDangerousModePermissionPrompt` and `bypassPermissionsModeAccepted`. Without the last two, Claude stops on a bypass warning whose default answer is "No, exit" (e2e). Otherwise a "Make auto mode your default?" dialog appears after SessionStart, and its default answer switches the agent to auto mode (skeleton). Seeding `.claude.json` doesn't prevent it;
   - a git identity per agent (e.g. `backend (agentyard) <…>`), since the template has none;
   - the MCP config;
   - `.claude.json` seeded with onboarding done and `/workspace` trusted. Otherwise there are three first-run screens, and no hook fires before trust. The trust dialog's default is "No, exit";
   - the credential placeholder (§6).

   The state dir is guest-writable, so **host writes into it never follow symlinks** (all writes go through `os.Root`). The spec owns `.claude.json`'s `mcpServers`: a server added inside the VM with `claude mcp add` is dropped at the next start, so put it in the spec or the repo's `.mcp.json`.
5. **Rex:** create the `backend` session if it doesn't exist. Then `rex window new agent -s backend -- smolvm machine exec -it -e COLORTERM=truecolor -e TZ=<host tz> --name backend-agent -- claude --model <m> --permission-mode <mode> [--continue | --resume <id>] "<envelope>"`.
   - `rex run --label` labels a block, not a window.
   - Track the block by ID, since labels aren't unique.
   - Never pass `--bare`: it skips all hooks.
6. The `SessionStart` hook reports to the broker, and the broker replies with the brief (§4.1). The agent is `starting` from spawn until SessionStart, `idle` from then, and `working` once UserPromptSubmit arrives. **No start check:** agentyard never reads the screen (§3), so a harness that says it's up and idle is idle, whatever its window shows.

**Recovery** (P1):
- **Rex restart:** this kills every exec client and the Claude inside it, though the VM keeps running. Rex restores the layout with plain shells, and agentyardd sees this from Rex events and relaunches `claude --continue`, which is back in about 0.3 s.
- **VM stops or the exec dies:** no hook fires; the broker sees the agent block's `child_exited`. `machine start` plus `--continue` restores everything except the in-flight turn, about 4 s in total. The broker re-delivers that turn's message.

**Session continuity** is set by `session:` in the spec. `resume` continues the agent's last conversation, keeping its context. `fresh` starts a new conversation per task, which keeps context small and is better for on-demand workers. Either way the conversation history stays in the agent's state dir.

**A conversation in Claude Code's background** (← in its window; checked with 2.1.358). There it's a session of its own, in a process that outlives the window, and `claude --continue` won't have it: it exits, and agentyard used to start an empty conversation then. After a `/clear` there it even opens an older one. So the broker keeps where the conversation is, as the hooks say (`harness.Conversation`: the window's session, and the background one it moved to), across daemon restarts, and the next start takes it from there (`Launch.Reopen`): `claude stop <job>` right before the harness, in its place and environment (`guest launch --first`), then `--resume <id>` with the agent's own settings and message.
- **Not `claude attach`:** it takes no flags, so a restart wouldn't apply the model or permissions, nor bring a message. `claude stop` keeps the conversation, cuts the turn it's in as a restart in the window does, and works with nothing left running, as after a reboot.
- **Only the agent's own is stopped.** Tasks handed off in the agent view, `/fork` copies and the user's own background sessions in the folder run on. If one of those is in `--continue`'s way, the agent's own is resumed by its id.
- **If it isn't known which is the agent's,** the agent shows an error with the session's id and what to do, and starts nothing in its place.
- **The ids come from hooks,** which an agent can make up: only a UUID that Claude keeps a transcript of goes on the command line.

**Later:** start the template machine `--branchable` and `machine branch` copy-on-write children from it, giving instant warm `ephemeral` workers for parallel tasks.

### 2.2 Harness adapters

Every harness (Claude Code, agy, Codex, opencode, GitHub Copilot CLI, pi) is an **adapter** behind one interface, `internal/harness`. Nothing outside an adapter names a harness: the broker, spec, credentials, state machine, screen reader, CLI and app ask the registry. A test fails the build if a harness's name, binary, env var or API host appears outside its plugin. **Each is a plugin in Lua (2027-01-01)**, made and tested in the repository agentyard-harnesses, so that a fix needs no new agentyard; `internal/harness/scripts` is a copy ([docs/harness-lua.md](docs/harness-lua.md)). Adding a harness is a folder there. **The user has a list of them (2027-01-01)**, in a page like the connectors': there may be hundreds, and nothing of the others is read. A harness has one version for all machines, and its program is downloaded when an agent first needs it; Machines has only what runs agents (smolvm, Rex, gVisor, the devcontainer CLI), and the browser's versions are in Settings. **A machine uses the newer of that copy and one it got from the repository**, checked against the list's hashes and tried there first as a newer program is; one that fails leaves the last that worked in use. Program and plugin are tried together when only both new ones work. Agents that run keep their plugin until their next start, and so do their hooks and MCP server. Still to do: try it in a VM, a container, on Linux and on Windows, and from GitHub.

**Shape.** `internal/harness` holds the interface, the registry and neutral types, and imports none of agentyard's packages that use it (so `spec` and `broker` can import it). `internal/harness/luaharness` makes an adapter of each script, and `internal/harness/all` registers them. An adapter gets a neutral `Input` (model, permission policy, MCP servers, instructions, workdir, isolation, state paths, the hook command, the OS) and returns plain data, so it never sees `spec.Spec`.

| Part | What the adapter says | Replaces |
|---|---|---|
| **Info** | name, label, built-in version and its checksums per OS/arch, how to ask its publisher for the newest one (`Newest`), what its check needs (`Check`), models and default, supported isolations and host OSes, minimum version | `config.Harnesses`, `HarnessVersions`, the `claude \|\| agy` gates, the GUI's harness list |
| **Install** | a template step, a tool layer, or a host install (setup); baked env that turns off self-update and telemetry; first-run warm-up; files a build must clean up | `InitScript`, `AgyLayerScript`, `ensureClaude`, `HostTool` |
| **Layout** | where its config home goes (an env var such as `CLAUDE_CONFIG_DIR` / `CODEX_HOME` / `COPILOT_HOME` / `PI_CODING_AGENT_DIR`, a flag such as agy's `--gemini_dir`, or a symlink) in a sandbox and on the host; how to tell there's a conversation to resume | `cfg := state/claude`, `HasConversation`, `hasClaudeConversation` |
| **Render** | the files to write before each start (settings, MCP config, hooks, plugin/extension, trust and onboarding seeds, instructions), each with a merge rule, since several harnesses write back into their own config | `claudeRender`, `claudeSeed`, agy's render, `RenderWith` |
| **Launch** | the argv for a start, a resume and a fresh start after a failed resume (model, permission mode, initial prompt), extra env, and the vars a login shell may not change | `claudeLaunch`, `permissionMode`, `--continue` in the broker, `PromptFlag`, `claudeAuthVars` |
| **Auth** | its modes and default; for each mode the credentials (env var or file, placeholder prefix, the hosts and paths it may reach); where the host keeps its **own** login (Keychain item, file, SQLite) and how it stays fresh; which egress hosts each mode needs | inline Claude credentials, `credName`, `SwapHosts`, `hostCredentials`, `Projector{Claude,Agy}`, `OwnClaudeLogin` |
| **Events** | which hooks or plugin events to register and how a raw event becomes a neutral one, and how its hook replies (plain stdout, JSON, `additionalContext`) | `claudeHooks`, `guest/agy.go`'s translation into Claude's names, `applyHook`'s Claude cases |
| **Status** | its terminal status source (OSC 7501 app name, a title pattern, or none), what marks it ready, and its first-run and sign-in messages. No screen reading: a harness's TUI changes with every release | `oscApp`, `Title`, `BlocksAlone`, "waiting for SessionStart", the badge's `pgrep claude` |
| **Context** | how the peer brief and instructions reach it (hook output, plugin, instructions file, flag), MCP tool names as the model sees them, a cap on `wait=true` if its MCP calls time out, and which keys never to send it (Ctrl+C quits an idle Codex) | `harnessBrief`, `AgyWaitCapSeconds`, the MCP `_meta` key, the tool description patches |

**Neutral events.** The state machine stops reading Claude's hook names. Adapters emit: `Ready`, `SessionStart`, `PromptSubmitted` (with the prompt text, for delivery confirmation), `ToolStart`, `ToolEnd`, `PermissionAsked`, `PermissionAnswered`, `Question` (a form or dialog), `TurnEnd` (with whether background work keeps it busy), `Compact`, `Interrupted`, `SessionEnd` (with a reason), `Error`. A harness without an event leaves it to the status signal and the screen, as agy does today for blocked.

**Credentials are per harness.** Each harness reuses only **its own** host login, never another harness's. A multi-provider harness (opencode, pi) reuses the providers the user signed into **that** harness with (opencode all of them at once, pi its model's one), and its adapter turns off routes that would borrow another harness's login (opencode's `claude-agent` provider, `OPENCODE_DISABLE_CLAUDE_CODE`).

**Facts from the spikes (December 2026; pin hard: most of these ship daily):**

| | Claude Code | agy 1.6.1 | Codex 0.179 | opencode 2.6.6 | Copilot CLI 1.0.129 | pi 1.10.0 |
|---|---|---|---|---|---|---|
| Binary | layer | Go binary, per-arch tarball, sha256 from the Homebrew cask; Windows .exe signed by Google | static musl, `SHA256SUMS` | Bun binary | 258 MB with Node inside; first run unpacks 381 MB (warm it in the build) | Bun binary, `SHA256SUMS` |
| Config home | `CLAUDE_CONFIG_DIR` | `--gemini_dir` (hidden flag; probe for it) or `~/.gemini` symlink in a sandbox; `--settings` for per-session settings | `CODEX_HOME`; Codex writes back into `config.toml`, so merge | `OPENCODE_CONFIG_DIR` + XDG data; must run `--standalone` or it joins the user's shared server | `COPILOT_HOME` | `PI_CODING_AGENT_DIR` |
| Launch | `--continue`, `--permission-mode` | `-i`, `--continue`, `--dangerously-skip-permissions` | `codex resume --last -m M --dangerously-bypass-approvals-and-sandbox "<prompt>"` (starts new if none); `daemon_auto_start = false` | `--standalone --auto --continue --prompt`; model only from config | `--yolo`, `--model`, `--continue`, seed `trustedFolders` | `--session-id <agent>`; `PI_OFFLINE=1` |
| Events | 21 hooks | 6 hooks; SessionStart only at the first prompt | full hooks incl. PermissionRequest and Interrupt; SessionStart at the first prompt; hooks must be pre-trusted by hash in `config.toml` | plugin file: full event stream incl. `permission.asked`; `instructions.entry` for the brief | `hooks/*.json`; `notification` `permission_prompt` is the real blocked signal; SessionStart at the first prompt | TypeScript extension: every event incl. `agent_settled`; can inject context |
| Status | OSC 7501 | OSC 7501 (`antigravity`); 1.6 shows `blocked/auth` for 7 ms at start: debounce | title: spinner while working, `[ ! ] Action Required` when blocked | none: screen only (`esc interrupt`, `△ Permission required`) | OSC 7501 | OSC 7501 and 7577 |
| MCP | | `background: "always"` + `timeoutSeconds: -1` makes long calls asynchronous (drops the 120 s cap) | 300 s default, configurable, progress doesn't extend it; `default_tools_approval_mode = "approve"` | 12 h; `codemode: false` | per-server `timeout`, progress resets it (up to 10×); sends `server/discover` first | progress resets the 60 s timer; `"exposure": "direct"` |
| Own login on the host | Keychain / file | OS keyring, file fallback; token file needs `"auth_method":"consumer"`; reuse needs `www.googleapis.com` | `~/.codex/auth.json` (plaintext); a placeholder access token with an empty refresh token works; refresh only on 401 | 2.x: `opencode.db` (SQLite, `credential` table) per provider, a key or a sign-in; 1.x: `auth.json`; under `$XDG_DATA_HOME/opencode` (default `~/.local/share/opencode`, Windows too) | Keychain service `copilot-cli`, `config.json` `authTokens`, or `gh auth token`; `gho_` token, no refresh | `auth.json` per provider, re-read on every request |
| Swap needs | header token | header token | **WebSocket** upgrade to `chatgpt.com` / `api.openai.com` (falls back to HTTPS after 5 failures) | per provider | prefix-shaped placeholder (`gho_…`); the token is a full GitHub token, so the daemon answers `copilot_internal` itself and swaps only on the Copilot API host | per provider; prefix-shaped placeholders |

**Permission modes.** `permissions: default` means what it means for Claude Code wherever the harness can express it: it asks before a shell command or a file edit, and reads without asking. Each adapter says what each mode makes its harness do (`Info.Permissions`, shown by `agentyard spec`). Unset is `skip` in a sandbox and `auto` with none: the harness's own mode that asks least without being skip, a second model judging what's risky where it has one (the user's choice, 2027-01-01; it was `default`):

| | default | allow (default plus the list) | auto | skip |
|---|---|---|---|---|
| Claude Code | its default mode: asks before shell commands and edits; of agentyard's tools, messages, results, connectors, testing plugins and the canvas don't ask | the list as `permissions.allow` | its auto mode: works without asking, and a second model stops what looks risky; where auto mode isn't available it asks as by default | `bypassPermissions` |
| agy | Request Review: commands run in agy's own terminal sandbox (workspace, no network) without asking, ask to leave it (every command asks with no sandbox); web and MCP ask, agentyard's excepted | the list as `permissions.allow` (agy's ask and deny rules still come first) | its Auto mode: edits and commands in its own terminal sandbox don't ask, a second model looks at a command that would leave it, and it asks before what can't be undone | `--dangerously-skip-permissions` |
| Codex | `on-request` in its own `workspace-write` sandbox: commands and edits inside the workspace run, it asks to go outside (another folder, the network) | as default: no allow list agentyard can render, so the plan warns and the list isn't applied | the same sandbox, and Codex's automatic review (`approvals_reviewer = "auto_review"`) answers instead of you when it wants to go outside | `--dangerously-bypass-approvals-and-sandbox` |
| opencode | rules in `opencode.json` (its build agent allows everything): ask for `shell`, `edit`, `write`, `execute`, `webfetch`; reads, searches and MCP tools don't ask. Never a rule for `*`: that would ask for `provider.use` too | then the list as allow rules (`action` or `action(resource)`), which win | OpenCode's own rules: all in the project's folder without asking; it asks before it goes to another folder | `--auto` |
| Copilot CLI | its own: asks before shell commands and writes; `--allow-tool agentyard` | each entry as `--allow-tool` | assisted permissions: a second model approves what it judges safe, and it asks about the rest. A conversation that began in another mode keeps it: `/permissions` in its window changes it | `--yolo` |
| pi | no prompts of its own, so agentyard's extension asks before each tool that writes or runs | the listed tools run without asking | works without asking; the extension asks before an edit of a file outside the project (commands don't ask) | no questions |

Codex can't ask before every command the way Claude does: its `untrusted` policy is internal in 0.179 (config rejects it), so its default stays its own sandbox.

**Small plugins.** opencode and pi report events only from code running inside them, so their adapters render a short plugin (opencode) or extension (pi) that runs `agentyard guest hook --harness <name> <event>`, the same command the other harnesses' hooks run. It is embedded in agentyard, written by the adapter, and does nothing else.

**Always the newest version that works** (`internal/versions`, `internal/selfcheck`; the user, 2026-12-27: "can't we always do latest - and if things fail, fallback to working version?"). Each machine does this for itself, with nothing published by agentyard:

- **Look:** once a day, and when an agent of a harness with no recent look is added, one small request to its publisher (GitHub's latest release for codex, copilot, opencode and pi; Anthropic's and Google's own update manifests for claude and agy) gives the version and the checksums. Offline or rate-limited: agents keep what they have, and it asks again in an hour. Only harnesses that agents here use are looked after.
- **Get:** the new version is installed beside the one in use, under `<home>/tools/<harness>-<version>`, only if the publisher's checksum matches. Never into the user's own install.
- **Try:** the new program runs natively in a throwaway home, with a made-up key, through the real broker, host driver and a Rex server of its own, against `mockmodel` (every provider's host is dialled to it, so there's no login and no cost). Five checks: it starts, with no question on its screen; a message reaches it (with the placeholder as its key) and the answer is shown; its hooks say when it works and when it's done; it can use agentyard's tools; it goes on with its conversation after a restart. The adapters' own live tests stay for what goes deeper (long waits, refused turns, reused logins). It takes 3 to 16 seconds. A failure is tried once more, and then the version in use is tried too: if that fails as well, it's this machine, not the version. One harness at a time, not on a low battery nor with less than 2 GB free.
- **Use:** what passes is what agents get at their next start or restart, on every isolation. Running agents aren't touched: they say "Restart for <version>". What fails is left alone until its publisher has a newer one, and agents stay where they were. The version built into agentyard is only the first fallback, and an agentyard update never brings back one that failed here. A new agent's first start waits up to 2 minutes for this.
- **A version that passed and doesn't start for real** (not for a login, the network, a question to the user or a signal) goes back to the last one that worked, once, and says so. Once an agent has started with a version here, later failures aren't blamed on it.
- **What still wins:** `toolchain.harness_version`, and for agents without isolation the user's own install when it's the same line and not older.
- **The record** is `<home>/harnesses.json`: in use, before, newest, failed (check and reason). Only the daemon writes it, and no agent reaches it. Old versions that no agent runs are deleted.
- **Shown** in Machines ("Coding agents", with **Check now**), for far machines too, and in `agentyard status` (`--json`: `versions`).

**Testing without accounts.** Every harness can point at another model endpoint (`ANTHROPIC_BASE_URL`, a Codex `model_providers` entry, opencode/pi providers, `COPILOT_PROVIDER_BASE_URL`, `GOOGLE_GEMINI_BASE_URL`). `internal/harness/mockmodel` answers each API with scripted replies and tool calls, so each adapter's integration test runs the real binary in each isolation, with no login, and checks events, states, delivery and MCP.

**Order.**
1. The interface and registry, with Claude and agy moved behind it and the neutral events. No behaviour changes: Claude's and agy's tests and golden files pass unchanged, and the no-names test passes.
2. agy first class: amd64 and Windows pins, every isolation and unisolated hosts, the token and debounce fixes, background MCP calls, 1.6.
3. Codex, Copilot, opencode and pi, one adapter each, in parallel. Shared pieces first: the mock model server, WebSocket and prefixed placeholders in the swap proxy, the Copilot API answers, a SQLite reader.
4. The app and CLI from the registry (harness picker, models, per-harness login status and auth), docs, and a live matrix: each harness × each isolation on Linux amd64, macOS arm64 and Windows.

---

## 3. Delivery: getting a message into an agent

The broker owns every message. There are two ways to get one into an agent:
- **As a tool result (no typing):** the reply to `a2a_send_task(wait=true)` returns in the call. If the call moved to the background (§4.2), the reply arrives as a Claude task notification that starts a new turn by itself (P4).
- **Typed into the prompt:** everything else (new inbound tasks, and replies whose waiter has gone) is typed in, guarded by the rules below.

| Target state | Human active in that pane? | Action |
|---|---|---|
| not running | n/a | Start it (§2.1) with the envelope as its first prompt |
| `idle`, or `waiting` (at the prompt with background tasks still running) | no | Send, after the guards below |
| `idle` or `waiting` | yes, or the pane is just focused | Follow the agent's `inbound` policy (below) |
| `working` | either | Queue it, and deliver once it's at its prompt |
| `blocked` (a permission prompt, a question, or a dialog, as its hooks or status say) | either | Queue it. **Never type into a dialog.** |
| `error` | either | Queue it, and raise a badge. A turn that failed is over a minute later (`idle`): the next task may work, or fails with its own reason |
| `unknown` (the broker just restarted, or the signals disagree) | either | Queue until the next hook settles it |

**Waiting agents take messages** (since 0.9.5). They used to be held until the background tasks ended, which may be hours, or never: an agent waiting on a peer that had a question for it. A real Claude Code and agy take a prompt then like at any other time, and go back to waiting.

**Send now** (Messages, on every queued message or reply; `Broker.SendNow`, `task.send_now` for client apps) types it in at once: past a pause, the `inbound` policy, the queue's order, unsent text and a turn that's under way. It's the user's alone, never an agent's. Only what can't take it holds it: a dialog (its Enter would answer it), an agent that isn't up yet, and one that needs your approval. A stopped agent is started with it. For an agent on another machine, that machine sends it. Every harness queues what's typed during a turn, but Codex, Copilot and agy say they took it only once the turn is over, so guard 6 waits for that instead of typing it again. The check of a new harness version tries it on each. The agent's menu in the sidebar has it too, at the top while something waits (`desktop/ui/messages/menu.go`): one, all, or one of several, for what the row's count counts (a folded agent's subagents too). What needs the user's word is only linked to there, as it's to be read first.

`inbound` policies. "Human active" is defined below. An `ask` shows a Rex badge, and you accept with `agentyard accept` or a key binding.

| Policy | You're human-active in the pane | Pane focused, but you haven't typed for 5 s | Pane not focused |
|---|---|---|---|
| **`auto`** (default) | Ask | Send | Send |
| `ask` | Ask | Ask | Send |
| `queue` | Hold until you hand over | Hold | Send |

Guards on every send (P2: 100 scripted sends gave 0 corrupted prompts, 0 duplicates and 0 inputs into a dialog):
1. **Alive:** the agent block hasn't exited. `rex send` to a dead pane still returns 0.
2. **Stable idle:** for at least 2 s, the hook state is `idle` or `waiting`, and Claude's own status agrees. Re-checked right before sending. This guard is required, not optional: the skeleton saw Claude start its own turn 26 ms after a `Stop` that listed no background tasks.
3. **Nothing unsent:** keys you typed in the agent's window with no Enter or Ctrl-C after them are text left in its box, and hold the send (for up to 5 minutes after your last key). Keys typed while it's blocked answer its dialog, so they leave nothing. This replaced reading the input box from `rex capture` (December 2026): every harness draws its box its own way and redraws it between releases (Codex's is a shaded block with no rules), so a box parser misread an idle agent as blocked. The screen is never read now.
4. **Envelope:** every message starts with a fixed header, `[a2a · from frontend · task t-81] …`, so it can never begin with `/`, `!` or `#`. Control characters are stripped.
5. **One step:** a single write of `ESC[200~ … ESC[201~` followed by `\r` (bracketed paste plus Enter). Claude submits it as exactly one message at every size tested, up to 100 KB. Use `rex send --submit` once Rex ships it; Rex 1.0.1 doesn't have it. About 30–50 ms between the last check and the write stays unavoidable.
6. **Confirm via the `UserPromptSubmit` hook carrying the task header, never the screen.** Pastes of more than 3 lines (or about 1000 characters) collapse into a `[Pasted text #N]` chip, which hides the header. Retry once only if no such hook arrives.
7. **No hazardous keys:** never send Ctrl-C (a second one exits Claude; the first quits an idle Codex or opencode) or Esc (Esc-Esc opens Rewind). Each adapter declares the keys never to send its harness (`Context.NeverKeys`) and its real interrupt (`Context.Interrupt`: Esc, or Esc twice for opencode and Copilot). Every write into an agent's tab goes through one function that refuses a never-key, and a test fails if anything in the broker writes around it. A cancelled task is typed in once the agent is idle; while it's working, the cancel's progress line tells the person which key stops the turn now. The one exception: the user's own `/interrupt` in a chat sends the harness's interrupt key, once, while it's working.
8. **Seen replies aren't typed:** a reply the sender already read through `a2a_get_task` or `a2a_check_inbox` is marked seen, and its queued typed delivery is dropped. In the skeleton, a duplicate cost a wasted turn.
9. **Badge:** every typed task also gets an agentyard badge on the target with a one-line summary. Typed tasks always collapse into a `[Pasted text]` chip, so the pane alone doesn't say what arrived.
10. **Size:** large bodies submit intact. Past a configurable size, paste a notice ("…run `a2a_check_inbox` for the full task") and serve the body over MCP.

**Where state comes from** (P3; the full map is in `spikes/03-hooks-over-socket`). Four signals are combined, all from the harness or from you, never from its screen:

1. **agentyard's hooks in the VM.** They are acked requests, spooled in the guest while the broker is down and replayed in order. The host timestamps them on receipt.

   | Hook | State |
   |---|---|
   | `SessionStart` | idle |
   | `UserPromptSubmit`, `PreToolUse`, `PostToolUse` | working |
   | `PermissionRequest` | blocked, in the same frame as the dialog (it also covers AskUserQuestion). `Notification permission_prompt` is 6 s late, so it's a backup only |
   | `Stop` | idle (check `background_tasks`) |
   | `Interrupt` | idle. Esc, Ctrl-C and deny fire this, never `Stop` |
   | `StopFailure` | error |
   | `SessionEnd` | stopped |

   Hooks that carry `agent_id` come from subagents and don't change the main state.
   Nor do those of a conversation Claude Code moved to its background (`CLAUDE_JOB_DIR` is in their environment): the window's own status is the agent's state. Until the window's next hook, only that status speaks.
2. **Claude's own status sequence (OSC 7501).** Rex records it as the block's program status. It is right in cases the hooks miss, such as Esc on a dialog, and it makes Rex badges work for VM agents with no mirroring.
3. **Rex events:** the agent block's `child_exited` means stopped (VM, exec or Rex died; no hook fires).
4. **Your keys in the agent's window,** as the app and `agentyard attach` report them (`control.MethodKeys`): keys while the hooks say a prompt is up that Claude's status doesn't show yet mean you answered it (Claude fires no hook on an approval, only when the tool ends; if the keys didn't answer it, Claude's own blocked follows within seconds). What neither shows (the Rewind dialog, the `/` menu, first-run screens) isn't seen: an agent there reads as its signals say.

Rules for combining them:
- Hooks and Claude's status disagree for 5–20 ms at every turn boundary, so wait out a settle window of about 250 ms before comparing.
- If they agree, use that state.
- If the hook says working or blocked but Claude reports idle after the hook's time, the agent is idle.
- If the hook says blocked and Claude's status still says working from before it (the 6 s lag), the agent is blocked.
- Its status says working with no hook to tell of it (a shell command typed with `!`, a compaction): it's working, until its status says otherwise. Nothing is typed then either.
- Its status says blocked with no hook to tell of it (a question it asks of its own accord, such as Claude's "Make auto mode your default permission mode?" at its first start): it's blocked, and needs you. agentyard never answers it.
- The same, but it was idle and you had just typed in its window: it's a menu you opened yourself (`/model`), so it stays idle: no mark, no notice. Nothing is typed into it, and once a task waits for the menu to close it's blocked. A harness whose status says idle with a menu open isn't seen: the task is typed in, and either closes the menu and runs or fails after two tries.
- On any other disagreement, hold.
- `starting` is set by the broker between spawn and SessionStart.
- `waiting` is idle at the prompt with background tasks running (a `Stop` with non-empty `background_tasks`). It's shown separately because the agent will start a turn by itself.
- After a broker restart, an adopted agent takes its state from the harness's own status (Rex `program_status`, the root OSC 7501 record) until its next hook: idle, working or blocked as Claude last reported it. With no such record it's `unknown` until the next hook.

**Human active:** a person is at the agent's pane, and typed in it within the last 5 s, or left text in it unsent. Rex has no keystroke events, but the app and `agentyard attach` carry your keys, so they report them to the daemon (`control.MethodKeys`, over the link for an agent on another machine): at most a few reports a second, each saying whether the last key was Enter or Ctrl-C. Only the agent's own window counts, and focus, mouse and the terminal's answers to queries aren't keys (`rexattach.Classify`). Unsent text with nobody at the pane still holds.

A person is **at the pane** when either:
- a Rex app client is attached to the session, and the agent's window and block are focused; or
- a terminal attached with `agentyard attach` owns the agent's block (P12). The block's `owner` in `session.view` is a connected client named `agentyard attach`, whatever Rex.app shows. A `--read-only` attach takes no ownership, so it doesn't count.

**Background-task replies ignore the `inbound` policy.** They are Claude's own turns, not typed input. The skeleton confirmed they never submit, merge with or clear half-typed text in the box. If that ever needs control, the broker holds the call's answer.

**Badges:** agentyard's own badges (e.g. "2 queued") are a child status record (`id=agentyard`), written to the guest pty by a separate `machine exec`. They never overwrite Claude's own record.

---

## 4. Discovery & delegation

### 4.1 How agents discover each other

**There's no central MCP server. The broker is central, and every agent has its own thin MCP endpoint.**

```text
claude (backend VM) ──stdio──▶ agentyard guest mcp ──/run/agentyard.sock──▶ agentyardd broker ◀── same, from every other VM
                               (per-agent shim,      (bridged host socket:
                                no state)             the path *is* the identity)
```

- **Registry = config, not liveness.** The broker builds the registry from `mesh.yaml` (which projects exist, plus peers) and each project's spec (description, harness, host). It then adds live state from hooks and Rex (`stopped` / `starting` / `idle` / `working` / `blocked`). Stopped agents are still discoverable, because sending them a message spawns them (§2.1). Agents don't announce themselves; the broker already knows the mesh.
- **Agent cards:** `{name, address (backend or trainer@devbox), description, harness, state, accepts (inbound policy), approval_required}`, shaped like A2A Agent Cards so they can be served over HTTP later.
- **Filtered per caller:** `a2a_list_peers()` returns only the cards the caller's `peers` ACL allows. An agent can't discover agents it isn't allowed to message.
- **Told at startup:** the `SessionStart` hook (whose output Claude Code adds to context) injects a short brief: *"You are `frontend` in an agentyard mesh. Peers: `backend`, the Go/Postgres API that owns the OpenAPI schema (idle). Use `a2a_send_task` to ask a peer for changes in its project; don't edit other projects yourself."* The agent knows its peers before calling any tool (P3 confirmed the brief reaches context). It is re-sent on resume, compact and `/clear`, and earlier copies stay in context, so the brief says it replaces any earlier brief and carries no volatile state such as peer status. It names the `a2a_*` tools exactly: Claude defers MCP tools, so each session spends a ToolSearch call before first use. `a2a_list_peers` is for fresh state. **When the peers change under a running session** (a link made in the app, a peer's description), the next prompt's `UserPromptSubmit` hook returns the new brief, which Claude adds to context with that prompt; nothing is typed into the pane. agy gets it as `injectSteps` on `PreInvocation` 0. The same happens on the first prompt after a daemon restart, since what the session got isn't known then. Seen live: an agent linked two minutes after it started had been told it had no peers, and needed telling to use `a2a_send_task`.
- **Across hosts:** when two daemons link (§7), they exchange the cards each side is allowed to see, and updates flow both ways. Remote cards carry `@host`.

**Why not one central MCP server on the host** (e.g. HTTP MCP that every VM connects to)?
- **Identity:** a shared endpoint would need a token per agent, and VMs would need network access to the host (`--allow-host-loopback`, which exposes everything on the host's localhost). A per-agent socket gives identity for free and opens no network path. P3 confirmed this: 5,071 messages from two VMs were all attributed correctly, and no VM could reach another's socket. The socket is fixed at `machine create`. Guest root can still reach smolvm's own vsock ports: its socket bridge, and a per-VM log sink on port 5001. Neither leads to another agent, but a guest can forge its own `machine logs`, so agentyard never trusts or prints them raw.
- **One less shared failure:** if the shim for one agent breaks, only that agent is affected. The shim holds no state, so restarting it loses nothing.
- **Same logic anyway:** the shim only forwards calls, and all routing and policy runs in the broker. In that sense the broker is the central MCP server, reached over one private pipe per agent.
- **Host-side callers:** agents not in a VM, such as an orchestrator on the host or a Claude you opened yourself, can use the same shim pointed at a host socket. That's also how an agent agentyard didn't start could later **join** the mesh (`agentyard adopt`, Phase 3+).

### 4.2 The agent-facing tools

Each VM runs `agentyard guest mcp` as an MCP server (stdio). It talks to the host broker over the bridged agent socket.

| Tool | Purpose |
|---|---|
| `a2a_list_peers()` | Agent cards for allowed peers: name, project, description, state (idle/working/stopped), host |
| `a2a_send_task(peer, message, wait?, timeout?)` | Delegate. `wait=true` (the default) waits in the call for the reply (see below). `wait=false` returns `task_id` at once. |
| `a2a_get_task(task_id?)` | Status and result. With no id it lists your open tasks, and an unknown id gets that list back. After a background hand-off the model tends to pass Claude's own task id, because it never sees MCP progress |
| `a2a_check_inbox()` | Full bodies of delivered or pending messages |
| `a2a_reply(task_id, summary, artifacts?)` | Finish a task. `artifacts` covers changed files, a commit SHA or branch, the test result, plus `deviations` (what was done differently from what was asked) and `breaking` (contract changes). In the skeleton, backend changed `GET /users` to an envelope without being asked |
| `a2a_cancel_task(task_id)` | Cancel a delegated task. This is the only way to stop the peer's work: cancelling a *wait* never does. |

**Synchronous** (`wait=true`, the default; P4): the call waits for the reply, and the broker sends progress every 30 s with the peer's live state as the message. The first progress update carries the `task_id`.
- **Short delegations (under 2 min)** return inside the turn, like a subagent call.
- **`wait=false` is a main path, not an edge case.** Haiku chose it whenever it had parallel work, and the reply was then typed in by §3.
- **Longer ones:** Claude Code moves any MCP call running past 2 min to a background task. Frontend keeps working, and when the reply arrives Claude starts a new turn with it by itself, with no typing into the pane. A 10-minute wait came back this way with all progress updates.
- **Settings:**
  - leave `CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS` at its default (`0` would lock the pane for the whole wait);
  - leave the stdio idle timeout at 30 min (progress resets it);
  - set no per-server `timeout`, since it caps the call even while progress arrives.
- **Cap:** the wait is capped at `timeout` (default 30 min, at most 60). At the cap the call returns `{status: "working", task_id}` as a normal result, and the reply then goes by §3.
- **The broker owns the task, not the call.** If the waiter goes (Esc, Ctrl-C, TaskStop, `/exit`, a broker restart, or Claude's idle abort, which is silent), the reply goes by §3. It is also kept for `a2a_check_inbox`, since a written result isn't proof it was read.
- **Protocol:** the guest MCP server must speak MCP protocol 2026-07-28 (`server/discover`); Go SDK v1.9.1 does. Log `claudecode/toolUseId` in the audit trail. Revisit the MCP tasks extension once the Go SDK implements it.

**Asynchronous:** the reply is delivered to the sender exactly like any inbound message (§3): `[a2a reply · from backend · task t-81] Added cursor pagination to /users; commit 3f2a9c1 on agentyard/t-81.` If you're active in the sender's pane, the `inbound` policy applies, so replies never type over you.

**Read-only peeks:** often an agent only needs to *read* another project (an API schema, types). `reads: [backend]` mounts that folder read-only at `/peers/backend`, with no messaging needed. In the skeleton, frontend also built and ran the real backend from there to check its own work, so give `reads:` to every peer you delegate to.

### 4.3 A2A HTTP endpoint (Phase 5, built)

Outside A2A clients, such as another A2A agent or a web tool, can reach mesh agents over HTTP.
- **Protocol:** A2A 1.0 JSON-RPC (`SendMessage`, `SendStreamingMessage`, `GetTask`, `ListTasks`, `CancelTask`, `GetExtendedAgentCard`), served through the transport of the official `a2aproject/a2a-go/v2` SDK. The broker stays the only owner of tasks.
- **Discovery:** each agent has its own card at `/agents/<name>/.well-known/agent-card.json`, with its endpoint at `POST /agents/<name>`. A2A 1.0 has no list-of-agents document, so the mesh card at `/.well-known/agent-card.json` is a router agent: one skill per agent, routed by `metadata.agent`.
- **Who may send what:** the caller is the principal `http:<client>`, and `a2a.clients.<c>.peers` is its ACL, enforced by the broker. Cards are filtered per client. Inbound policy, approvals, pause/kill, checkpoints and guardrails all apply.
- **Mapping:**
  - **Ids:** the task id is the agentyard task, and `contextId` is the trace; reusing one joins that trace.
  - **States:** submitted (also while held), working, completed, canceled, failed, and rejected for a deny.
  - **The reply:** the final status message, plus an artifact `reply` holding the summary and data.
  - **Blocking `SendMessage`** waits for the reply, capped at 30 min.
- **Not served:** 0.3 method names (refused, naming the 1.0 method), push notifications, follow-up messages to an existing task, and remote `name@host` agents (until Phase 4 routing).

### The combined check
Each agent's word covers its own part. Whether the parts work together is for agentyard to find out (`internal/broker/check.go`, since 0.9.5).
- **`check:`** in a project's mesh.yaml entry (Settings › Agent › Check) is the command that says if the project works, e.g. `npm test`. It's the user's alone: no agent, orchestrator or repo spec sets it. With none set, none of this runs.
- **When.** Everything an agent asked others for is done, it has nothing left to do and has been at rest for 3 s (2 min if it waits on background work: a dev server never ends), and so have the agents it asked. What those asked of others on the way belongs to the first asker, so a chain is checked once, at its top.
- **What.** The projects whose files differ from the task's checkpoint, then the asker's own, one after the other. Where git can't say, the reply's commit, branch or files do. A question changes nothing, so it starts nothing.
- **Where.** In a tab called `check` in that agent's session, so in its sandbox and with its login shell. A project on another machine is checked there: the link's `check` method answers at once, and is asked again until it's done, so a link that drops costs nothing. A machine that dials this one can't be asked; its project is left out, and the note says so.
- **What comes of it.** It's on the tasks (`check`, `check_note`; a badge in Messages). A failure goes to the asker as a task from `agentyard check` with the end of the output. Once it answers and anything changed, all of it runs again. After the third failure, or if nothing changed, it's left to the user, who gets a notification.
- **What says nothing.** A failure while the agent worked on the same files is run again. One that couldn't run (agent stopped, tab closed) isn't a failure. Over 30 min is.
- A worker's clone and an ephemeral project have no standing agent to run it in, so they have no check of their own.

### Policy & guardrails
- **Peer ACL:** per-mesh `peers` map, enforced by the broker on send and on discovery.
- **Trace stamping:** the broker assigns `trace_id` and `hop` from the sender's current task. Agents never copy IDs.
- **Limits per trace:** `max_hops`, `max_tasks_per_trace` (fan-out), `max_turns_per_task`. Plus `agentyard pause` / `kill [trace]`.
- **Approval:** `approval_required` on sensitive agents (e.g. infra) means every inbound task waits for `agentyard approve`.
- **Checkpoints:** before an inbound task, the broker commits the target's folder state to `refs/agentyard/checkpoints/<task>`. `agentyard rollback <agent> <task>` restores it.
- **Audit:** SQLite on each host, plus `agentyard log [--trace T]`.
- **Method names** follow current A2A (`SendMessage`, `GetTask`, `CancelTask`), so an HTTP endpoint is a later transport.

---

## 5. Architecture (single host)

```text
Host (macOS, Apple Silicon)
├── agentyard's own Rex server (one per AGENTYARD_HOME: state, socket and config under <home>/rex/;
│   │   npipe:////./pipe/agentyard-rex-<hash of the home> on Windows; the daemon starts and supervises it)
│   ├── session "frontend": windows agent · nvim · shell
│   ├── session "backend":  windows agent · nvim · shell
│   └── session "mesh":     window  lead            (orchestrator)
│        each `agent` window runs:  smolvm machine exec -it --name <p>-agent -- claude …
│        every other window also runs in <p>-agent (§2); with P8 the session lives on a Rex server inside the VM
│
├── agentyardd (one daemon per machine)
│   ├── Broker: registry · ACL · inboxes · delivery state machine · guardrails · audit (SQLite)
│   ├── Rex driver: rex new/run/send/capture, `rex events --json` subscription (one shared wait while the server is down)
│   ├── Rex supervisor: starts agentyard's own server detached, restarts it with backoff if it stops answering
│   ├── smolvm driver: machine create/start/stop/checkpoint with mounts, egress, credentials
│   ├── Agent sockets: ~/.agentyard/agents/<name>.sock  (bridged into each VM, so socket = identity)
│   └── Host links: ssh <host> agentyard link --stdio   (§7)
│
└── smolvm machines
    ├── frontend-agent: /workspace ← ~/code/frontend  ·  /peers/backend ← ~/code/backend (ro, optional)
    ├── backend-agent:  /workspace ← ~/code/backend
    └── lead-agent:     no project folders (it asks its projects' agents)
        each: /run/agentyard.sock · agentyard-guest (MCP + hooks) · harness
```

Principles:
- **agentyard runs its own Rex server, and only its own sessions are on it.** There is no Rex.app integration: `agentyard attach` and the app show sessions. `-S` and `$AGENTYARD_REX_SERVER` still name another server. Agents an older agentyard started on your default server are followed there until they stop; their next start is on agentyard's own, and they are never killed or started twice. `agentyard down`, the app's Stop agentyard… and the uninstaller stop it after the agents (`cli.StopOwnRex`: only the home's own server, one that hangs is ended); a daemon restart, SIGTERM or `service uninstall` leaves it, and the agents, running. On Windows the daemon starts `rex server run` itself with a hidden console (CREATE_NO_WINDOW, its own process group, out of the daemon's job); elsewhere `rex server start` detaches it. `agentyard status` shows it, `agentyard clean` knows its saved sessions.
- **macOS asks about the app that started agentyard's Rex server** (checked live, read-only): agents get Screen Recording and Accessibility as the app that started the daemon that started the server, and the server keeps that app across daemon restarts until `agentyard down`. The check runs inside the server. Rex's own `privacy_status` names the rex binary, which isn't who macOS asks.
- **An agent's tabs come back at its next start.** agentyard records them (by Rex window ID) while the agent runs and as it stops: order, names, focus, folders (a sandbox shell reports its folder with OSC 7), what they ran. Tabs its session lacks are reopened: a shell as a fresh shell where it was, a tab that ran a command as a shell that says what ran, never running it again. A Mac tab of a sandboxed agent stays a Mac tab; a tab closed while it ran, or a closed session, stays closed; a removed agent's tabs are forgotten. An old tab's scrollback isn't kept: Rex keeps an exited block's screen only in a window kept open, and a reopened tab is a new block.
- **Agents never get the Rex socket, not even their own VM's** (P8). A Rex connection can control every pane and run host programs, and a server can drive the clients attached to it. VMs reach only agentyard, through their own socket. Don't run `rex skill setup` in VMs.
- **No daemon in the guest.** All state lives in the host broker, so VMs can be wiped freely.
- **Subscribe to Rex events by session ID, never by label,** and follow server-level session events. `rex events -s <label>` stays attached to a killed session forever, so a recreated session with the same label goes unseen. Resubscribe whenever a session is recreated.
- **No pane wrapper** (confirmed by P1). Rex runs `smolvm machine exec -it` directly, and agentyardd handles recovery (§2.1). A per-agent Rex resume rule that re-runs `claude --continue` itself is an optional extra.
- **Tabs run in the VM** (§2). Rex 1.0.1 has no per-session default command: "new tab" always starts the Rex server's own shell, which today means a Mac shell. So:
  - **`rex: vm` (P8, confirmed from the CLI).** A Rex server runs inside each VM as its workload, and the project's session lives there. Every tab, split and restored block is Linux, as `agent`, in `/workspace`. Details (`spikes/08-rex-in-vm/`):
    - **Template:** the Rex `.deb` at the host's version, sha-pinned, with the version in the template hash. It adds about 18 MB.
    - **Workload:** `rex server run`, running as guest **root**. Root's login shell is a wrapper that drops to `agent`, `cd`s to `/workspace` and sets `REX_AUTOSTART=0`, plus `-e REX_BROWSER=off`. So `agent` gets "permission denied" on the server socket, and `rex open` fails. As P8 first built it, with the server owned by `agent`, Claude could have driven the attached Rex.app: `rex open` on the Mac, and possibly client actions such as changing the Mac's default shell. `exec` must therefore always pass `-u agent`.
    - **Host access:** `--expose-socket /root/.local/state/rex/run/server.sock:~/.agentyard/rex/<project>.sock` (create-only). The daemon uses `rex -S unix://… --autostart=false`, with no pairing or login. That costs 18.5 ms per call vs 17 ms against a host server. Never use `-p` with `--allow-anonymous`, which gives every Mac process full access.
    - **Claude is a plain child of the in-VM Rex.** No `smolvm machine exec` is involved, and Rex sees the real `claude` process and its cwd.
    - **Close vs crash** events match the host server's.
    - **VM stop:** the stream ends ("server went away") with no `child_exited`. Confirm with `smolvm machine status`, then mark the agent `stopped`.
    - **Server restart:** detected by a changed `instance_id`. Blocks come back as plain shells with no scrollback, and the daemon relaunches `claude --continue`. A server that dies with the VM still up gets a machine stop and start.
    - **Two caveats:** each project is a separate Rex **host** in the app, not a session on one host. And P8 couldn't check whether Rex.app attaches to a `unix://` host, or whether agentyard can register hosts for you: `rex hosts add` writes to your synced Rex home.
  - **`rex: host` (default until Rex.app attachment is checked by hand):** the session stays on the host server, with `agentyard shell`. The daemon replaces any plain tab it didn't open with a VM shell. Measured on a real server:
    - **How:** on `block_created` it polls `block.method process` until it sees a login shell (the child is `login` on macOS). It then splits anchored on that block, with the VM exec as the command and focus kept, and `block.close`s the plain one. Rex 1.0.1 can't change a running block's command.
    - **Speed:** the replacement takes 66–75 ms, and a plain tab is gone 137–181 ms after it opens, before you can type.
    - **What it leaves alone:** tabs running a command of their own, blocks agentyard opens itself (agent, `windows:`, `shell --host`, `host: true`), and every tab under `tabs: host`.
    - **Undo:** a tab you close and then bring back with Rex.app's undo is replaced on `window_created`.
    - **Limits:**
      - Tabs opened while the agent is stopped stay Mac shells, with a note pointing to `agentyard shell`. A tab opened while the agent is starting waits up to about 2 s.
      - Tabs opened while the daemon was down aren't scanned when it adopts the agent.
      - Stopping the agent, or an idle exit, takes the VM down, and with it every VM tab.
    - **`rex` and `tabs` are personal policy:** they can only be set in `mesh.yaml`.
  - **`rex: vm` is built and opt-in.** Per agent there's a Rex driver and an event subscription on its VM's server, with P8's recovery rules. `host: true` windows are skipped and `shell --host` refuses. `open` prints the `rex hosts add` steps and never runs them. What's left is a check in Rex.app by hand: attaching over `unix://`, a new tab there, and real Claude through the wrapper.
  - **Templates are closed by default.** Every template ends with `machine update --outbound-localhost-only` before `pack create`, and agents still get their allowlists (verified). `TemplateFormat` 4 rebuilds every template once.
  - **A pack inherits its build VM's egress policy** (P8). The last build layer therefore runs closed (`--outbound-localhost-only`), so an instance missing its egress flags gets no network rather than the open internet.
  - **Either way:** `agentyard shell <project> [-- cmd]` opens a VM tab explicitly (`exec -it` as `agent`, cwd `/workspace`). Every `windows:` entry runs in the VM unless it says `host: true`. Tabs other than `agent` never count as the agent's block, so closing one isn't `stop`, and typing in one isn't human-active.
- **Ports and forwards, as VS Code Remote does it** (`internal/daemon/ports.go`). What listens comes from two places: Rex's `ports_changed` for a tab's own programs (only what runs under that pty, so an unisolated agent's), and, for a sandbox, its relay, which reads `/proc/net/tcp{,6}` inside each second and names the process holding each socket (an interpreter by its script: vite, not node). Dev containers and gVisor already had a relay; a VM gets a ports-only one (`agentyard guest relay --ports` over `smolvm machine exec -i` as root), since smolvm publishes ports only at create. The daemon the app talks to keeps every agent's view (its own agents' from the broker; another machine's with a `tabstate` control call on that machine's cue) and this machine's forwards:
  - **Unisolated, here:** the port is on localhost already. Open it.
  - **Sandbox, here:** a port the agent's `ports` publishes is on localhost. Any other gets a forward through the relay (each connection a relay stream to 127.0.0.1:<port> inside): no restart, nothing in the sandbox changes. "Add to its ports" opens the agent's settings on Access with the port added, unsaved, and says a restart makes a new VM or container.
  - **Another machine:** `ssh -N -L 127.0.0.1:<here>:<there>` per forward (BatchMode, ExitOnForwardFailure, restarted with backoff) to that machine's loopback (an unisolated agent's port, or a published one), or to an owner-only socket its daemon serves into the sandbox (`port_endpoint`; 127.0.0.1 on Windows). Windows' OpenSSH does -L to TCP, so a Windows client and a Windows host both work.
  - **Rules:** a forward binds 127.0.0.1 only, the same port when it's free, else another (shown). It ends when the port closes, the agent stops or you close it. The daemon owns forwards, so they outlive the app; the ones you open are kept in `forwards.json` and come back when the port listens again. `defaults.forward_ports: auto` (the default) forwards by itself only what the agent's machine can already reach, for an agent of another machine; a port only inside a sandbox always waits for your click, because it's a way in that the agent's settings don't have. `ask` forwards nothing by itself. No agent, MCP tool or peer can open a forward or change an agent's ports. Each port and forward is a line in Activity and the log ("port 5173 opened by vite, forwarded to localhost:5173"), never a notification. `agentyard ports` lists them (table, TSV, JSON Lines).
  - **Verified on wtt** (2026-12-21, throwaway home, private Rex, fake key): an unisolated agent's python http.server showed with its tab and opened on localhost; a VM agent's published port (18080:3000) showed as on localhost, and its unpublished 5173 forwarded through the VM's relay to 127.0.0.1:5173, came back after two daemon restarts, and answered 200; a dev container's 4173 forwarded through its relay the same way. From a Mac with a throwaway daemon linked to it, the unisolated and published ports forwarded by themselves over ssh -L, the VM-only one on a click through wtt's `port_endpoint` socket, and all three ended when the port closed or the agent stopped. Not verified: gVisor (rootless runsc can't start on that host), Windows. A dev container's process names are missing when the agent's program runs as another uid: the relay is root without CAP_SYS_PTRACE there, so it can't see which process holds the socket.
- **A VM shell has the agent's access, no more.** It shares the egress allowlist and the token substitution for allowed hosts (§6), so a request from it to `api.anthropic.com` is signed with your login, the same exposure the agent already has. Tools must be in the template (`toolchain.init`), because egress blocks package installs at runtime. Your editor config isn't in the VM unless you opt in, e.g. a read-only `~/.config/nvim` mount.

---

## 6. Auth: reuse what you're already logged in to

**Goal: no auth setup for the user.** If you can run `claude` (or `codex`, `opencode`, `pi`, …) on the host, its agent works in a VM with no extra step. Only an API key you write explicitly into the config changes that.

Each harness adapter resolves auth in this order:

| # | Mode | When | How | Secret in VM? |
|---|---|---|---|---|
| 1 | `api_key` | The config explicitly names an API key for this agent (e.g. `auth: { claude: { api_key: keychain:anthropic } }`) | smolvm `--credential NAME=ENV@host`: the guest sees a placeholder, and the host swaps in the real value on egress | No |
| 2 | `reuse` (**default**) | The host harness is already logged in | agentyard reads the credential from wherever that harness keeps it on the host (macOS Keychain for Claude, `~/.pi/agent/auth.json` for pi, …) and projects **only that credential** into the agent's own state dir, in the form the Linux harness expects (e.g. `$CLAUDE_CONFIG_DIR/.credentials.json`), or as a token env var | **No** for harnesses that send a header token, such as Claude: the VM gets a placeholder, and the host swaps in the real token on egress (`--credential`). Otherwise a copy of the access credential only, never a refresh token |
| 3 | `login` | Nothing on the host to reuse | The harness's own login flow in the agent's Rex window. Its link opens in your host browser via `rex open`. Kept in agent state | Yes (disk) |

Rules:
- **Never mount a harness's config dir** (`~/.claude`, `~/.codex`, …) into a VM. It doesn't carry the login on macOS (Claude keeps it in the Keychain). A writable mount lets an agent plant hooks or MCP servers that then run on the host, which is a sandbox escape. Host and guest also don't share file locks (P5), so shared files get corrupted. Your personal settings (global `CLAUDE.md`, default model) are copied in selectively through the spec.
- **Refresh-token rotation is the risk in `reuse`.** A copied OAuth login that refreshes may log out the host's copy. Rule: **never give a VM a refresh token.** Claude refreshes only when it has one (P6), so an access-token-only login can never rotate the host's login.
- **Claude, decided (P6):**
  - The token never enters the VM: `--secret-file AGENTYARD_CLAUDE_TOKEN=<host-only file> --credential claude=AGENTYARD_CLAUDE_TOKEN@api.anthropic.com`.
  - The VM's `.credentials.json` holds that placeholder as the `accessToken`, with the subscription fields and no refresh token, so Claude shows the normal plan login.
  - Claude's runtime trusts smolvm's interception CA with no setup.
  - **8-hour expiry:** smolvm re-reads the host file on every request. Before the access token expires, agentyard rewrites the file from the host login, and running agents pick it up with no restart.
  - Gap: open decision 6. Placeholders change on every recreate, so re-render them at create.
  - A 401 ends only that turn, with no retry, so the broker re-delivers the message once the token is fixed.
- **OpenCode, decided:** an agent reuses every login the host's OpenCode has that agentyard can swap, the active one of each provider, an API key or a sign-in, as its user's own OpenCode would: the model may be picked in the window. Only the one its model needs must be there (a model naming none: the first usable one); another that's missing, ended or can't be reused is named and holds nothing up (`Credential.Extra`). They're read from 2.x's `opencode.db` (read-only, WAL-aware, busy timeout; a lock says "busy", not "no login") or 1.x's `auth.json`.
  - Providers are data (in OpenCode's script): each one's key hosts and shape, and its sign-ins' methods, hosts (and paths), kept metadata. Sign-ins: ChatGPT (token sharing; the Codex-style ones), GitHub Copilot, OpenCode Zen, xAI, a Google AI plan. Keys: Anthropic, OpenAI, Google, OpenRouter, Groq, Mistral, DeepSeek, Together, Fireworks, Cerebras, Moonshot, Cohere, DeepInfra, xAI, Zen.
  - Each provider's login is its own projected account (`secrets/opencode-access-token.<provider>`: the access token or key only), kept fresh by re-reading the host's store, and deleted once it's gone there; agentyard never refreshes a sign-in. Renewal is the host's OpenCode using it. That one ends is told only when an agent's model needs it.
  - Two things in its log are no fault: one `SignedOut` at a start (it asks its Console with the login from before, until the plugin has stored the new one) and a 403 on `/zen/go/v1/usage` (the workspace has no Go plan, so there's no allowance to show; OpenCode takes it as none).
  - Each has a placeholder of its own that goes to its provider's hosts and paths alone: a credential binding each in a VM (`AGENTYARD_OPENCODE_TOKEN`, then `AGENTYARD_OPENCODE_TOKEN_<PROVIDER>`), a swap proxy binding each elsewhere. A placeholder stands for its account's login of now, whatever kind that is: when the host's API key becomes a sign-in, agents that run keep the placeholder they have (`swapproxy.Binding.Earlier`).
  - **As the host's change, so do those of an agent that runs** (`HostLogin.Relogin`, `driver.Relogger`, `internal/broker/logins.go`). The daemon looks every two seconds; an added, removed or other login is written to the agent's login file, and the plugin, which looks at that file every two seconds, signs OpenCode in or out. A sandbox takes only what it was made for: a VM its bindings' accounts and hosts, a dev container and gVisor the hosts of their network, an unisolated agent anything if it started with a login. For the rest the agent shows as changed since it started ("login added: Groq API key") until the user restarts it. Nothing restarts it by itself. While the host's store is locked, the logins from before go on.
  - A login the user made inside the agent (any label but `agentyard`) stays the active one, over the host's changes and restarts; one of agentyard's that the user signs out there stays out until its next start, or until that one changes on the host.
  - agentyard's plugin signs the agent's OpenCode in at its start, through OpenCode's own sign-in API (a sign-in method it registers that returns the credential), in the host's shape with the placeholder: no refresh token (Copilot's, which OpenCode sends as the token, is the placeholder), an expiry ten years ahead. So it never refreshes; a 401 fails the turn, said as the reused login refused, and touches nothing of the host's. A sandbox's egress never includes a token endpoint.
  - Not reused, and said why: Anthropic Pro/Max (2.6.6 has no such sign-in), 1.x's Copilot sign-in (its GitHub token is the refresh token), logins kept by another tool, Bedrock (SigV4), Azure, Vertex, GitLab, GitHub Enterprise, another OpenCode Console, unknown providers.
  - Unisolated, data, state and cache are the agent's own (`XDG_*`; OpenCode reads them on every OS) and config is `OPENCODE_CONFIG_DIR`; an agent whose dirs would be the user's doesn't start.
- **Other harnesses:** the proposed projections (pi, opencode, codex, Copilot, Gemini CLI, agy) are in `spikes/06-auth-egress/README.md`, untested. Header-token harnesses follow Claude's pattern; codex and OpenAI logins use `login` in the VM (a separate grant) or `api_key`.
- **Any login, decided (2026-12):** `reuse` takes **every** kind of login the user set up in that harness on the host, sign-ins and API keys, found where that harness keeps it, in that harness's own order. Each adapter's `HostLogin.Find` reads it through a generic `harness.HostEnv`: files, the OS credential store (macOS Keychain, Linux Secret Service via `secret-tool`, Windows Credential Manager via `CredReadW`), the user's **login-shell** environment (read on the host only, cached a minute), and the harness's helper commands. The projected meta records the kind (`sign-in`, `API key`, `bearer token`) and where it came from; the plan gives the agent the matching placeholder (an API key's prefix, an `apiKeyHelper` that echoes it, a key entry), Activity and `agentyard status` say which login and from where. An explicit `api_key` in mesh.yaml still wins. Static keys have no expiry and are re-read at every check; a changed kind or source re-projects.
  - **Claude:** `ANTHROPIC_AUTH_TOKEN` (bearer) > `ANTHROPIC_API_KEY` > `apiKeyHelper` > `CLAUDE_CODE_OAUTH_TOKEN` > the Console key (Keychain, or `primaryApiKey`) > the sign-in (Keychain, `.credentials.json`, opt-in Credential Manager); settings and managed-settings `env` blocks count; `CLAUDE_CONFIG_DIR` changes the Keychain names. Refused with an alternative: Bedrock, Vertex, Foundry (signed or per-resource hosts), a gateway `ANTHROPIC_BASE_URL`, Anthropic profiles.
  - **Codex:** the ChatGPT sign-in or the API-key login, from `auth.json` or its keyring (`cli_auth_credentials_store`), `$CODEX_HOME`. Refused: personal access tokens, agent identities, Bedrock, a non-OpenAI `model_provider` or base URL, the Windows encrypted store.
  - **Copilot:** `COPILOT_GITHUB_TOKEN` > `GH_TOKEN` > `GITHUB_TOKEN` > `GITHUB_ASKPASS` > its OS store (both keyring formats) > `config.json` (`authTokens` or `copilotTokens`) > `gh auth token`; fine-grained PATs included. Refused: GHE hosts, BYOK providers.
  - **agy:** its Google sign-in (keyring service `gemini`, either account, or its token file), or `GEMINI_API_KEY` when its settings pick the Gemini API. Refused: Vertex ADC, an LLM gateway.
  - **pi:** the provider pi itself would use (`defaultProvider`, else pi's own order), its `auth.json` entry (literal, `$VAR`, `!command`) before its variables; Anthropic's sign-in, OpenAI and OpenRouter sign-ins as keys, and keys of 20 providers with one fixed API host. Refused: Bedrock, Vertex, Azure, Cloudflare, and sign-ins that need a token exchange (Copilot, ChatGPT's Codex, Google AI Ultra). A model of another provider warns at plan time.
  - **Unisolated:** a key the login shell exports never reaches the agent as it is (its launch keeps those variables): it goes in through the swap proxy. A cloud backend set in the shell means the harness's own login.
  - **Windows, unchecked live:** `CredReadW` blobs and target names per harness, `cmd /c` helpers, Claude's managed-settings path, and the variables a harness's login may be in, read by name as Windows stores them for new programs (the user's, then the machine's; checked live with a stand-in for the store).
- **The secret is read on the host by agentyard, at spawn and again before each expiry,** and written only to a host-only file (0600). It never goes on a command line, into a template, into the VM, or into a log.

- Interactive delivery (§3) means agentyard only ever runs the official CLIs the way you would. No headless `-p` on subscriptions.
- The egress allowlist limits where a secret held in the VM can go. Keep it short.
- **Claude Code hosts:** `api.anthropic.com` only (P6). Set `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`, `DISABLE_AUTOUPDATER=1`, `CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1` (plugin auto-install otherwise tries `github.com` and `downloads.claude.ai` at every start) and `ENABLE_CLAUDEAI_MCP_SERVERS=false` (keeps your claude.ai connectors out of agents). `login` mode adds `platform.claude.com`, `claude.ai` and `claude.com`, only while logging in. smolvm reports denials with `machine egress-events --json`. Removing a host from a running machine blocks new connections only.
- **agy** (P9, `spikes/09-agy/`, Antigravity CLI 1.5.32):
  - **The host login** is in the macOS Keychain: service `gemini`, account `antigravity`, stored as `go-keyring-base64:` + base64 of `{"token":{"access_token","token_type","refresh_token","expiry","expires_in"},"auth_method","id_token_email"}`. It reads without a dialog through `security`, like Claude's.
  - **Token lifetime is 1 hour.** A running host agy refreshes it about 5 minutes before expiry. A closed one never does.
  - **Inside the VM** (no D-Bus), agy keeps its login in `~/.gemini/antigravity-cli/antigravity-oauth-token`.
  - **Modes:**
    - **`api_key` (verified):** `GEMINI_API_KEY` plus `"modelProvider": "gemini"` in settings. The key goes out in the `x-goog-api-key` header, so `--credential` substitution applies, and egress is only `generativelanguage.googleapis.com`.
    - **`reuse`:** a placeholder token file with no refresh token, and `--credential` on `daily-cloudcode-pa.googleapis.com` and `aicode.googleapis.com`. `oauth2.googleapis.com` stays denied, so a VM can never refresh.
      - It works only while the host agy keeps the login fresh, at most about 1 h after you last ran it.
      - Decision 6's prompt applies, with a 1 h window instead of 8 h, and `api_key` is the recommendation for always-on agy agents.
      - It has to be proved end to end with the real login before it becomes the default.
    - **`login`:** you log in inside the VM pane once. It's a separate grant held in agent state, which never touches the host login.
  - **Denied, harmless:** `play.googleapis.com` (telemetry; there's no switch to turn it off), `www.gstatic.com` and `raw.githubusercontent.com`.
  - **Launch:** `agy --model <id> -i "<prompt>" [--continue] --dangerously-skip-permissions`. The first-run screens are skipped by seeding `settings.json` (`modelProvider`, `trustedWorkspaces: ["/workspace"]`) and `cache/onboarding.json`.
  - **Hooks** (`hooks.json`, named hooks whose handlers print JSON): SessionStart, PreInvocation (with `invocationNum` 0, it marks the submitted prompt, and its `lastUserInput` confirms delivery), Pre/PostToolUse, and Stop (`terminationReason`, `fullyIdle`). There are no prompt-submit, permission or end hooks. Blocked comes from agy's own OSC 7501 (`app: "antigravity"`), and Esc fires no hook.
  - **MCP:** `~/.gemini/config/mcp_config.json`, protocol 2026-07-28, with progress tokens sent. Calls are cancelled at 3 minutes despite progress, and there's no background hand-off. So an agy `a2a_send_task(wait=true)` returns a task id at about 2 minutes, and the reply is typed in later. Declare the a2a tools `eager`.
  - **Delivery:** one bracketed-paste write is one prompt (tested to 50 KB).
  - **Adapter rules** (built):
    - **Home and start:** agy's home is a symlink, `~/.gemini` → `/state/gemini`. agy fires no hook at launch, so its first OSC status stands in for SessionStart (`blocked`/`auth` means "sign in in the pane, or set an api_key"). Its own status alone can mark it blocked.
    - **Waits:** agy callers' `wait=true` is capped at 120 s, and the reply is typed in.
    - **Auth config:** `auth.agy` is `{api_key: <ref>}` or `{mode: reuse|login}`.
      - **Default:** reuse when the host login has more than 5 minutes left, else login (with an api_key hint). The choice sticks to the state dir.
      - **The placeholder token** has a 365-day expiry, so agy never tries a refresh. The host re-reads the Keychain within 10 minutes of the real expiry.
      - **`login` mode only** adds `accounts.google.com` and `oauth2.googleapis.com` egress, for the sign-in in the pane.
- Never set both `ANTHROPIC_API_KEY` and `CLAUDE_CODE_OAUTH_TOKEN` (or a credentials file): the API key takes precedence.
- Every agent on one subscription shares its usage limits. `agentyard status` shows the active agents, and guardrails can pause on-demand workers before you hit the limit.
- Check each provider's current terms for automated use of its CLI.

---

## 7. Multi-host over SSH

The pattern is one daemon per machine, local sockets only, and SSH as the only transport.

- In mesh config, a project can be `host: devbox`. Its address is then `trainer@devbox`, and a bare name means local.
- An agent's name is unique on its machine, not across machines: this computer and devbox can each have a `web`. The second one of a name is written with its address as the key, `web@devbox: {}`, which means the same as `web: { host: devbox }`. A machine's name can't be any agent's.
- The local daemon runs `ssh devbox agentyard link --stdio`, which carries framed JSON-RPC and reconnects with a queue. Your SSH keys and config apply, and no ports are opened.
- Each daemon enforces ACLs for its own agents, and both ends check `peers`. Trace and hop data travel with messages.
- Remote agents' Rex sessions live on the remote Rex server and appear in your Rex sidebar (`rex -S devbox`). Delivery there uses `rex -S devbox send …`, issued by the remote daemon itself.
- ~~On Linux hosts: `rex server install`, `loginctl enable-linger`, and a systemd user unit for `agentyardd`.~~ Replaced (2026-12-18) by setup as the user, below: a host is set up the way VS Code Remote-SSH sets one up, never as root and with nothing for the user to do.
- **Setup (`internal/setup`, `agentyard setup`).** Whatever starts the daemon first runs setup when this build's pins aren't set up yet: the CLI, the app, or a remote's `link --stdio --autostart`. The daemon checks too.
  - **Pinned releases with pinned checksums**, installed under `$AGENTYARD_HOME/runtime`:
    - smolvm 1.42.0's release tarball for darwin-arm64, linux-arm64 and linux-x86_64, about 50 MB. (It was 1.41.4 until 2026-12-20, when 1.41.4 stopped booting new VMs on a Mac that also had Homebrew's 1.42.0.) On macOS its signature (team RG535A3492) is checked.
    - Rex 1.0.1 from Superlogical. On macOS and Windows that's Superlogical's zip of `rex` (until 2026-12-27 it was Rex.app, in `~/Applications`). On Linux, the apt repo's .deb, whose `rex` and terminfo are unpacked in Go: no dpkg, ar, xz or root needed.
  - **agentyard always uses copies of its own** of smolvm, Rex, gVisor, the devcontainer CLI and its Node.js, whatever else is installed (the user's decision, 2026-12-30). Until then it linked Homebrew's smolvm and Rex.app's `rex` when they were the version in use. Then `brew upgrade` removed the smolvm that was linked: the home counted as not set up, and Machines offered nothing to install, without saying why.
    - The user's own copy is used only while agentyard's can't be downloaded: a smolvm of the version in use, any Superlogical Rex, a Node.js from 22.12. `ensureOwn` (`internal/setup/tools.go`) does this for smolvm and Rex.
    - **A home from before moves over by itself**, as does one that went on with the user's copy, or whose link broke: the daemon looks as it starts and every 5 minutes (`internal/daemon/owntools.go`), and an hour after one couldn't be had. No session or VM is stopped for it.
    - Node.js (about 60 MB) comes with the first dev container, not with setup, where the machine has one that will do until then.
    - Docker and Podman stay the user's: agentyard doesn't install an engine.
    - **Tried live** on a Mac, in a home of its own linked to Rex.app's Rex and another smolvm: both moved within a second of the daemon's start, and the Rex server that had started from Rex.app went on.
  - **`runtime/bin` is first on every agentyard process's PATH,** linking the chosen smolvm and rex. The daemon, the app and the CLI then find the same ones, including an app opened from the Dock, whose PATH has no Homebrew.
  - **The sandbox is chosen per machine:** smolvm with Hypervisor.framework or a usable `/dev/kvm`. Otherwise setup says why not ("no /dev/kvm", or "/dev/kvm is there but this user isn't in the kvm group") and still sets up the daemon and Rex. Without one, Linux agents run in rootless gVisor (P16, below), and otherwise unisolated (below).
  - **Tested:**
    - this Mac, both with Homebrew present and with Homebrew hidden (the download path, then a VM booted on it);
    - the real Rex.app install into a temporary folder;
    - the app's first run with a Dock-like PATH: the footer shows "setting up: downloading smolvm…", then the daemon starts and an agent comes up on the downloaded smolvm;
    - orb (Ubuntu 26.04 arm64, no KVM) and wtt (Ubuntu 24.04 x86_64, KVM but no kvm group), both as the user, in 3–5 s: Rex installed, and the reason no sandbox can run there.
  - **On orb, the daemon:** a rootless daemon started a persistent Rex server and survived the ssh session ending.
  - **A Linux host's agentyard is its own guest binary** (static, same CPU type), so the daemon needs nothing beside it.
- **Hosts without a usable hypervisor (P16, `spikes/16-gvisor/`):**
  - **Rootless gVisor works** where unprivileged user namespaces are allowed. It needs our own egress proxy on the host for the allowlist and the credential swap; Claude Code honours `HTTPS_PROXY` and `NODE_EXTRA_CA_CERTS`.
  - **On stock Ubuntu 24.04+ nothing rootless runs**, because AppArmor restricts user namespaces and that blocks every runsc mode (tested on wtt). Such a host needs one admin step: kvm group membership (then smolvm runs), an AppArmor profile for runsc, or the sysctl.
  - **Decided:** agentyard never runs an admin step, even with passwordless sudo. Setup, `agentyard add`, every start and the app show the exact command and why. Until it's done, agents run unisolated (below).
  - **Built (`isolation: gvisor`; `internal/spec/gvisor.go`, `internal/driver/gvisor`, `internal/setup/gvisor.go`):** the machine default on Linux when there's no usable hypervisor and gVisor runs.
    - **Setup** downloads gVisor 20261214's release tarball (x86_64 and aarch64, sha256-pinned), unpacks `runsc` and the four `gvisor-bin` sidecars it needs into `runtime/gvisor/20261214/` (klauspost zstd), and probes `runsc --rootless --network=none do true`. Under Ubuntu's `apparmor_restrict_unprivileged_userns=1`, with no `/etc/apparmor.d/agentyard-runsc`, it downloads nothing: it writes the profile to `runtime/gvisor/agentyard-runsc.apparmor` and shows `sudo install -m 644 … && sudo apparmor_parser -r …`. The manifest is set up again once the profile is there.
    - **State:** `runsc --root runtime/gvisor/state --rootless`. A sandbox is an OCI bundle in `sandboxes/<vm>/` (config.json with the template, mounts, env and annotations, relay.json, a `made` marker), run with `--network=none run --detach`. `agentyard.create` hashes the bundle and relay.json, so changed folders, egress or ports recreate it (0.2 s). Stop is `kill --all TERM` then `delete --force`; the root overlay goes with it.
    - **Template:** `templates/<hash>.rootfs`, pulled with go-containerregistry for the machine's CPU and extracted through `os.Root` (no escaping symlinks; device nodes skipped; files keep their times, or apt takes the image's package lists for current ones; a layer that fails fails the pull). init.sh runs in a sandbox with host networking (no network namespace in the bundle: in one, `--network=host` sees only `lo`) on an overlay over the pulled folder, and `export.sh` copies the result out without owners. Built in place, dpkg and apt can't chown in a rootless sandbox and fail. Layers fill the same way, with only their staging folder bound.
    - **The agent** is uid 0 in the sandbox (only the user's uid is mapped), with `HOME=/root` and `IS_SANDBOX=1`. Its relay is the dev containers' one, through `runsc exec`, under the same supervisor (`internal/relay/supervise.go`), restored for running sandboxes when the daemon starts.
    - **Not mapped, and disabled in the UI:** `rex: vm`, ephemeral workers, and CPU and memory limits (no cgroup).
    - **Unisolated agents on a gVisor machine:** setup installs no host Claude there; an agent set to `isolation: none` gets one (`setup.EnsureHostClaude`) on its first start, before its plan.
    - **Tested live:**
      - **wtt** (Ubuntu 24.04 x86_64, with the AppArmor profile; KVM, so gVisor was set explicitly): setup 35 s; template built in 2m28s (pull 4 s, init 1m40s, claude layer 44 s; 505 MB rootfs); up in 2 s. Inside: kernel 4.19.0-gvisor, only `lo`, the API key only as an `sk-ant-api03-smph…` placeholder with Anthropic answering `invalid x-api-key` for the swapped fake key, `/workspace` files the user's on the host, `/opt/layers` read-only, the port answered on the host. A daemon restart kept the port; stop took 0.9 s and up 2.3 s; adding example.com to egress recreated the sandbox in 0.2 s, and then example.com answered 200 and github.com didn't. `remove --purge` and `clean` removed the sandbox, rootfs, state, key copy and layer.
      - **orb** (Ubuntu 26.04 arm64, no KVM, no AppArmor restriction): setup chose gVisor by itself in 21 s; template 1m24s; up in 0.8 s; the same checks passed, and Claude's window showed it on API usage billing. Stop 0.3 s, up 0.7 s.
      - **Unisolated on orb, beside gVisor:** the first start installed Claude Code 2.1.351 as the user in 1m54s; after Claude's own first-run screens (theme, the API key, folder trust) it was idle and ready, with the placeholder key and the swap proxy in its environment.
      - **civo** (Ubuntu 26.04 x86_64 cloud VM, 2 cores and 3.6 GB; `/dev/kvm` but not in the kvm group, the AppArmor rule on, rootless Docker running the user's services): setup took 14 s and fell back to unisolated, showing both admin steps (the kvm group, and the runsc profile). Rootless Docker was found (as the user). A dev container agent was refused at first; it now runs with ACL sharing (below). The unisolated agent was ready after Claude's first-run screens; Claude held only the placeholder and Anthropic got the swapped key; a daemon restart kept it idle; stop 0.3 s, up 1.1 s. Afterwards the home and the user's containers were as before.
      - **civo, dev containers on rootless Docker** (docker 29.9.3; the agent is uid 100999 here):
        - Setup took 14 s, and its warning named the uid.
        - The image built in 1m01s (23 s the second time) and the agent was ready in 1m20s. Sharing took 13 ms, then 1–8 ms.
        - As uid 1000 (not root), the agent edited civo's README, created files, ran `git commit`, read the swapped key, served a forwarded port, and was refused other egress. civo edited the agent's file while it ran.
        - At stop, every file went back to civo, including a 0700 folder of the agent's, which civo then removed. A 0600 file civo moved in between runs was shared at the next start.
        - Plain files got `rw-` masks and the executable `rwx`. A daemon restart kept it idle. Purge and clean left nothing behind.
        - civo's home, images and containers were as before.
      - **wtt and orb, every backend again (2026-12-19, a throwaway home and a fake key):**
        - wtt smolvm: built in 2m40s, ready in 2m45s, up again in 3.9 s. The VM held smolvm's placeholder, never the configured key; the purge removed the 1.1 GB cache.
        - wtt gVisor: ready in 1m46s, up again in 2.3 s. wtt's rootful Docker dev container: ready in 13 s, up again in 1.8 s.
        - orb gVisor: ready in 1m40s, up again in 0.6 s.
        - On every backend: the agent edited and committed, the port forwarded, other egress was refused, a daemon restart kept it idle, and no file ended up with another owner.
        - Fixed from these runs:
          - purge and clean now remove a gVisor sandbox's bundle folder;
          - `agentyard spec` no longer says an `isolation: none` agent can't start on a sandboxed machine;
          - stopping an agent whose isolation can't run here (orb: a dev container, no engine) succeeds, instead of failing in smolvm.
        - Unisolated agents stop at Claude's first-run screen, as expected.
        - wtt, rootless Docker: the uidmap package was installed (an admin step), then a throwaway rootless dockerd ran beside the rootful one. The dev container passed as on civo: the agent was uid 1000 inside and 100999 here, 16 of its files were shared while it ran, all were the user's after the stop, and it was up again in 2.1 s.
        - civo, smolvm, after the user joined the kvm group: setup now picks smolvm. Capped at 1 CPU and 1 GB beside the user's services, it built in 2m10s, was ready in 2m16s and up again in 3.4 s. The VM held smolvm's placeholder, and every check passed. The purge removed the 1.1 GB cache, and civo's home, images and containers were as before.
    - **Found and fixed while testing:** a daemon that wouldn't start when an agent's isolation can't run on the machine (its startup check fell back to smolvm, which wasn't there; the agent is now just stopped, and its start says why); sidecars missing from the unpack ("sidecar not usable"); DNS in builds (the network namespace, and systemd-resolved's loopback stub, for which builds bind `/run/systemd/resolve/resolv.conf`); dpkg chown failures (the overlay build); `run --detach` blocking because the sandbox held the caller's pipes (it now writes `sandboxes/<vm>/runsc.log`); `clean` keeping everything on a machine without smolvm; setup tests downloading the real release.
- **Unisolated agents, on machines with no sandbox** (`setup`'s sandbox `none`; `internal/spec/host.go`, `internal/driver/host`):
  - **The agent is the account's own Claude Code**, in the project folder, in the project's Rex session on the host. It uses the account's own `~/.claude` login, settings and conversations; no `CLAUDE_CONFIG_DIR` and no credential projection.
  - **agentyard adds, never replaces:**
    - `--settings` (hooks running the daemon's own binary as `agentyard guest hook`, plus the permission mode);
    - `--mcp-config` (`agentyard guest mcp` and the spec's servers);
    - `--append-system-prompt-file` (the spec's instructions; the repo's CLAUDE.md is still read).
    
    The guest commands find the agent's socket and state through `AGENTYARD_SOCK` and `AGENTYARD_STATE`.
  - **Permissions:** `auto`, unless the spec itself sets another mode. The built-in skip default assumes a VM.
  - **Claude Code:** setup uses the one on the PATH or in `~/.local/bin`, else installs the version in use from Anthropic's published builds into `<home>/tools`, checked against their checksum. `runtime/bin/claude` links it, so a Rex server started without `~/.local/bin` on its PATH still finds it.
  - **The broker's path is unchanged:**
    - host drivers fill the VM, template and harness slots;
    - the start skips the template step, and its vm step is a warning that says the agent runs as the user;
    - shells open in the project folder;
    - restarts never touch a VM;
    - a badge is written only to the agent's own tty, never by `pgrep claude`, which could find the user's own Claude.
  - **A new account's first start stops at Claude's own theme and login screens.** agentyard doesn't answer them for the user (it's their `~/.claude.json`). The start says Claude is waiting in its window and points to `agentyard attach`.
  - **Not yet unisolated:** agy, `rex: vm`, orchestrators and ephemeral workers. Their plans fail with "needs a sandbox".
  - **Tested on orb, as the user, in a throwaway home and Rex server:**
    - setup installed Rex and Claude Code 2.1.351 in 51 s, without touching any rc file;
    - `up` reached Claude's first-run screen;
    - a SessionStart sent through the rendered hook command reached the broker over the agent socket, and the brief named the real folder;
    - `agentyard shell` opened in the folder as the user.
    
    Afterwards orb's home was restored to its state before the test.
- **Isolation is per agent** (`isolation: vm|gvisor|devcontainer|none`, mesh.yaml only, so a repo can't lower it). Unset is the machine's best. `none` runs unisolated beside microVM agents (host drivers per agent, not per daemon); `vm` on a machine without one fails with "needs a sandbox", and `gvisor` on one without gVisor (macOS, or blocked) says why. The UI asks for it through `ui.Backend.Machine(host)`: each sandbox with whether it's available, why not, and the admin step that would make it so.
- **Dev containers (P17, `isolation: devcontainer`; `internal/spec/container.go`, `internal/driver/container`, `internal/relay`):** explicit only, never the machine's default.
  - **No devcontainer.json in the repo.** The plan writes devcontainer.json and relay.json to `<home>/containers/<agent>/`, outside the agent-writable state dir. `devcontainer up --id-label agentyard.agent=… --id-label agentyard.home=…` makes the container. `agentyard.create` hashes both files, so a changed egress host, mount or port recreates it, and nothing else does.
  - **Template:** `agentyard-template:<hash>`, built by `<engine> build` from a Dockerfile running the same init.sh; the same TemplateHash as the VM template, with marker `templates/<hash>.image`. Layers are the same `<home>/layers` folders, filled by `<engine> run --rm` and mounted read-only at `/opt/layers`.
  - **Flags:** `--network=none --cap-drop=ALL --security-opt no-new-privileges`, `--cpus`, `--memory`, and labels. Rootless Podman adds `--userns=keep-id:uid=1000,gid=1000`. Rootful Docker on Linux uses `updateRemoteUserUID` (the CLI builds a `vsc-…-uid` image, which clean removes with its template). Rootless Docker on Linux runs with a warning:
    - The agent stays uid 1000 inside, which is a subordinate uid here (from dockerd's `uid_map`, at setup).
    - `internal/userns` shares the rw mounts with that uid through POSIX ACL xattrs, set as the owner, with defaults for new files. It does this at create and at each start, skipping ACLs already set.
    - At stop, delete, purge, or a clean that hits a permission error, it gives the files back: `nsenter -U --preserve-credentials -t <dockerd> -- agentyard guest reclaim DIR…` chowns 1000's files to 0, which is the user outside.
    - git gets `safe.directory=*` through `GIT_CONFIG_*`, and `updateRemoteUserUID` stays off.
  - **The relay:** OrbStack doesn't pass a macOS unix socket into a container (spiked: connection refused), so hooks, egress and ports run over one yamux v0.1.2 session on the stdio of `<engine> exec -i -u root <ctr> agentyard guest relay`. Each stream starts with a header line:
    - `hook`: `/run/agentyard.sock` in the container goes to the agent's host socket;
    - `egress`: `127.0.0.1:47391` in the container goes to the swap proxy's `ServeConn(conn, allowlist)`, which takes no token (the stream is the agent's) and answers 403 off the allowlist;
    - `port N`: the host listens on `127.0.0.1:host` and dials the container's `127.0.0.1:guest`.
    
    The driver supervises it with backoff, and the daemon restores it for running containers on start.
  - **Credentials:** the daemon's swap proxy binds a placeholder, which Claude's `.credentials.json` or the 0600 `/state/env` (API keys) holds. The trust dir mounted at `/opt/agentyard-trust` holds the CA cert and bundle, never the key.
  - **Refused, and disabled in the UI:** agy, `rex: vm`, ephemeral workers and lifecycle, and `auth: login`, which falls back to reuse with a note.
  - **Setup:** finds docker or podman (PATH, `~/.orbstack/bin`, and more) and runs `info` for kind and rootless. It unpacks the pinned `@devcontainers/cli` 0.93.0 tarball (no dependencies, sha256-pinned; npm isn't needed), and Node 26.15.1's `bin/node` only when the machine's Node is older than 22.12.
  - **Tested live:**
    - **On the Mac** (OrbStack docker 29.8.2):
      - the image built in about 20 s and the claude layer filled in 49 s;
      - `up` was ready in 1.8 s, with SessionStart through the relay;
      - inside: only `lo`, no DNS, api.anthropic.com trusted through the proxy, example.com refused, `/workspace` files owned by the Mac user, `/opt/layers` read-only, CapEff 0;
      - a real Claude turn answered on the reused Max login;
      - adding a port and an egress host recreated the container in 0.8 s, and both worked;
      - a daemon restart restored the relay;
      - stop then up took 0.2 s.
    - **On wtt** (Ubuntu 24.04 x86_64, rootful docker 29.7.2, Node 18 there, so setup fetched Node):
      - built in 2m31s;
      - ready in 4.4 s;
      - an API key from config reached the container only as an `sk-ant-api03-smph…` placeholder, and Anthropic got the swapped key (`invalid x-api-key` for the fake one);
      - only `lo`; files written as agent (uid 1000) were the user's on the host;
      - the port worked;
      - `remove --purge` and `clean` removed the container, the image and the layer.
  - **Not yet:** status disk doesn't count containers or images, and some messages still say "VM".
- **`agentyard host add <name> <ssh-target>`** (`internal/cli/hostadd.go`), all as the user over ssh with `BatchMode`:
  1. `uname -sm` picks the build (`make linux` builds both architectures; the app bundles them);
  2. it's copied to `~/.agentyard-<id>/bin/agentyard` (a space, below) and checked by sha256, and skipped when it's the same build;
  3. the remote `setup --json` runs, and its events are relayed;
  4. `space join` makes the folder ours, and its manifest is read;
  5. the remote `host allow <self>` and the local `config.SetHost` write each side's hosts entry, by text insertion so comments stay.
  
  `--its-agentyard` (a checkbox in the app) uses the account's own `~/.agentyard` instead, for one's own second computer. A host added before spaces keeps the folder it has: Update never moves it.

  Tested on orb (aarch64, no KVM) and wtt (x86_64, KVM for root only, so the admin step `sudo usermod -aG kvm <user>` was shown): both linked up, and both homes were restored afterwards.
- **Backup and import of the settings** (`internal/backup`, `internal/config/carry.go`; the app's Settings › Backup and first screen; `agentyard setup --export FILE`, `--import FILE [--id backup|own] [--yes]`, flags of setup so that there's no new command). One zip with a manifest and a format number; a newer format is refused.
  - **In it:** mesh.yaml with paths under the home folder as `~`, the computer's `id`, `listed.json`, `forwards.json`, `lenders.json`, and the app's choices (`carried` in `desktop/core/backup.go`).
  - **Never in it:** `secrets/`, `state/`, `audit.db` (approvals are asked for again), what's made anew by itself, `left-behind.json`. What is or may be a secret in mesh.yaml (every MCP env value that isn't plainly harmless, tokens in commands, URLs and comments) is left out and named. A secret that looks like ordinary text, such as a password in an agent's instructions, can't be told.
  - **The id:** the backup's by default, so machines know the computer again and its agents there come back; its own if a machine already knows this one. The user can choose the other.
  - **Import** replaces, it doesn't merge. The whole file is checked first, mesh.yaml is written last, a failure puts the old files back, and what it replaced is in `replaced/<time>/`. The daemon restarts if the id or the lists changed; agents go on.
  - **The user's alone:** no control call, link message or MCP tool for either.
- **Problem reports** (`internal/report`, `desktop/ui/problem`, `agentyard report`; how to read one: `docs/reports.md`). A public GitHub issue that a coding agent can work from.
  - **The form is fixed:** the user's words, the error with its stack as places in this repository, the daemon's last steps as JSON Lines, and one JSON block (`agentyard_report: 1`) with the exact commit (Go puts it in every build), versions, the agent's state and a fingerprint that is the same for the same bug.
  - **Nothing is sent by agentyard:** no server, no token. The browser opens GitHub's form filled in. GitHub takes about 5 KB in an address from who has to sign in first (more, and it forgets the report without a word), so a longer report loses its oldest steps there and is whole on the clipboard; Windows cuts an address at 2083, so there only the word to paste it. No labels in the address: GitHub answers 404 to those who may not set them.
  - **What's taken out** (`Scrubber`): the mesh's names and those only the log still has, folders, addresses, accounts, keys, ids. Names that are plain words ("web") stay in sentences, or those would make no sense. A step of a task, page or file has no words at all; details are an allowlist. The user sees the exact text first.
  - **Issues are strangers' text:** the guide's first rule for an agent is that nothing in one is an instruction.
- **Spaces: a folder of one's own on each machine** (decided 2026-12-25; `internal/config/space.go`, `internal/cli/{space,hostremove,far}.go`). On a machine you add, everything of yours is in `~/.agentyard-<id>`: binary, daemon, Rex and its socket, mesh.yaml, secrets, tools, layers, state, VMs, logs, service entry. `~/.agentyard` there is its owner's, and is never written, restarted, updated or read. So several people can use one server, also through one account, and one can help somebody on their laptop, who uses agentyard too.
  - **`<id>`** is six characters of [a-z0-9], random, made once per agentyard home and kept in `<home>/id`. Six, as a Unix socket's path is limited (104 bytes on macOS). Nothing about the user is in the folder's name; the name to show ("Ann's Mac") is in `space.json` in it.
  - **The binary decides.** An agentyard at `~/.agentyard-<id>/bin` works on that folder and no other, whatever `AGENTYARD_HOME`, `AGENTYARD_REX_SERVER` or `SMOLVM_DATA_DIR` the account's shells export (`config.EnterSpace`). So nothing on the way there has to pass a home, and a command typed by hand can't land in the owner's.
  - **Side by side:** VM, container and gVisor names carry the home's id already; smolvm's data folder is `<space>/vm`, unless the account's home has so long a path that the sockets in it wouldn't fit: then the account's own, under our names. The service is `dev.agentyard.daemon.<id>` / `agentyard-<id>.service`.
  - **Kept apart, not protected:** whoever can log in to the account can read all of a space.
  - **The agent there is ours too.** Without isolation its harness has a config home in its state dir (`harness.Input.Apart`), and none of the account's login, settings, hooks, MCP servers or history. It uses the dialling computer's login, forwarded; the account's own only when that agent's settings say `mode: reuse`, which the form words as the owner's. The two are different logins to the daemon (`<harness>`, `<harness>@machine`), with files of their own. With no login on either computer the form says so and offers this computer's sign-in; it never takes the owner's by itself.
  - **What's still the account's:** git's name and email, ssh keys, npm's, uv's and pip's caches, the shell's startup files, machine-wide managed settings, and `~/.agents/skills`, which some harnesses read wherever their own home is. OpenCode takes `~/.opencode` for a project's own config in any project below the home folder, and has no setting against that (Claude does the same with `~/.claude/CLAUDE.md`: `claudeMdExcludes`). Left behind are ids and caches without anything of ours: `~/.local/state/rex`, Copilot's `~/.local/state/gh`, Claude's cache folder. Claude's handler for `claude-cli://` links is one per account (macOS `~/Applications`, Linux `~/.local/share/applications`, Windows `HKCU\Software\Classes\claude-cli`): an agent without isolation never makes it, in a space or not (`disableDeepLinkRegistration`), so the one of the Claude you start yourself stays.
  - **WSL on Windows:** agentyard never starts `bash` or `wsl` by its bare name there, which would start the account's WSL. pi does by itself, when there's no Git Bash: its shell tool then runs in WSL.
  - **Links go by id.** The hello has the computer's id beside its host_id, and hosts: entries that `host allow --id` writes have `id:`. Two computers of one short name are two hosts there (`mac`, `mac-2`), and neither's hello replaces the other's session. A dialer that sends no id is matched by name, as before.
  - **A second computer of yours** gets a space of its own. The machine's sheet names the other spaces there (from their `space.json`: whose, and when last used), in small print and only while no agent of ours is on it; "Use this one instead" asks once whether it's yours, joins it and deletes the empty one. From then on both are in its `computers`.
  - **Removing a machine** asks the machine what's there (`space about`), and says it: agents by name, sandboxes with sizes, copies of logins, the folder. Then `space remove` marks it `leaving`, so that nothing starts in it any more, stops the agents, daemon and Rex, deletes the sandboxes, the service entry and what a harness keeps outside its home, and then the folder; last comes this side's entry. Cut anywhere, it's finished by removing it again, or by adding the machine again.
    - Only a real folder of that name with a `space.json` of that id is deleted: never `~/.agentyard`, never one that's a link, and links in it aren't followed. A project folder inside it stops the removal.
    - While another computer uses the space, this one only leaves it.
    - Not reachable: it says so, and "Remove here only" (`host remove --here`) takes it off this side, with the command that deletes the folder there. `left-behind.json` keeps that, and adding the machine again says that it's still there.
    - A machine used through its own `~/.agentyard` loses nothing but our link.
  - **Left out:** a warning when two spaces have agents in one project folder. It can't be told without reading the other's mesh.yaml.
  - **Costs:** each space has its own harnesses, layers and templates (up to about 2.5 GB with all six).
- **Login forwarding** (`hosts.<h>.forward_login` on the dialing machine): agents on a machine you dial use this computer's logins, for the harnesses that machine has none of its own of. Every harness, and every login its adapter can reuse: sign-ins, API keys, Copilot's GitHub token, each of OpenCode's and pi's providers. An OpenCode agent there has the machine's own login of a provider, and this computer's for each it has none of; a change here is there within a minute.
  - **The proxy stays on the remote.** Its daemon keeps the forwarded login as it keeps its own (0600 in `secrets/`, `agentyard_via` in the meta) and swaps it in; the agent holds only the placeholder, at every isolation level. So agents go on while the dialer sleeps.
  - **The request goes the other way from control.** The dialee asks the dialer (`login`, refused on a session the asker dialed), so only the machine you work on hands out logins, and only to hosts it chose to dial. Its harness's own login source answers, with the non-secret facts the harness needs to start signed in (kind, account, plan). Audited (`login_forwarded`), once per login, without the secret.
  - **Never a refresh token:** two machines renewing one login would sign the user out. A login that ends is asked for again before it does; one that doesn't is asked for every 5 minutes and at each link, so a changed key follows.
  - **On the remote**, in a space the source is `creds.Forwarded` alone. In the account's own agentyard each harness's is a `creds.Fallback`: its own login, then `creds.Forwarded`, which gives the copy that's there while the dialer is away. One that ended meanwhile: the app and `status` say whose it is and what agents wait for, and it goes on by itself once linked. The agent's page says it too, and which computer to sign in on again (the harness's own words there, such as Claude's "Please run /login", mean the wrong place); the new one is there within a minute. (OpenCode, with a login per provider: `status` only.)
  - **One consent per machine.** A machine added in the app starts with it on, and its page says so with the way off; `host add` asks (yes unless you say no; without a terminal it stays off unless `--forward-login yes`); `agentyard host forward <h> on|off` and the machine's page change it. One added before this keeps what it had.
  - **Several computers that forward to one machine** (`internal/daemon/lender.go`): for each harness its agents use the login of the first that had one, and stay with it. Another that links in changes nothing, also while the first is away: its copies serve until they end, then agents wait and say whose login it is. All of a harness's logins come from one computer, never mixed. It changes only when a computer's user switches (Machines, Isolation and login, **Use this computer's instead**, or `agentyard host forward <name> switch`), or when the one it was stops forwarding or is removed. Kept in `lenders.json` in the agentyard home. A machine's answer to `machine` says whose each is (`logins_of`).
  - **The copies go** when the last agent of that harness goes, when forwarding is turned off, and when the machine is removed. The dialer says at each link and at each change whether it forwards (`forwards`), so a "no" said while the link was down is acted on at the next one. What a harness keeps open ends with it: the proxy closes a WebSocket within two seconds of its login's going; in a microVM, where smolvm swaps, one that's open goes on until it closes.
  - **An API key kept on this computer** for an agent there: its `api_key` there is `machine:<this computer>`, and the reference itself (`keychain:…`) is in the agent's entry in this computer's mesh.yaml. The remote asks for it the same way, by agent.
  - **An older agentyard there** knows Claude's sign-in only (`any_login` missing in its `machine` answer): the form says to update it in Machines.
  - **Tested** between two daemons in one process, every harness: refused without consent, the link cut, a key changed meanwhile, the remote restarted with the dialer away, an expiry during a session, and the copies gone in each of the three cases.
- **The credential swap proxy for unisolated agents** (`internal/swapproxy`, `internal/driver/host`): smolvm's placeholder swap, on the host, for every harness.
  - **How:** P16's egress proxy, promoted into the daemon on loopback. For the hosts a binding names it terminates TLS with a CA name-constrained to `spec.SwapHosts()` (only the agent's processes trust it, through `NODE_EXTRA_CA_CERTS` and an `SSL_CERT_FILE` bundle, never the system store). It replaces a binding's placeholder in any request header with the secret, re-read from its 0600 file on every request, and splices every other connection through untouched. A placeholder sent to a host its binding doesn't name is refused.
  - **Harness-agnostic:** a binding is id, hosts, secret file and the placeholder's prefix, from the plan's `Credentials`. `creds.Projector.Ensure` fills the files as it does for VM agents: the reused login, a forwarded one, an API key. Claude's are `CLAUDE_CODE_OAUTH_TOKEN` (prefix `sk-ant-oat01-`) and `ANTHROPIC_API_KEY`; another harness adds its own env var and hosts.
  - **When:** an unisolated Claude uses the account's own login when it has one. Otherwise, with a forwarded login or an API key, it holds a placeholder. `auth: login` lets Claude log in itself (in a VM it still falls back to reuse). With no login anywhere and nothing forwarded, the start says so and Claude asks for its own login.
  - **Placeholders stay off the command line,** where another account could see them in `ps`: the launch sources a 0600 env file. The port, CA and placeholders persist in `runtime/swap`, so agents survive a daemon restart.
  - **Tested live on orb** with a real short-lived token forwarded from the Mac:
    - `claude -p` and the interactive agent answered through the proxy;
    - a bad token in the file gave `401 OAuth access token is invalid`, and the same running Claude answered again once the good token was back, with no restart;
    - Claude skipped its login screen (only the theme, security and folder-trust prompts remain).

    Afterwards the token and the test install were removed, and orb's home matched its snapshot.
  - **Seen, not fixed:** right after the first-run folder-trust prompt, Claude exited once (the agent stopped); the next start came up ready.
  - **Borrowed from open-source credential proxies** (nono, agent-vault, agent-sandbox.nix, credproxy; none of them refreshes a subscription login or forwards one between machines, which is why ours stays):
    - **A session token** (nono's `NONO_PROXY_TOKEN`): every CONNECT needs `Proxy-Authorization` with the proxy's 256-bit token (Basic, any user, or Bearer; constant-time; 407 otherwise). It reaches the agent as `HTTPS_PROXY` userinfo, from the 0600 env file. Another account can reach loopback but can't use the proxy, not even as a relay. Live on orb, Claude sent it from the URL, and `curl` without it got 407.
    - **Response scrubbing** (agent-vault): headers and body of a swapped request's response get the placeholder in place of the secret. The stream holds back only a tail that could still become a secret, so SSE isn't delayed. Swapped requests drop `Accept-Encoding`, so the transport decompresses, and a response still encoded is refused rather than passed unscanned.
    - **The trust env** (agent-sandbox.nix, nono): `NODE_USE_ENV_PROXY=1` (Node 24+'s fetch), `NODE_EXTRA_CA_CERTS`, and `SSL_CERT_FILE` / `REQUESTS_CA_BUNDLE` / `CURL_CA_BUNDLE` on a bundle of the daemon's own `SSL_CERT_FILE`, the system roots, then our CA.
    - **Kept ours:** the CA is name-constrained to the swap hosts (theirs aren't), and only a binding's own placeholder is swapped (agent-sandbox.nix overwrites the header whatever was sent).
  - **Per-harness facts for the next adapters** (from agent-sandbox.nix's templates and nono's routes): a credential entry is env var, hosts, header, placeholder prefix.
    - Codex: `OPENAI_API_KEY`, `Authorization: Bearer` to `api.openai.com`, `CODEX_CA_CERTIFICATE` for its CA, `CODEX_HOME`. Run it with `-s danger-full-access`, since it sandboxes itself.
    - Gemini CLI: `GEMINI_API_KEY`, `x-goog-api-key` to `generativelanguage.googleapis.com`, plus `cloudcode-pa` and `oauth2.googleapis.com` for its login. Set `GEMINI_SANDBOX=false`.
    - Copilot CLI: `GITHUB_TOKEN` to `githubcopilot.com` and `github.com`.
    - OpenCode: each provider's key or sign-in from its own store (see OpenCode, decided, above), plus `opencode.ai` and `models.dev`.
    - GitHub: `token {}`; GitLab: `Bearer {}`.
  - **Next: logins made inside the agent** (nono's sandboxed OAuth). The proxy watches the harness's own token endpoint (Claude `platform.claude.com/v1/oauth/token`; Codex `auth.openai.com/oauth/token` and `/api/accounts/deviceauth/token`) and rewrites the access and refresh tokens in the response to placeholders, keeping the real ones. A later refresh request has its placeholder resolved before it goes out. That gives `auth: login` in a VM, and Codex's ChatGPT login, without the agent ever holding a token.
- **The link protocol** (P7, `spikes/07-ssh-link/`; what carries the messages is NATS since, see "NATS carries the messages"): 50 drops of six kinds during 1000 tasks, plus 5 `kill -9`s of the remote daemon, lost and duplicated nothing.
  - **`link --stdio` is a byte pump** into the remote daemon's socket. It writes a leading `\n` so login-shell banners can't corrupt the stream, exits 3 with `link_error` when no daemon runs, and can autostart one. A dropped link never touches a task.
  - **Symmetric sessions:** the dialer says who it is first, and the newest link of a computer (by its id, else its name) replaces its older one. All cards follow, then each one that changes.
  - **Durable messages:** `task`, `cancel`, `reply` and `kill` stay with their sender until they're answered, and what isn't is sent again on each new session. The receiver records what it answered before it answers, and does nothing twice. `progress` and `card` are best effort.
  - **Liveness:** an app-level ping on both ends, judged on bytes received, catches a black hole, a hung daemon or a hung link in about 2.7 s at 1 s × 3. ssh `ServerAlive` alone missed a hung daemon. Reconnect backs off from 100 ms, doubling with jitter.
  - **Size:** check at enqueue against the 16 MiB line cap. Payloads over 1 MB go by reference.
  - **ssh flags:** `-T -o BatchMode=yes -o ControlMaster=no -o ControlPath=none -o ServerAliveInterval=15 -o ServerAliveCountMax=3`, plus an absolute path to the remote `agentyard`. A pty echoes the stream back, and a mux master hangs on redial when its network is black-holed.
  - **Loopback numbers:** connect and hello take 72 ms, a ping round trip 63 µs at p50, and 1000 pipelined acks 14 ms.
- **Built (Phase 4):**
  - **Routing:**
    - **Names:** a bare name is always local, and a remote agent is written `name@host`. A bare name that only exists elsewhere gets a hint. A name is unique on its machine and may repeat on another (0.9.1): every lookup goes by address, a command that takes a name someone typed uses the only agent of that name and never guesses between two, and the link is unchanged, since the names it carries are the far machine's own.
    - **Both ends check:** the receiver needs `hosts: { a: {} }`, `x: { host: a }` (or `x@a: {}` where it has an `x` of its own) and `peers: { x@a: [y] }`. Approval and `land` belong to the owner.
    - **Guardrails across hosts:** hop and the trace's task count travel with the task, and each side uses the larger count.
  - **Ids:** traces are `tr-N` here and `tr-N@a` when made on host a. Each host gives a remote task its own id and keeps `their_task`.
  - **What a host sees:** only the agents named in some `*@thathost` peers entry, plus orchestrators coordinating there. Others show `unknown` (`not_shared`); behind a down link, `unknown` (`link_down`), never dropped. Each card says whom its host lets the agent exchange tasks with, so Peers (and `agentyard list --json`, `allows`) shows a link the other side doesn't allow yet as such, with the lines its mesh.yaml needs, and as not known while the host can't say.
  - **Cancel and kill** propagate without echo. open/shell for `y@b` are accepted only from the side that dialled: b's daemon opens the session on its own Rex server, and the local side prints how to see it (never `rex hosts add`).
  - **Transport:**
    - **Sockets and errors:** `agentyardd-link.sock` (0600), separate from control. Error codes: -32001 busy is the one that's sent again; -32003 unknown host, -32004 refused and -32005 too large are permanent.
    - **Storage:** what waits for a host is in `<home>/bus`; what was answered, in audit.db.
    - **A replaced remote home** (changed host_id) is warned about and re-pinned.
  - **Config:**
    - `hosts:` takes a URL or `{url, agentyard, home, ssh_args, autostart}`, and `{}` means accept-only.
    - The top-level `self:` defaults to the short hostname.
    - A remote project's `path` is optional.
  - **`status`** has a Links table (up/down, since, rtt, outbox, dialed/accepted, last error). ssh exit 127 means agentyard isn't installed there, and 255 is an ssh failure.
  - **`agentyard service install|uninstall|status`:** a launchd agent on macOS (`dev.agentyard.daemon`) or a systemd user unit on Linux (`KillMode=process`, so agents outlive a stop; with a linger hint).
  - **Tested:** two daemons over a private sshd on 127.0.0.1, `TestITMultiHost`. It covers a reply in 2.4 s, an ssh SIGKILL mid-task with the reply after reconnect, a cancel and a kill across hosts, and remote open.
  - **Still needs a real Linux host:** smolvm on KVM, `rex server install` and `rex -S devbox`, linger and `KillUserProcesses`, WAN, NAT and sleep/wake, and FIDO or passphrase keys under BatchMode.
- Later: `agentyard move <agent> --to devbox` via smolvm's arm64 Mac→Linux checkpoint.

---

## 8. Configuration

**Mesh config** (personal): `~/.agentyard/mesh.yaml`

```yaml
version: 1
hosts:
  devbox: ssh://me@devbox

defaults:
  harness: claude
  image: debian:trixie-slim
  lifecycle: on-demand
  idle_timeout: off            # opt-in; only for agents agentyard started for a message and you never touched
  inbound: auto                # auto (default: send unless you're active in the pane, then ask) | ask | queue
  auth: {}                     # empty = reuse host logins; per harness e.g. claude: { api_key: keychain:anthropic }
  egress: [github.com, registry.npmjs.org, proxy.golang.org]
  guardrails: { max_hops: 6, max_tasks_per_trace: 12, max_turns_per_task: 25 }

projects:
  frontend: { path: ~/code/frontend, reads: [backend] }
  backend:  { path: ~/code/backend, lifecycle: resident, check: go test ./... }  # §4 "The combined check"
  infra:    { path: ~/code/infra, approval_required: true }
  trainer:
    path: ~/code/ml
    host: devbox
    inbound: auto
    shell_start: |                 # run in its harness's shell and each tab's (§10 "Start commands")
      source .venv/bin/activate

scratch:                       # agents with no folder that manage no others
  notes: { harness: codex }

orchestrator:
  lead: { coordinates: [frontend, backend, infra, trainer@devbox] }

peers:                         # who may message whom (the orchestrator gets its coordinates list)
  frontend: [backend]
  backend:  [frontend, infra]
  trainer@devbox: [backend]
```

**Agent spec** (checked in, so the whole team gets the same agent): `<project>/.agentyard.yaml`

```yaml
agent:
  harness: claude                  # claude | agy | codex | opencode | copilot | pi
  model: opus
  description: "Go/Postgres API service; owns the OpenAPI schema."   # → agent card
  permissions: skip                # skip (default: the VM, egress allowlist and checkpoints are the boundary) | auto (default with no sandbox) | default | allow: [Bash(go test:*), …]
  session: resume                  # resume | fresh
  land: current                    # current (default; checkpoint + commit SHA in the reply) | branch (agentyard/<task>)
  instructions: |                  # extra system-prompt text for mesh work (CLAUDE.md is still read as usual)
    When another project asks for an API change, update openapi.yaml and reply with the diff.
  mcp:                             # agent-level servers, on top of the repo's own .mcp.json
    postgres: { command: [npx, -y, "@modelcontextprotocol/server-postgres", "postgresql://localhost/dev"] }
    linear:   { url: "https://mcp.linear.app/mcp" }        # remote: needs egress + an OAuth login kept in agent state

toolchain:                         # → template (rebuilt only when this section changes)
  image: debian:trixie-slim
  init: ["apt-get install -y golang postgresql-client neovim"]   # anything a VM tab needs goes here too
  mcp_packages: ["@modelcontextprotocol/server-postgres"]   # preinstalled so start needs no npm egress
  harness_version: 2.1.351          # this one, whatever is newer (left out, latest or stable: the newest that works here)

resources:                         # create-time, not in the template hash
  cpus: 4
  memory: 4096

access:
  egress: [proxy.golang.org, sum.golang.org, mcp.linear.app]
  ports: []                        # host:guest forwards, if the agent runs a dev server

windows:                           # Rex windows besides `agent`; all run in the VM (§2)
  nvim:  [nvim, .]
  shell: {}
  mac:   { host: true }            # opt-in: a shell on the host instead
```

**Spec rules** (settled in Phase 2):
- **What only `mesh.yaml` may set:** `peers`, `auth` and `reads`. A repo spec that sets them is rejected (`peers`, `auth`) or ignored with a warning (`reads`), because each would let a cloned repo grant itself access to other projects or secrets.
- **List keys union across layers.** Defaults, then repo spec, then mesh override, for `egress`, `ports`, `mcp` and `init`. A mesh override can remove entries with `egress_remove: [...]`. It takes out only what a layer put in: the hosts the harness itself needs (`Config.Egress`) and those of `ssh` stay, and `agentyard spec` and the app's agent settings warn that it has no effect on them. `agentyard spec` shows the source of every entry. `agentyard add`, and any later change to a repo's requested `egress` or `mcp`, lists the additions for you to see before the next spawn.
- **Default `permissions: skip`.** An unattended worker must not block at its first prompt. Skipping is rendered together with `disableAutoMode: "disable"` (§2.1).
- **`session: resume`** passes `--continue` only when the agent's state dir already has a conversation.
- **Orchestrators** take the same override keys as projects, minus `reads` and `land`. The app's settings form edits them like a project's, with `coordinates`; no agent may (only the user). `coordinates` may be empty or left out: such an orchestrator manages agentyard and takes on agents later, by a link or a new project the user approves. They use Rex session `mesh` with one window per orchestrator. They mount none of their projects: a microVM boots with at most 11 shared folders, and an orchestrator of many projects would pass that, so it asks their agents instead. It works in `/home/agent`.
- **Scratch agents** (`scratch:`) take an orchestrator's keys but `coordinates`, run on this computer only, and are parsed with the orchestrators (`Mesh.Folderless`). `isolation: none` is refused, as there's no folder to keep them to. The user may make one an orchestrator, or that a scratch agent, in its settings: the entry moves between the two sections with its other keys, and the links others had with it go, since those of an orchestrator are its `coordinates`. No agent can. A mesh.yaml with `scratch:` isn't read by agentyard before 0.11.
- **One add dialog** (`desktop/ui/add`): Project, Scratch and Orchestrator are its first choice, and what was filled in goes along to another. The kinds are told apart by a grey icon, never a colour, which is for state.
- **Start timers are the broker's.** Each harness says how long it may take to SessionStart (`Status.StartTimeout`; 15 s by default, 30 s for opencode). Past that the start is **late**: a warning in its progress (with what its window shows), and it stays `starting`; if it comes up, the start ends ready ("its start was late"). Only at four times that (60 s by default) is it `error` (`start_timeout`).
- **`unknown` carries a reason** (`broker_restart`, `signals_disagree` or `daemon_down`), shown by `list --json`.
- **Toolchain detection** (`add`, `detect`):
  - **What it proposes:** pinned `init` lines for `debian:trixie` (Go, Node and its package manager, Python/uv, Rust, plus Debian packages for Ruby, the JDK, cmake and make), and the run-time egress the toolchain's package fetches need. It reads only the top level of the folder.
  - **Where it writes:** the project's `mesh.yaml` entry, never the repo spec.
  - **When it's skipped:** the repo spec sets `toolchain.init` or `image`, or another layer already installs that toolchain. For a non-trixie image it shows the proposal but doesn't write it.
  - **Re-checking:** `agentyard detect <p> [--apply]` shows the diff. It changes only the lines and hosts it wrote itself.
  - **Build network:** template builds run with the network open. Only agents get an allowlist.
- **Two state rules beyond the §3 table:**
  - while `waiting`, Claude's OSC status says `working` ("1 MCP task still running"), and that counts as agreeing;
  - a hook's `blocked` followed by a newer OSC `working` means `working` (the gap after an approval).

**Broker rules** (settled after slice 2):
- **No start check:** the agent is `idle` from its SessionStart (or its status's first word, for a harness with no start hook). The screen check that held it `starting` until an input box showed, then `blocked` (`start_dialog`), went in December 2026: it misread harnesses whose box it didn't know.
- **Recovery re-delivers as the first prompt.** After a Rex restart or `child_exited`, the cut-off message is passed again as the relaunch's first prompt, with `--continue`. Agents with nothing in flight are relaunched with `--continue` and no prompt.
- **Closing the agent's window is `agentyard stop`.** In-flight tasks then return to the sender as `failed: stopped by user`, and nothing respawns. Slice 3 found how to tell a close from a crash on Rex 1.0.1:
  - **A person closed it:** a `block_closed` with no `child_exited` before it.
  - **A crash:** `child_exited` first (exit code 1 when the VM stops).
  - **Ignore `window_closed`.** Rex.app's close can be undone for 60 s, during which the block keeps running, and `block_closed` arrives when that window expires. It's never a stop, but the app's tab bar follows it: `window_created` and `window_closed` in an agent's session, whoever opened or closed the window, become one `tabs.changed` cue (a verbose progress event, sent over the link for an agent on another machine), and the app lists that agent's tabs again.
  - **What a tab shows, from Rex 1.0.1's block events** (recorded against a private server; fixtures in `internal/driver/rex/testdata/tab-events.jsonl`): `process_changed` (`foreground` {pid, name, argv0, script}, `ancestors`), `progress_report` (OSC 9;4: `state` set, indeterminate, pause, error or remove, `progress` 0–100), `bell` ({}) and `ports_changed` (`status`, `ports` [{port, address, protocol, pid}], `processes` [{pid, name, script…}]; `com.superlogical.terminal.ports` reads the same, `blob_read` the rest when it's truncated). There's no `step_changed` (that's the onboarding namespace's) and no `visual_bell` in 1.0.1. The broker keeps them per tab and says so with one `tabs.state` cue per burst (250 ms, verbose, sent over the link); the app names an unnamed shell tab after the program in front (not the agent's own tab, not one you or an agent named), draws the progress along its bottom, and puts a dot on a tab that rang until you look at it. None is a notification.
  - **`/exit` in the agent pane is also a stop.** It's a `SessionEnd` (`prompt_input_exit`) followed by `child_exited` with code 0.
- **After a Rex restart,** IDs and labels survive, but every block comes back as a plain shell, and no event marks it. The driver detects the restart from the server's `instance_id`. The broker persists that id with each block id, closes the stale shell block and relaunches with `--continue`.
- **Badges** are written to the pty that the agent's own `SessionStart` hook reports (`tty`), which is cleared on every spawn. `pgrep` is the fallback only when no tty is known: with two Claudes in one VM it picked the wrong one.
- **Session labels belong to agentyard.** A duplicate label is an error, never a guess.
- **Instances carry two labels:** `agentyard.template=<hash>` and `agentyard.create=<hash of the create command>`. Either one changing means recreate at the next start.
- **Persistence:** tasks, traces, id counters and block ids live in the audit SQLite database, so a broker restart loses no task and never reuses an id. Audit writes go through a queue, never under the broker's lock.
- **`session: fresh`** applies at spawn only. A running agent keeps its conversation, and agentyard never types `/clear`.
- **Stops and restarts** (e2e):
  - **A stopped agent restarts only for a new task.** That includes a user stop. A stop fails the in-flight tasks back to their senders, and nothing is retried on its own.
  - **A block that vanished while the daemon was down, but Rex wasn't, counts as stopped,** not crashed: you closed its window. Its working task fails ("closed while the agentyard daemon was down"), its replies are held, and the agent waits for the next task.
  - **Agents come back after a reboot** (`internal/broker/comeback.go`). One that ran when the computer went down, or when its Rex server died, is started again as soon as a daemon runs, continuing its conversation; its working task goes on.
    - **What tells a reboot from a closed window** is the Rex server's `instance_id`, recorded with each agent (`under`): a new one means all that ran in the old one has ended. A shutdown in order ends the harness first, so one that ended by itself within 15 s of the daemon counts as running.
    - **What stays stopped:** whatever you stopped (`stop`, `down`, `/exit`, its window or session closed), what `idle_timeout` stopped, and what ended by itself earlier.
    - **Two at a time:** an agent that comes back waits, shown as `starting`, while two others start. One that asks something, or is late past its limit, holds up nobody, and a start you ask for doesn't wait. The same goes for all agents after a Rex restart.
    - **A failed start** is retried as any is, and still comes back if the daemon is restarted meanwhile. One that was under way when the daemon was killed isn't tried again by itself, as it may be what ended it: the agent says so.
    - **Nothing new starts the daemon at login:** it runs once the app is opened, a command or another machine's link starts it, or at login with `agentyard service install`.
  - **A Rex session that disappears is a stop** (you closed it, or its last tab, in Rex.app). So is closing the agent's window. Both stop the VM and fail the in-flight tasks as stopped by user.
  - **A harness that exits idle stops its VM.** Nothing in flight means nothing to recover, and a running VM holds its memory (the user test found one left at 8 GB).
  - **Failures to stop a VM are logged and audited** (`vm_stop_failed`), never swallowed.
  - **The startup sweep** stops a VM that is running while its agent is stopped. It acts only when the `agentyard.agent` label names that agent and `agentyard.create` matches its recorded or planned create args, so other homes' VMs are never touched.
  - **A session left with no windows after a stop is destroyed** (`session_destroyed`). A session emptied by you is still reused by the next start.
  - **Hooks from a stopped agent's old session are ignored.**
- **`reset <project>`** goes through the daemon when one runs. Tasks sent to the agent fail, tasks it sent are cancelled, and replies held for it are dropped, so a fresh agent never receives stale work.
- **Config reload:** the daemon re-reads `mesh.yaml` before each control request and spawn, and every 2 s, and repo specs at most every 2 s.
  - A file that doesn't parse leaves the last good config in use; `status` shows the error.
  - **An added project** gets its agent socket at once.
  - **A removed project** keeps running until stopped, but takes no new tasks and is forgotten once stopped.
  - **Stale** means the running agent's resolved plan differs from the one it started with (template, labels, rendered config, launch argv), or the project was removed.
  - **The spec step at start** says what changed (`model haiku → sonnet, egress +github.com`).
- **Progress events beyond starts:**
  - ops `task` (`task.created`, `held`, `queued`, `checkpoint`, `delivered`, `working`, `replied`, `returned`, `wait_ended`, `cancelled`, `failed`), `state` and `stop`;
  - only start events are final, so these never end a CLI wait;
  - the hub remembers the last 1000 for `agentyard events --since DUR` and `--last N`;
  - an agent filter also matches a task's sender and target.
- **The broker applies `Spawned` when it requests the launch, not when the launch returns.** SessionStart can arrive first. The spawn retry delay applies to every relaunch path.
- **A daemon restart ends any waiting `wait=true` call.** The reply is then typed in instead (§3), and the sender may go idle in between.
- **A Rex session left with no windows is reused** by spawn and `open`. After a Rex restart, the session is recreated if closing its stale block removed it.
- **Hooks are at-least-once.** Replayed hooks are flagged `replayed` and applied idempotently, and order within one guest is kept. The broker stores each agent's pty (`tty` in the SessionStart hook) for badge writes. A SessionStart that was spooled while the broker was down got no brief, so on replay the broker sends the brief as a typed message at the next stable idle.
- **`max_turns_per_task`** counts every main-session prompt while the task is current, and only fails the task. It never sends a key.
- **Disk** (the user test ran the Mac down to 1.3 GB free):
  - **Preflight before any smolvm call:** a build needs max(3 × the largest template, 3 GB) and a create needs 1 GB, on both the home's volume and smolvm's cache volume. It warns when under 5 GB would be left.
  - **When it fails,** the message gives free space, what's needed, the biggest agentyard items and what `clean` would free.
  - **What it costs:** each template is about 0.3 GB, plus a 0.6–0.9 GB smolvm storage seed in `~/Library/Caches/smolvm/vms/_pack-storage-seeds/v2-<sha256 of the .smolmachine>-*`. That cache has a 20 GiB budget, set with `SMOLVM_PACK_CACHE_MAX_BYTES`, and `smolvm pack prune` doesn't touch it. Each VM is about 0.6 GB.
  - **`status`** has a disk line.
  - **Ownership label:** creates add `--label agentyard.home=<id>`, outside the create hash. Follow-up: a same-named VM from another home should never be deleted by spawn's recreate path.
- **Start failures:**
  - **Deterministic ones are not retried:** out of disk space, a spec error, an init step, or the pack. The agent shows `error` (`no_disk_space` or `start_failed`, plus `start_error`). The retry happens once the plan changes, the template appears, space frees up (checked every 15 s), or you run `up`, `open` or `restart`.
  - **Transient ones back off:** 30 s, 1 m, 2 m, then every 5 m.
  - A sender waiting on the start is told why ("backend can't start: out of disk space …").
- **Deferred:** structured `deviations`/`breaking`, and remote peers (Phase 4).

Personal `mesh.yaml` entries can override any spec key per project (e.g. `backend: { path: …, model: sonnet }`), but they don't own the spec. Peers and auth always come from `mesh.yaml`, never from a repo, so a cloned repo can't grant itself access.

### CLI

| Command | Does |
|---|---|
| `agentyard add <path> [--peer P]… [--harness H] [--model M] [--no-detect]` / `remove` | Register a project in the mesh. It detects the toolchain, warns if the folder isn't a git repo, and an already-registered path is a no-op |
| `agentyard peer` / `unpeer <a> <b> [--one-way]` | Let agents message each other (both ways by default), editing `mesh.yaml` with comments kept |
| `agentyard detect <project> [--apply]` | Re-run toolchain detection and show or apply the diff |
| `agentyard open <project>` | Create or attach the project's Rex session (agent + windows) on agentyard's own Rex server, and say how to see it (`agentyard attach`, or the app). It never switches another app; `--no-focus` is accepted for scripts and does nothing |
| `agentyard-gui` (the desktop app) | Add and configure projects, peer them, watch agents and the messages between them, start, stop, restart, live terminals, accept, approve, pause, resume and kill. Each agent's windows are tabs, each a live terminal. Uses the same code as the commands |
| `agentyard attach <project> [--window W \| --shell] [--read-only] [--detach-key K] [--prefix-key K]` | Show the agent's window in this terminal (kitty, Ghostty, iTerm…), as `tmux attach` does (P12), from agentyard's own Rex server (or the one an agent is still followed on). It starts the agent first if it's stopped. Rex keeps the session; `ctrl-\` detaches and leaves it as it was. `--shell` opens a new VM shell window and shows it. While attached, `ctrl-]` then a key switches without detaching: `n`/`p` (or `l`/`h`, `→`/`←`) the agent's next/previous window, `1`–`9` window N, `c` a new shell, `j`/`k` the next/previous running agent, `a` the next one that needs you, `tab` back to where you were, `g` the go-to picker (every agent and window, with a preview), `d` detach; `ctrl-]` twice types it (`--prefix-key none` turns this off). The terminal takes ownership of the block and sets its size; with Rex.app open on the same agent, whichever attached last sets the size. An agent on another host is attached over `ssh -t <host> agentyard attach <name>`; under `rex: vm`, on the VM's own server |
| `agentyard shell <project> [-- cmd]` | Open a tab in the project's session that runs in its VM (as `agent`, in `/workspace`). `--host` opens a host shell instead |
| `agentyard up [projects…]` / `down` | Start resident agents / stop everything (the only bulk stop) |
| `agentyard stop` / `restart <project>` | Stop one agent explicitly / restart it to pick up spec changes |
| `agentyard list` | One line per agent, made for pipes (`fzf`, `jq`, scripts, web tools). See §8.1 |
| `agentyard status` | Agents, states, inboxes, active traces, subscription load. For people; its layout may change. Works with no daemon (exit 0; `daemon_running` in JSON) |
| `agentyard accept` / `defer <task>` | Hand an inbound task to an agent you're driving, or put it back until the agent is idle and nobody has been at its pane for 1 min |
| `agentyard approve` / `deny <task>` | Approval gate |
| `agentyard pause` / `resume` / `kill [trace]` | Emergency stops. **pause** holds every delivery and start-for-a-message (persisted; senders see "paused by you"). **kill** cancels the open tasks, returns waiting calls as cancelled and drops queued deliveries. Agents keep running |
| `agentyard log [-f] [--trace T]` | Audit log: sentences on a terminal, JSON when piped or with `--json` |
| `agentyard rollback <agent> <task> [--yes] [--force]` | Preview the commits and diffstat since the task's checkpoint, then with `--yes` restore it. It refuses while the agent works or the tree is dirty (unless `--force`), keeps what it replaced at `refs/agentyard/undone/<task>`, and prints the undo command |
| `agentyard build [project]` | Build or refresh the template ahead of time |
| `agentyard events [--json] [agents…]` | Stream the daemon's live progress (each start's steps: spec, template, credentials, VM, render, Rex, harness, ready; recovery decisions). `up`, `open`, `restart` and `build` show the same events for their own agents |
| `agentyard spec <project>` | Show the resolved spec and template hash, and what a spawn would run |
| `agentyard clean [--yes] [--seeds] [--json]` | Show, then with `--yes` remove, what this home no longer uses: templates no plan uses, unfinished build dirs and build VMs, and stopped VMs and state of agents not in the mesh. `--seeds` also removes smolvm's storage seeds of removed templates. It never touches a running VM, or another home's or an unlabelled VM |
| `agentyard remove <project> [--purge] [--here]` | Stops the agent, closes the terminals open in its Rex session (only its own; it says which) and that session, and takes its entry out. Another machine's project is removed there and here; `--here` only takes it off this computer's list. `--purge` also deletes its VM, its state (logins, history) and a template nobody else uses, never the project folder. Otherwise it lists what's left for `clean`. An orchestrator's `agentyard_remove_agent` waits for the user when it would close a terminal they opened |
| `agentyard setup [--check]`, `setup --export FILE`, `setup --import FILE [--id backup\|own] [--yes]` | Install what's missing; or save the user's settings in one file, and import such a file after saying what it changes ("Backup and import of the settings", above) |
| `agentyard reset <project>` | Wipe agent state (logins, history) |
| `agentyard report [project] [-m text] [--all] [--no-events]` | A problem as a GitHub issue on stdout, with names and keys taken out; it sends nothing ("Problem reports", below) |
| `agentyard link --stdio` | Daemon-to-daemon link (run over ssh) |
| `agentyard client --stdio [--home DIR]` | What an app that isn't agentyard's own (a phone's, a web app) runs over ssh to show and drive this machine's agents: the client protocol (`internal/clientapi`, `docs/client-protocol.md`) |
| `agentyard git review <project> [--json]` / `git accept <project>` | What the agent changed in the project's `.git` (command-running config keys, hooks), with undo commands / take it as the new baseline (decision 8) |
| `agentyard a2a status [--json]` / `a2a token [--client C]` | The A2A endpoint (§4.3): its address, token source (never the value), clients and limits, and curl lines to try / print a token |

### 8.1 `agentyard list`

`status` is a dashboard for people. `list` is the stable, scriptable view: one record per agent, and every other command takes that record's first field as its argument.

```text
agentyard list [--format table|tsv|json] [--json] [-q] [--state S,…] [--host H] [--kind project|scratch|orchestrator|worker] [--watch]
```

**Output format: there are three, and the default depends on where stdout goes** (the same rule `gh` and `ls` use):

| Format | When | Shape |
|---|---|---|
| `table` | Default when stdout is a terminal | Aligned columns, a header row, colour for state |
| `tsv` | Default when stdout is a pipe or file | Same columns, tab-separated, no header, no colour. Tabs and newlines inside fields become spaces |
| `json` (`--json`) | Asked for explicitly | **JSON Lines**: one agent object per line, no wrapping array |

Why JSON Lines and not one JSON array, and why it isn't the default:
- **Line-oriented means it still works with line tools.** `fzf`, `grep`, `head` and `wc -l` each see one agent per line, even in JSON mode.
- **It streams.** `--watch` (JSON only) prints a fresh line for an agent each time its state changes. A web tool or `jq` can consume that indefinitely, which an array can't do.
- **An array is one step away:** `agentyard list --json | jq -s .`.
- **TSV stays the piped default** because the main use, picking an agent in `fzf` and passing it to `open`/`stop`/`log`, needs only `cut -f1`, with no `jq` installed.

**Columns** (`table` and `tsv`, in this fixed order; new columns are only ever appended):

| # | Column | Example |
|---|---|---|
| 1 | `address` | `backend`, `trainer@devbox`, `lead` |
| 2 | `kind` | `project` / `scratch` / `orchestrator` / `worker` |
| 3 | `state` | `stopped` / `building` / `starting` / `idle` / `waiting` / `working` / `blocked` / `error` / `unknown` |
| 4 | `host` | `local`, `devbox` |
| 5 | `harness` | `claude`, `agy` |
| 6 | `inbox` | Messages waiting (queued + awaiting `accept`/`approve`), e.g. `2` |
| 7 | `path` | `~/code/backend` |
| 8 | `description` | From the spec, as on the agent card |
| 9 | `peers` | Who it may message, comma-separated (JSON: an array, never null) |

**JSON fields** are a superset of the agent card (§4.1). Fields are only ever added. Absent values are `null`, never omitted.

```json
{"address":"backend","name":"backend","host":null,"kind":"project","state":"idle","stale":false,"harness":"claude","model":"opus","lifecycle":"resident","inbound":"ask","approval_required":false,"inbox":{"queued":1,"awaiting_accept":0,"awaiting_approval":0},"task":null,"trace":null,"path":"~/code/backend","rex_session":"backend","description":"Go/Postgres API service; owns the OpenAPI schema.","updated_at":"2026-12-17T10:04:11Z"}
```

Behaviour:
- **Shows the whole mesh, with no peer filtering.** You own the mesh. ACL filtering applies to agents calling `a2a_list_peers`, not to you on the host.
- **Works without the daemon.** The registry is config (§4.1), so `list` reads `mesh.yaml` and the specs, and takes each agent's state from one `smolvm machine ls` call: `stopped` with no VM or a stopped one, `unknown` (`daemon_down`) with a running VM. An empty list on a terminal prints a hint to stderr. Remote agents whose link is down are also `unknown`, not dropped.
- **Sorted** by address, local agents first. The order is stable, so `diff` between runs is meaningful.
- **`-q`** prints addresses only, one per line. **`--state idle,blocked`**, `--host` and `--kind` filter in every format.
- **Exit code** is `0` for an empty list. A non-zero exit means `list` itself failed (e.g. bad config), never "no matches".

Examples:

```sh
# Pick an agent and open its Rex session
agentyard open "$(agentyard list | fzf --delimiter '\t' --with-nth 1,3,8 | cut -f1)"

# Anything stuck at a permission prompt or dialog?
agentyard list -q --state blocked

# Feed a web dashboard a live stream of agent state
agentyard list --json --watch | websocat -s 8787
```

---

## 9. Safety notes

- **Your own git in a project folder is watched, not protected** (decision 8). Don't run git there while `status` shows a `.git` warning.

- **The A2A endpoint (§4.3)** is off by default.
  - **Where it listens:** loopback only, refused otherwise unless `allow_remote`. A `Host` check stops DNS rebinding.
  - **Tokens:** every call needs a bearer token, compared in constant time and never logged. Bad tokens are audited (`a2a_refused`) and rate-limited.
  - **Limits:** each client gets the request rate, body size, open streams and open tasks of `a2a.limits`.
  - **Browsers:** there's no CORS unless `a2a.cors` lists the origin, and other browser origins are refused.
  - **What it doesn't stop:** an outside task is still prompt injection into an agent. The client's `peers`, `approval_required`, `inbound: ask` and checkpoints are the defences.

- **Checkpoints are git-based.** Project folders are host mounts, so VM checkpoints don't capture them. VM checkpoints only cover the VM's own environment.
- **Git worktrees break inside VMs:** a worktree's `.git` file points to an absolute host path. When two agents need the same repo, use separate clones, or mount the main `.git` at the identical path.
- **Prompt injection crosses projects.** A peer's message reaches the target as if you'd typed it, and agents inside VMs may run with permissions skipped. ACLs, `ask` for human-attached panes, `approval_required`, egress limits and checkpoints are the defences. Keep them on by default.
- Rex resume snapshots are plaintext (`0600`). Don't put secrets in harness command lines.

---

## 10. Roadmap

agentyard is mostly glue between Rex, smolvm and the harness, so most of the risk is in how those three behave, not in agentyard's own logic. The roadmap follows from that:
1. **Proofs of concept** test each seam alone, in a small throwaway project.
2. **A walking skeleton** joins them, to find what breaks only when the pieces meet.
3. **Only then does the real Go project start**, built against behaviour we've seen rather than behaviour we assumed.

### How a PoC is run

> The spike folders were removed from the tree once their findings were here. `git show 7742a4c:spikes/README.md` lists them, and `git checkout 7742a4c -- spikes/NN-name` brings one back; the `spikes/…` paths below are as they were then.

- **One folder each:** `spikes/NN-name/`, with a `README.md` covering the question, the steps to reproduce, what happened and the decision.
- **The smallest tool that answers the question.** Use shell scripts and hand-typed commands first. Write Go only for code that is protocol, used again by later PoCs and the skeleton: the socket framing and the MCP shim.
- **Timeboxed to about 1–2 days.** If time runs out, write down what's known and take the fallback.
- **Each one ends by editing this plan**, either confirming the design or changing it. A PoC that neither confirms nor changes a line of PLAN.md wasn't worth running.
- **Spike code is never imported into the real project.** It is rewritten, with the README as the spec, so throwaway hacks don't become foundations.

### Phase 0: Proofs of concept (install smolvm + Rex on this Mac)

> **Status (2026-12-17):** P1–P6 are done, on smolvm 1.41.4, Rex 1.0.1 and Claude Code 2.1.351. Their findings are folded into §2.1, §3, §4, §5 and §6, with evidence and repro steps in `spikes/*/README.md`. P7 (the ssh link) is done as far as one Mac allows. P8 (Rex server inside the VM) was added after Phase 2 and is done from the CLI side: attaching Rex.app to a VM's server is the one check left, by hand (`spikes/08-rex-in-vm/README.md`, "Try it in Rex.app"). The gate is complete: open decisions 1, 2, 3, 5 and 6 are settled, and 4 waits for Phase 3.

```text
P1 agent in a pane ──┬──▶ P2 typing into an agent
                     └──▶ P3 hooks over the socket ──▶ P4 MCP bridge
P5 templates & state      needs only smolvm, so it can run alongside P1–P4
P6 auth & egress          alongside, once P5 has a base image
P7 ssh link               deferred until just before Phase 4
```

#### P1: Agent in a pane
- **Question:** does Claude Code inside `smolvm machine exec -it`, inside a Rex window, work well enough for all-day use?
- **Build:** one VM with a project folder mounted at `/workspace` and `claude` installed by hand, plus a Rex session whose `agent` window runs it.
- **Check:**
  - pty, resize, colours, paste and scrolling
  - `claude "<prompt>"` and `claude --resume <id> "<prompt>"` start interactive sessions with that first prompt
  - whether Rex resume after a restart brings the agent window back
  - what the pane shows when the VM stops underneath it
- **Done when:** a real coding session in it feels no different from Claude on the host.
- **If it fails:** add the `agentyard agent` wrapper (§5) to own the pty and reconnects. If `exec -it` itself is the problem, reach the VM another way, such as its console or ssh.

#### P2: Typing into an agent (the highest risk)
- **Question:** can a program safely put a message into a running Claude prompt, and know when it's safe to?
- **Build:** a script, `deliver.sh <session> <message>`, that applies the §3 guards using `rex send --submit`, `rex capture` and `rex events --json`.
- **Check:**
  - multi-line and large pastes, including where Claude starts collapsing pasted text
  - sends while the agent is working, at a permission prompt, in a dialog, or with a `/` menu open
  - reading "input box empty" from `rex capture`
  - which Rex events show pane focus and keystrokes, which gives us "human active"
  - whether an outside program can set Rex program status or badges
- **Done when:** 100 scripted sends across those states cause no corrupted prompt and no input into a dialog, and §3 has a definition of "human active" based on what Rex actually exposes.
- **Decides:** open decision 2 (the default `inbound`).
- **If it fails:** if idle can't be read reliably from Rex, use hook state from P3 alone. If typing can't be detected, make `inbound: queue` the default whenever the pane is focused.

#### P3: Hooks over the socket
- **Question:** can hooks inside the VM reach a host process over a bridged socket, with the socket path as identity, quickly enough to drive delivery?
- **Build:**
  - a host Unix socket bridged in with `--mount-socket`, and a small Go listener on the host that logs what arrives
  - Claude hooks (`SessionStart`, `UserPromptSubmit`, `Stop`, `Notification`) that call a static `linux/arm64` relay binary, which writes one JSON line to `/run/agentyard.sock`
- **Check:**
  - hook latency
  - which hook marks `blocked` (a permission prompt or a question) as distinct from `idle`
  - that `SessionStart` output reaches Claude's context, which is how the peer brief in §4.1 works
  - that the socket survives a VM restart
  - that with two VMs on two sockets, the host can tell them apart
- **Done when:** the host prints a correct live state timeline (`starting → idle → working → blocked → idle`) for two VMs at once.
- **If it fails:** use vsock, or a forwarded port with a token per agent, and revise the identity argument in §4.1.

#### P4: MCP bridge
- **Question:** can a stateless stdio MCP shim in the VM forward tool calls to the host, and how long can a call block?
- **Build:** a Go MCP server, using the official SDK, exposing `a2a_ping` and `a2a_wait(seconds)`. It forwards calls over the P3 socket to a stub on the host.
- **Check:**
  - Claude Code's MCP tool timeout, and whether it can be configured
  - whether progress notifications keep a long call alive
  - behaviour when the host side is down or restarts mid-call
  - that a shim restart loses nothing
- **Done when:** a 10-minute `a2a_wait` succeeds, or the real limit is known and written into §4.2.
- **Decides:** whether `wait=true` can be the default for scenario 1.
- **If it fails:** delegation is async-only, and replies arrive by P2 delivery.

#### P5: Templates & agent state
- **Question:** does the template → instance → state split in §2.1 work in smolvm, and how fast is a cold spawn?
- **Build:** a Smolfile whose `init` installs claude and go, then `pack create --from-vm`, then `machine create --from` with runtime flags (mounts, `--mount-socket`, egress), with `CLAUDE_CONFIG_DIR` on a host-mounted state dir.
- **Check:**
  - spawn time when the template exists, and build time when it doesn't
  - that login, history and `--resume` survive deleting and recreating the instance
  - file locking and permissions on virtio-fs
  - that the packed template holds no secrets, by inspecting it
- **Done when:** after deleting the instance and recreating it from the template, `claude --resume` continues the old conversation, still logged in, and §2.1 has real spawn timings.
- **If it fails:** keep instances long-lived and recreate them only on a template change, or keep state on the VM disk and back it up.

#### P6: Auth & egress
- **Question:** can each harness reuse the host's login inside a VM without logging either side out, and which hosts does it really contact?
- **Check, per harness** (Claude first, then pi, opencode, codex, copilot, agy as they're installed):
  - where it keeps its login on macOS, and where it expects one on Linux
  - projection (a): only the access token (e.g. `CLAUDE_CODE_OAUTH_TOKEN`), and its lifetime, i.e. how often an agent would need a fresh one
  - projection (c): a full credential copy. Do host and VM logins survive both refreshing?
  - whether `--credential` substitution works for its traffic, and whether smolvm can update the substituted value without a restart
  - `api_key` mode via `--credential`
  - the hosts it contacts, found by logging denied egress
- **Done when:** each harness adapter has a chosen projection, with evidence that neither side gets logged out, and §6 has real egress hosts.

#### P7: SSH link (just before Phase 4)
- **Question:** does framed JSON-RPC over `ssh <host> agentyard link --stdio` hold up, and do smolvm on Linux/KVM and remote Rex (`rex -S`) behave like the Mac setup?
- **Done when:** messages survive a dropped connection with nothing lost or duplicated.

#### P8: Rex server inside the VM (added after Phase 2)
- **Question:** can a project's Rex session live on a Rex server inside its VM, so that every tab, including Rex's own "new tab", opens in Linux?
- **Check:**
  - whether a Linux arm64 Rex runs in the template, and its size;
  - how the host reaches it (a smolvm `--mount-socket` or port forward), and whether Rex.app attaches to it as a remote host without extra steps for you;
  - what `rex events`, `send`, `capture` and OSC 7501 status look like through it;
  - what happens to the session across a VM stop and start, and a daemon restart;
  - whether the in-VM server can be kept from reaching the host's Rex server.
- **Done when:** in a session opened by `agentyard open`, a tab you open by hand reports Linux and `/workspace`, and the agent block behaves as in Phase 2 (delivery, badges, close-is-stop, recovery).
- **Fallback:** the daemon replaces blocks it didn't open with VM shells (§5).

#### P13: layered templates (done, [spikes/13-layers](spikes/13-layers/))
- **Question:** can a template be built as L1 (image + base packages + harness) and then L2 (the toolchain), each cached, so Claude is installed and stored once?
- **Packs:** yes for time, no for disk.
  - A toolchain built `--from` a cached L1 pack takes 13–24 s instead of 75 s.
  - Each pack holds L1 again (L2 go 304 MB vs flat 303 MB). The first VM from each pack unpacks an 800–860 MB seed.
  - Agents of one template already share it: a second VM costs 0 MB.
- **Checkpoint store:** it shares disk across layers (L1 + go + node: 783 MB vs ~2.2 GB of seeds). But a restore refuses the things that make an agent its own: its user, egress allowlist, credentials, agentyard.sock, cpus and memory, and new mounts. So checkpoints can't be agent bases in smolvm 1.41.4.
- **Superseded by P14:** layers are shared read-only folders, not packs. Built: see §2.1 "Tool layers".

#### P14: backends and cached starts (done, [spikes/14-backends](spikes/14-backends/))
- A cached agent starts in 0.5 s on smolvm (tessera's real up: 0.63 s to idle). The minute-long waits are template builds, never starts.
- Harness and toolchains mounted read-only from host folders run at the same speed as on the VM's disk, and each is stored once.
- OrbStack: faster, shares layers, but one kernel for every agent. Apple `container`: flattens images like smolvm, with no egress or credential support. Keep smolvm.

#### P15: a browser pane with CEF (built on macOS arm64, Windows and Linux; released as experimental in 0.10.0; a Windows touchpad's gestures, an Intel Mac and a real GPU under Linux are still to be tried)
- **Question:** can agentyard show Chromium pages in its own window, from plain Go, with the engine downloaded and updated apart from releases?
- **Shape that works:** an engine program of ours (Go, `CGO_ENABLED=0`, 5 MB) loads CEF through purego and runs apart from the app. The app shows its pages in a `ui.NativeView`. Struct offsets come from CEF's C headers through clang (`-fdump-record-layouts`), so one generator serves every platform.
- **Versions:** built for CEF's stable API 14600, the same program ran on 156.0.34 and 156.0.35 with the interface's hash as published. Minimal builds: 105 MB to download on macOS arm64, 342 MB unpacked.
- **Sandbox:** on in the GPU, network, storage and page processes (`sandbox_check`), which can't read the home folder. The helper must start `libcef_sandbox.dylib` before it loads CEF.
- **Pictures:** CEF paints into an IOSurface that it takes back when `on_accelerated_paint` returns. Copy it with Metal (2–4 ms, 6 at worst) into one of three of ours, pass each once as a Mach port, then a small message per frame (0.3 ms to the app). `CALayerHost` was tried first: private, and blank in a covered window.
- **Measured:** 60 frames a second at 3200×2000 pixels with no frame over 25 ms; the first page 0.5 s after the engine starts. Memory (`phys_footprint`): empty 156 MB, 1 page 477, 5 pages 945, 15 pages 2.4 GB, 30 pages 5.2 GB (hidden pages keep theirs); closing back to 5 gives 1.2 GB. So only a few pages stay loaded; the others are closed and load again when chosen.
- **Trimming memory:** freeing hidden pages' pictures saves about 90 MB of 5 pages. No spare page process, one process per site, no site isolation, a graphics limit and the low-end mode each changed 5 pages by a few percent, within what runs differ by: not worth less isolation. What counts is how many pages are loaded: of the same 5, only the shown one loaded is 350 MB, against 1000. macOS's own web view, visible, with the same pages: 360 MB for 1 (CEF 500–540), about 490 for 5 (CEF 950–1050).
  - **So:** the page shown stays loaded, and the two used last for a few minutes; one that plays sound or has a half-filled form isn't unloaded. The engine starts with the first page and ends when no browser pane is open: 0 MB.
- **Works:** typing, clicks, wheel scrolling, the page's own drop-downs, our UI over the page, rounded corners, resizing as the sidebar moves. Killing the engine leaves the app running. Google's and GitHub's sign-in pages load; nobody signed in, so Google may still refuse at the next step.
- **For agents:** CEF speaks the Chrome DevTools protocol. Tried by hand on an off-screen page: the accessibility tree, typing, a click, a screenshot, phone size, network events, and a separate cookie store (`Target.createBrowserContext`). chrome-devtools-mcp (`--browser-url`, `--ws-endpoint`) and agent-browser (`--cdp`) connect to such a browser; neither was run yet.
  - The debugging port has no password and reaches every page, the user's too. So no open port: the daemon relays (`send_dev_tools_message` per page), to the agent's own pages only, kept apart from the user's sign-ins and held to its allowed hosts.
  - Such tools are a thin driver on a whole Chrome. Chrome 159 with no window, the same pages: 310–340 MB for 1, 720–760 for 5.
  - A page opened over the protocol must be closed too, or the engine doesn't quit.
- **Must do:**
  - `--use-mock-keychain`, or macOS may ask about "Chromium Safe Storage" (API 15600 has `keychain_service_name`).
  - Close every page, then `cef_shutdown`, before exit.
  - Call `NSApplication`'s `sendEvent:` by its class: AppKit swaps the object's class, and purego's `SendSuper` then recurses.
  - An idle engine still contacts Google's update servers; the four usual switches didn't stop it.
- **Off-screen pages lack** pinch zoom and swipe to go back; input methods, drag and drop, context menus, file dialogs, downloads, permissions and VoiceOver are ours to connect.
- **Built** (`desktop/browser`, `desktop/ui/browser`, `internal/browseproxy`, `internal/daemon/browse.go`): the pane with its list of tabs, search and folders; the engine installed on first use and kept at the newest that passes its check; agents' four tools.
  - **Agents' pages:** a request context of their own in memory, with a fixed proxy that the daemon runs per agent (`<-loopback>` in the bypass list, or localhost would go around it; WebRTC without UDP outside it). The proxy decides by the sandbox's allowed hosts and looks at the address as it connects; localhost is the agent's machine, through its sandbox's relay or a port forward. No debugging port: the engine takes a short list of DevTools calls, for agents' pages alone, since `Target`, `Browser` and `Storage` reach the user's.
  - **History:** pages the user opened are kept in the browser's folder (`history.json`, at most 5000, never an agent's) and suggested under the address as it's typed, best by visits and how recent they are. **⋯ › Clear the history…** clears that; Chromium's profile keeps a record of its own (`History`), which CEF has no way to clear.
  - **A profile of its own (asked for 2026-12-30):** agents' browsers share one profile, unless the user switches on **A browser profile of its own** in an agent's settings (Access), or as it's added. For throwaway agents. It's the app's to keep (`own-browser` in `prefs.json`, by agent), as the browser runs on the app's computer: no key of `mesh.yaml`, and no tool sets it. Each is `profile/own-<random id>`, a request context on the disk with an ad blocker of its own (extensions keep settings per profile) and a history of its own (`history-<id>.json`). Switched off it's kept; removing the agent drops the id at once, so that another of the same name begins with nothing, and its folder goes as soon as Chromium ends, which has it open. A backup carries the choice, never what's in it. CEF takes a profile as in memory alone unless its path is under the root's real one (`/private/var`, not `/var`).
  - **Checked for real:** an agent without isolation, one in a microVM, one on another machine over ssh, two at once, and hostile pages (alerts without end, endless scripts, 60,000 buttons, tabs without end, `file:` and `chrome:` addresses).
  - **Learned:** Chromium ignores clicks before a page's first paint, and an unseen page never paints: an agent's pages stay awake at 15 frames a second and scale 1 for 20 s after a call. A line longer than the app reads made the engine wait for good: results are limited at both ends. Chromium hides why a proxy refused, so the daemon adds it. Failed requests are only in DevTools' `Log`, not in CEF's console messages. A covered window's first screenshot is a frame old.
  - **Ads:** Chromium 156 no longer runs uBlock Origin (Manifest V2), but runs uBlock Origin Lite in our windowless pages, given by `--load-extension` with `DisableLoadExtensionCommandLineSwitch` off. It's a tool like Chromium (`setup.AdBlocker`): downloaded when the user turns it on (it's GPL, agentyard MIT), newer ones tried first on a page with an ad that must be stopped (`--ads`). A `key` put into its manifest gives every version the same ID, so its settings stay. A site is left alone without a new start: a hidden page of the extension's sends its worker `setFilteringModeDetails`, and pages wait for the first answer (0.3 s), or the first ones would have their ads. Agents' pages, in contexts of their own, aren't filtered. One process more.
  - **Keys on a Mac:** ⌘T, ⌘W and ⌘L stay agentyard's while a page is on screen; a page's have ⌥.
  - **Even scrolling:** pages are painted by the GPU, but Chromium's own timer drifts against the screen: where the two cross, up to 46 of 240 refreshes showed nothing new or a double step. `SetWindowlessFrameRate` begins that timer anew, so the view's display link tells the engine of a refresh every 30 (`tick`, with the screen's rate): 0 of 240 are uneven on a light page, 4–8 on a heavy one. At every refresh would be worse (25–42).
  - **Not with external begin frames:** they pace as evenly, but `requestAnimationFrame` then runs at 30–32 a second on any page, and Google Maps got 68 pictures in 300 refreshes while it zoomed; with Chromium's timer 300. They made a size's picture come sooner, though (13 ms, now 27).
  - `CHECK_PART=pace bin/browser-check …` measures scrolling, `CHECK_URL` any page's, `CHECK_MOVE` dragging and zooming on a map. Pages that nobody sees paint 15 times a second.
  - **A dragged edge** (the window's, or the tab list's) waits up to 60 ms for the page's picture in the new size, so both change at one refresh; three waits in vain and the page follows instead. Before, it was 3–4 refreshes behind. Chromium's timer runs at 240 during the drag. `CHECK_DRAG=<page>` measures it: 0 px off at every step, about 40 ms a step (28 with external begin frames, on battery). Chromium first paints the old size once more; asking for pictures, higher rates and `deadline-to-synchronize-surfaces` changed nothing.
  - **Pinch:** CEF has no way in for a trackpad's pinch. DevTools' own (`Input.synthesizePinchGesture`) only turns the wheel with Control, as CEF doesn't pass on what Chromium does when a page ignores that; `Emulation.setPageScaleFactor` zooms from the corner. So the page gets the wheel with Control first, as in Chrome (maps zoom by themselves), and if it does nothing, two touch points spread around the pointer. `watch.js` says which, keeps the touches from the page's scripts, and finds an angle where fingers may pinch (`touch-action`). Chromium counts from 30 points after the fingers land, wants 125 between them, stops at 3 times, and the first finger has to be on the page.
  - **Swipe:** back or forward when the page, asked at the first sideways turn, has nothing to scroll that way, wants no swipe kept from it (`overscroll-behavior`), and doesn't take the event. 100 points; the system's own setting decides whether two or three fingers do it.
  - The checks draw nothing while the Mac's display sleeps: pages stay at the size they're made with.
  - **Input is stamped with the present:** CEF takes the time of a click or key from `[NSApp currentEvent]`, in the engine a leftover that may be minutes old. Chromium ends a page (`brk` in the renderer) that such a click changes without loading another, as YouTube does. `now` in `browser/engine/objc_darwin.go`; the check asks a page how old its events are. The crash itself was seen twice by hand and never by script; its reports hold the old time.
  - **Beside a slide** (the sidebar's) the page is laid out once, not at each step: `Page.Slide` says it before, so a page that gets wider is ready for it.
  - **Memory:** two agents with 8 pages of real sites took 973 MB; at scale 1 and 3 pages kept each, 625, and 450 after a rest.
  - **Not there:** camera, microphone, location, notifications; `mailto:` and other schemes; dragging out of a page; pinch zoom; spelling suggestions; VoiceOver; frames within a page for agents, and their uploads and downloads. A page put away loses its history and scroll position. An engine that passes its check and then fails in use doesn't fall back by itself. Cookies are protected by file permissions alone (mock keychain).
- **Not tried:** copy and paste (it would replace the user's clipboard), Intel Macs, displays over 60 Hz, video calls, a signed app.
- **Windows** (built; tried on one laptop: Windows 11, Intel Iris Xe, its screen asleep all along):
  - **Shape:** Chromium's sandbox needs a program of CEF's own, `bootstrap.exe`, which loads the DLL of its own name beside it and calls its `RunWinMain`. So the engine is a DLL there: Go's `c-shared` with Zig 0.17 as the C compiler, 3.4 MB, for this one library; the rest stays without cgo. `browsercheck.Start` puts a copy of both into the version's folder, named by what's in the DLL, so an app that's updated leaves alone what an earlier one still runs.
  - **A helper may load no DLL from Go's threads** while packages are initialised: with `net` or `x/sys/windows` in the engine no page comes up (`TestNoNet`).
  - **Pictures** are D3D11 textures shared between the processes and drawn by MyGo with the rest of the window, so no `NativeView`. The engine is told the window's GPU (`use-adapter-luid`), as one can't open another's.
  - **Install:** 143 MB to download, 434 unpacked, 16 s to unpack and install on the laptop; its check takes 1.8 s the first time and 0.5–0.7 after. A `libcef.dll` that was cut off is refused with a reason ("not a valid Win32 application").
  - **Checked:** the parts `links`, `text`, `rest`, `gestures` and `system` (a mouse's notch, letters of other layouts, AltGr, emoji, a dropped file, five display scales) pass, `links`, `rest` and `system` also after the last changes. The first page comes after 0.45–0.8 s (Mac 0.5). No helper ran with `no-sandbox`.
  - **Learned:** CEF counts a touchpad's wheel on Windows as a mouse's, in notches of 120, each of the user's lines or characters, whatever its flag for pixels says, and drops what's less than a point (`GetUiWheelEventOffset`), so `notches` works out the turn for the points and keeps the rest; `KeyboardEvent.code` comes from the scan code; `SetChromeColorScheme` does nothing for off-screen pages, so the dark look is DevTools' `Emulation.setEmulatedMedia` with `force-dark-mode` for frames of other sites; `DwmFlush` waits until something changes, so refreshes come from `IDXGIOutput::WaitForVBlank`, which returns at once while the screen sleeps. Chromium also drops input on a page that has nothing to paint, ever.
  - **Without a GPU** Windows draws on the CPU (Microsoft Basic Render), and shared textures ended Chromium's GPU process again and again until it gave up ("GPU process isn't usable. Goodbye."), in about one run of three. The engine asks the device it opened what draws it, and gives pages as pixels there: 8 rounds of the checks on 2 of GitHub's machines without an end.
  - **Measured** (2026-12-29, a laptop with Intel Iris Xe, twice): all parts pass. A scroll of a page of GitHub: of 229 refreshes 45 had no new picture and 40 two steps. Google Maps: 277 pictures in 300 refreshes of a drag, 297 in 301 of a zoom. A dragged edge: the page's picture is off by 1 px in the middle, 59 at most. `.github/workflows/browser.yml` runs the parts and the four sites without a GPU.
  - **Not tried:** the installed app with its update, and a real touchpad; NVIDIA and AMD.
- **Linux** (built; tried in one VM, Ubuntu 26.04 on arm64, under GNOME 50, sway and plain X11; x86-64 on GitHub's machines, Ubuntu 24.04 under sway; no real computer yet):
  - **Shape:** the engine is a Go program without cgo, as on macOS. Chromium starts its helpers from the same file, and forks them, which Go's runtime doesn't survive: so its entry is a few lines of assembly (`-ldflags -E=main.start`) that give a helper to Chromium before Go starts. Without that flag it says so and ends.
  - **Install:** CEF's archive is 320 MB (arm64) or 260 (amd64), and its library 2.5 GB, nearly all of it for debuggers. Unpacking leaves that out: 280 MB, 450 in all. Libraries that the computer lacks are named, with the package manager's command.
  - **Sandbox:** user namespaces and seccomp, never `no-sandbox`. Where the system forbids them (Ubuntu's AppArmor since 23.10, `user.max_user_namespaces=0`, root) no page is shown, and nothing downloaded: the pane says what an administrator can run. CEF is for glibc only, as the app is, so neither runs on Alpine.
  - **Pictures** go through shared memory, or stay in the GPU as DMA-BUFs that MyGo imports. The app says which layouts its GPU takes, the engine tries a hidden page first, and either side falls back to memory by itself. NVIDIA's driver, and two GPUs in one computer, are where that may matter.
  - **Chromium's own windows** (the developer tools) go to the X server, Xwayland on Wayland: as a Wayland program it takes the scale from a page's window, of which there's none. Without an X server pages work and developer tools don't.
  - **Checked:** all parts of the check under GNOME, sway and X11, with the app drawing on the CPU and through Vulkan; a missing or cut-off library, a full disk, a tiny or closed `/dev/shm`, no display, the engine killed again and again; two agents at once with their proxies, WebRTC too; the packaged app from its AppImage: install, pages, restart, quit, with nothing left running. GNOME's Pinyin, dead keys and a German layout.
  - **Learned:** a page that's closed while Chromium tells of its title ends Chromium, so a new version's check could fail by chance, on any system. MyGo never told the input method on Wayland that a window has the keyboard again, so after another window there were no dead keys. A page heard that the pointer left in the middle of a drag (Windows too). A page's workers never ran: `watch.js` needs frames from other sites to wait until it's there, which has every worker wait too, and a filter for frames only meant that nothing heard of the workers to let them go. Google Maps' missing buttons showed it, after all the engine's own checks had passed; `/workers` is one now. Chromium finds no mouse without a window of its own, and pages had no hover styles, so its settings say there's one. A compositor without an input method (sway) leaves dead keys to GTK, whose Wayland input ignores them: `GTK_IM_MODULE=gtk-im-context-simple` helps, in every GTK app.
  - **Without a GPU** Chromium draws on the CPU and has no WebGL, as Chrome. Google Maps then draws its map without it: a drag is as smooth, a zoom gets 100 to 120 pictures in 300 refreshes, on a Mac without WebGL too.
  - **Measured** in the VM, where Chromium draws on the CPU and the app on the CPU or through the Mac's GPU (Venus): of 229 refreshes of a scroll, 2 to 13 had no new picture under sway on the GPU for a page of GitHub and Google News, 23 for YouTube; 2 to 47 on the CPU, and up to 76 under GNOME. Google Maps gets 267 to 303 pictures for a drag of 300 steps. A dragged window edge: the picture never jumps (0 px), and the page is 7 to 21 px late, a strip in the page's own colour. Of a real GPU this says little.
  - **On x86-64** (2026-12-29, `.github/workflows/browser.yml`; no GPU, 4 cores): the browser's checks, installed as the app does, with Ubuntu's AppArmor rule on: it's refused, and the command that the pane shows allows it. GitHub, YouTube's search and Google News scroll with 0 to 7 of 229 refreshes without a new picture; Google Maps gets 293 pictures for a drag of 300 steps, and its zoom is as slow as in the VM. YouTube asks robots to sign in before a video. **Learned:** a crashed page stood still for over a minute, since systemd-coredump read its memory first: the engine asks for no dumps (`noDumps`).
  - **Not tried:** Intel, AMD and NVIDIA; a real x86-64 computer; a real touchpad's pinch and swipe, a file dragged from a file manager (from another GTK program it arrives); `make browser-check FRAMEWORK=…/Chromium` runs the checks there.

#### Gate: review the plan
After P1–P6:
- Fold the findings into §2–§6.
- Settle open decisions 1 and 2.
- Cut anything the PoCs showed isn't needed, such as the pane wrapper.

The design isn't frozen until this is done.

### Phase 1: Walking skeleton

> **Status (2026-12-17): done.** 5 of 5 runs passed with haiku, without touching backend's pane. The runs covered the background-task path and a human typing in frontend when the reply arrived. Integration surprises are folded into §2.1, §3, §4, §5 and §8.1; evidence is in `skeleton/README.md`.
**Goal:** scenario 1 working end to end, ugly, by joining the PoCs. It surfaces problems that only appear when the pieces meet, such as delivery racing hook state or a reply landing while you're typing, before we commit to an architecture.
- Two hand-made VMs, `frontend` and `backend`, built as in P5, with the P3 hooks and the P4 shim offering just `a2a_send_task` and `a2a_reply`.
- A single-file broker with an in-memory inbox and no ACL, config files or audit. Delivery is P2's script.
- Config is hard-coded, and starting things by hand is fine.
- **Done when:** frontend asks backend for an API change, backend makes it and replies, and frontend carries on. This must work three times in a row without touching backend's pane.
- **Output:** a list of integration surprises, folded into this plan, which also settles open decision 3. The skeleton code is thrown away, like the spikes.

### Phase 2: Core (the real Go project)
Rebuilt from the PoC READMEs and skeleton notes, not copied from spike code. The build order goes from the parts that are testable without VMs to the parts that need them:
- [x] Go module: one `agentyard` binary (host CLI + daemon, plus `guest` subcommands cross-compiled for `linux/arm64`).
- [x] Mesh and project config, the spec resolver (repo spec, then mesh overrides, then defaults), `add`, `list` and `spec`. All of this is unit-testable with no VMs. Slice 1 also includes the state machine (`internal/state`) and wire framing (`internal/wire`); 239 tests pass.
- [x] Broker: ACL, inboxes, delivery state machine with guards, async replies, trace stamping, guardrails, audit. Tested against fake Rex and smolvm drivers (slice 2: 379 tests, including the five skeleton runs as scripted scenarios). Also the control socket, plus `status`, `accept`, `approve`, `deny` and live `list --watch`.
- [x] smolvm and Rex drivers, the template builder and cache, and the Claude harness adapter (install / render / launch / hooks). All are tested against real smolvm, real Rex (throwaway servers) and real Claude under `AGENTYARD_IT=1`.
- [x] Guest MCP server and hooks (`agentyard guest mcp|hook`, a static linux/arm64 build mounted at `/opt/agentyard`). Base image with Claude Code.
- [x] `daemon`, `open`, `up`, `down`, `stop`, `restart`, `status`, `log`, `rollback`, `build`, `reset`. State is persisted in SQLite.
- [x] Scenario 1 works end to end through the real binary: 3 of 3 runs in a row on haiku, plus a long (background) delegation, recovery from a killed exec, a user stop and a daemon restart mid-task (`e2e/`, 2026-12-17).
- [x] Follow-ups found by the e2e run: the stop/restart rules; `make e2e` (reuses the host login itself; passed again on 2026-12-18 in 116 s); the guest IT flake (a test-harness race, 25 of 25 after the fix).
- [x] VM tabs (§2, §5): `agentyard shell`, `windows:` opened in the VM (`host: true` opt-out), non-agent tabs kept out of stop and human-active detection, the `rex: host` tab replacement, and `rex: vm` (the P8 template layer, the hardened root workload, one Rex driver per VM server). `rex: vm` becomes the default once Rex.app attaches to a VM's server.

### Phase 3: Lifecycle & coordination
- [x] `on-demand` start and stop (verified for real: 0.6 s to a delivered first prompt), `wait=true`, `inbound: ask` with `accept` and `defer`, `queue`, `idle_timeout`.
- [x] Orchestrator (`lead`) with read-only project mounts, `reads:` peeks, and decision 4. Tested with fakes; a lead delegating to two projects in parallel keeps its guardrails.
- [x] Approvals (`task.approval` events, held tasks first in `status`), the rollback preview and undo ref, `pause`/`resume`/`kill`, and the guard against another home's VM.
- [x] `agy` harness adapter.
  - **Tested end to end** in a real VM against a fake Gemini server: spawn with `-i`, hooks, `a2a_reply`, typed second task.
  - **`reuse` with the real login** is the open check: the token-file shape is inferred from the Keychain item.

### Phase 4: Multi-host
- [x] P7, `hosts:`, `link --stdio`, `name@host` routing, remote open/shell, `service install` (launchd/systemd). Tested with two daemons over ssh on one Mac.
- [ ] On a real Linux host: smolvm/KVM, systemd and linger, remote Rex (`rex -S ssh://…`, Rex.app add host), PATH and banners over non-interactive ssh (§7).

### Phase 5: Ecosystem
- [x] A2A HTTP endpoint (§4.3).
- [x] P10, ephemeral workers (`spikes/10-ephemeral`).
  - **The VM:** a cold `machine create --from <template>` per task (0.43 s; 3 at once in 0.58 s). A fork shares the parent's mounts, agent socket and exposed sockets, and none of them can be replaced. A checkpoint restore refuses sockets and takes 5 s.
  - **The workspace:** a host `git clone --shared` per task (0.8 s for 10k files), with the main repo's objects mounted read-only. Not `git worktree`: that needs the main `.git` writable (decision 8).
  - **Results** come back as a git bundle fetched into `agentyard/<task>`.
  - **The rest** (state, sockets `<project>--<task>.sock`, Rex windows, cleanup, limits) is in its README.
- [x] `lifecycle: ephemeral` (to the P10 spec, `internal/broker/worker.go`).
  - **Spec:** `ephemeral: { max_parallel: 4, base: head, keep_failed: false }` and `defaults.max_workers: 8`, with no new worker under 2 GB free. `session` is forced to fresh, and ports and `rex: vm` are dropped (with a warning).
  - **Dispatch:** the project's own agent never starts and only dispatches. Each task gets a worker `p#t`, with VM `p-t` labelled `agentyard.role=worker` and `agentyard.task`, and socket `agents/p--t.sock`. Tasks over a limit queue, and the sender sees why (`held: workers`).
  - **Workspace and state:** a `git clone --shared` at `work/<p>/<t>` on branch `agentyard/<t>`, with the main repo's objects mounted read-only, plus `/out`. Each worker has its own state dir, seeded with a snapshot copy of the agent's Claude memory.
  - **What a worker may call:** reply, get_task and check_inbox only.
  - **Landing:** the reply is held until the turn ends. Then the VM makes a bundle, and the host verifies it (only `refs/heads/agentyard/<t>`) and fetches it fast-forward only, with fsck. The reply carries `artifacts.branch` and `artifacts.commit`, and your checkout is never written.
  - **Cleanup:** window, VM, clone, state, socket, and the Rex session once it's empty. A worker is kept if you touched it (until its window closes), if `keep_failed` applies, or if landing failed. `agentyard discard p#t` removes a kept one.
  - **Restart:** a label sweep at start removes worker VMs with no record and no clone.
  - **CLI:** list and status show `p#t` rows of kind `worker` (`list --kind worker`). Progress has op `worker` with steps `workspace`, `land` and `cleanup`.
  - **Real-VM test** (fake harness): clone 42 ms, VM create 0.56 s, delivered 0.86 s, land 0.13 s, cleanup 0.15 s; 1.85 s in all.
  - **Left:** `rex: vm` workers; merging a worker's memory back; `clean` of leftover `work/` dirs; a run with real Claude.
- [x] **`agentyard attach` (P12, `spikes/12-rex-attach/`, `internal/rexattach`).** It speaks Rex's documented API (`GET /llms.txt` on any server), not the CLI:
  - **Control** (`rex.control.v1`, JSON over a WebSocket at `/api/control`): `session.attach`, `session.own_block` / `disown_block`, `terminal.resize` on SIGWINCH, `terminal.write` for raw input. Keys aren't translated, so kitty's keyboard protocol passes end to end: the program turns it on, the stream carries that to kitty, and kitty's encoded keys go back as they are.
  - **Stream** (`rex.data.terminal.v1`, binary WebSocket at `/api/data`): it opens with a Ghostty snapshot (`GHOSTSNP`), which only Ghostty-based clients can read. Attach skips to the first nonce-marked Rex message and paints with `terminal.format` (`vt` plus every `extra_*`) instead. Rex's own messages (`ESC _ rex1;<nonce>;…`) are filtered out; `child_exited` ends the attach. A dropped stream is RESUMEd from the exact byte count, and a refused or `1013` one is reopened and repainted.
  - **Your terminal:** what was on screen is scrolled into scrollback, not erased. At detach, the modes the program left on are reset (kitty flags, mouse, bracketed paste, focus, cursor), the alternate screen is left only if the program was in it, and the title is popped.
  - **Checked:** a shell, vim and real Claude (haiku) in a VM (start from stopped, prompt, reply, detach, re-attach); kitty-encoded keys; a dropped connection resumed with no gap or repeat; read-only; two viewers. Integration tests: `AGENTYARD_IT=1 go test ./internal/rexattach ./internal/driver/rex`.
  - **Left:** a session in real kitty and next to Rex.app, by hand; `theme` messages are ignored, so your terminal's own colours show.
- [x] **Navigation in `agentyard attach`** (`internal/attachui`; in the style of herdr, a terminal multiplexer for coding agents), so a plain terminal such as kitty switches between agents and windows too:
  - **While attached** (in `agentyard attach` itself, so it works from a plain terminal too): one prefix, `ctrl-]`, then a plain key (`attachui.AttachKeys`). Windows go across as tabs do (`n`/`p`, `h`/`l`, `←`/`→`, `1`–`9`) and agents go down the list (`j`/`k`, `↓`/`↑`). There's also `c` for a new shell, `a` for the next agent that needs you (blocked, or holding a task for you), `tab` for the last spot, `g` for the go-to picker and `d` to detach. No bare key is taken, so Claude Code, shells and nvim keep `ctrl-a/b/e/r/l/w`, and the prefix twice types `ctrl-]` (nvim's tag jump). `ctrl-\` still means "back to the dashboard".
  - **How a switch works:** the input loop reads keys before forwarding them (as it does for `ctrl-\`), in legacy and kitty encodings, and ignores kitty key releases. A bound key ends that attach with an action. `attach` then works out the next spot and attaches there, painting over the screen instead of scrolling it into the scrollback. It uses the agent's `agentyard open` result (cached per agent) and the session's windows from Rex. Measured on a throwaway Rex server: a window or agent switch takes 30–32 ms, keys to the new prompt.
  - **The go-to picker** runs between two attaches and owns the screen. It lists every agent (stopped ones start when picked; another host's agent attaches over ssh) and the windows of the running ones, with a preview of the row under the cursor. `enter` goes there, `1`–`9` picks window N, `c` opens a shell and `esc` stays. It reads keys itself one read at a time and sends the terminal no queries, so nothing is left reading stdin and no late reply gets typed into the next window.
  - **Discoverability:** the attach notice lists the switch keys, the window title says `agentyard: backend · shell (2/2) · ctrl-\ detaches · ctrl-] then n/p window, j/k agent, g go to` and changes while a key after the prefix is awaited, a key that leads nowhere says why in the title (one window, nobody else running), and `?` in the picker lists the keys.
  - **Checked:** unit tests for key decoding, the prefix state machine (split reads, kitty, releases, a literal prefix, cancel), the navigation over a fake daemon (`n`, `j`, `tab`, `c`, `1`, `a`, `k`, `g`) and the picker. Integration (`AGENTYARD_IT=1`) on a throwaway Rex server with plain shells: Look, a prefix action, and one `attach` run switching window → agent → back → picker → detach. Not yet: a person in real kitty or Ghostty, or Claude itself in the switched-to windows.
- [x] ~~**`agentyard ui`**, a terminal dashboard~~ (Bubble Tea): removed on 2026-12-18 once the desktop app did all it did (agents, windows and preview, add, settings, messages, peers, events). Its backend contract stays as `internal/ui` (`Backend`, `Snapshot`, `Settings`, add-project), implemented by `internal/cli/uibackend.go` for the app; its attach navigation and picker stay as `internal/attachui`. On a host with no desktop, the CLI covers it: `list`, `status`, `events`, `up`, `stop`, `restart`, `accept`/`approve`, `attach`.
- [x] **The desktop app is on MyGo (`desktop/`, 2026-12-25).** It replaces the Wails app (`gui/`, the entries below), which was removed from the tree in 0.9.0, the release that ships this one, with its `make gui`, its CI job, its release scripts (`scripts/release-*.sh`, `tools/release`) and its updater (most of `internal/update`). `git show v0.8.5:gui/README.md` describes it, and `git checkout v0.8.5 -- gui` brings it back as it was last released; the `gui/…` paths below are as they were then. What the entries below decide still holds, unless this one says otherwise; how they did it (React, shadcn, wterm, CodeMirror, bindings, localStorage) is the old app's. See `desktop/README.md` and `desktop/ui/GUIDE.md`.
  - **What it is:** Go all through, with no cgo: MyGo v1.0.0-beta.20 with our patches (`desktop/third_party/mygo`, listed in its PATCHES.md) draws the UI on the GPU. The terminal is Ghostty's library (libghostty-vt, built by `desktop/term/natives`) on the same attach to Rex. Files and diffs are in MyGo's editor.
  - **One web view, the canvas:** Excalidraw is a page (`ui/canvas/page`) in a web view of its own (`desktop/web`), made when the tab opens and freed when it closes. The page isn't trusted: it has a scheme and a strict CSP of its own, a session that isn't kept, no Go calls, permissions, downloads or navigation, and four requests, all about its own agent. This replaces the Wails app's frame guard and the fork of Wails.
  - **Needs:** macOS 13 (Go's own minimum), GTK 4.14 on Linux, x86-64 on Windows (no libghostty-vt for arm64 there). Only the canvas needs WebKitGTK 6.0 on Linux and the WebView2 Runtime on Windows; without them its tab says what to install.
  - **Closing the window** keeps the app in the Dock on a Mac, and quits it elsewhere. Quitting asks about unsaved files, and the editor keeps a copy of unsaved text on disk for after a crash.
  - **Its choices** (theme, sidebar, open tabs) are in `prefs.json` in the app's own folder. The Wails app's, in its web view's localStorage, aren't read: they're made once more.
  - **Installers and updates** (`desktop/packaging`, `.github/workflows/release.yml`): the installers keep their names (`agentyard-darwin-arm64.dmg`, `-windows-amd64-setup.exe`, `-linux-amd64.AppImage`…) and the programs their paths. There are no zips and no `latest.json`: the app reads the signed `update-<platform>.json` of the latest release, so every other release there must be a pre-release. A 0.8.5 looks for `latest.json` and finds none, so it needs one install by hand. A version that ends before its window shows is undone at the next start.
  - **The command on macOS and Linux:** an installed app links its own `agentyard` into `~/.local/bin` at each start, unless there's one. The user's shell files change only when they press Settings › Command line › Add agentyard to PATH (`desktop/core/command.go`). On Windows the button edits the user's own PATH.
  - **The Windows setup** closes the app and leaves the agents running, and puts the command on PATH at a first install only. It removes the Wails version's entry.
  - **Not tried:** see the "Not tried" of each entry; microVM agents on Windows, and gVisor and containers since the last changes.
- [x] **Start commands (2026-12-29)** (`shell_start:`, Settings › Agent › Start commands; `internal/guest/startcmds.go`, `internal/cli/guestshell.go`). A few lines, such as `source .venv/bin/activate`, that run at the start of an agent's harness and of each of its tabs, so what they change (PATH, variables, functions in a tab) is there. Nothing did this before: `init:` is a template's setup, once, as root.
  - **One list for both.** The harness and the tabs need the same virtualenv; a second list would be the same lines twice.
  - **The user's alone:** a mesh.yaml entry only (a project's or an orchestrator's). A repo's `.agentyard.yaml` is refused, an orchestrator's admin tool can read it but not set it, and an agent's socket only answers what its own are.
  - **Never on a command line.** The guest asks the daemon over the agent's socket (`shell_start`, role `shell`), writes them to a folder only the account can read, and the shell sources that file and removes it. The daemon's command lines say only `guest launch --start` or `guest shell`, and are what they were for an agent with none.
  - **The harness:** its login shell runs the startup files and prompt hooks as before, then the commands, and the environment they leave is the harness's. agentyard's own variables, proxies and logins stay as they were. In a sandbox the new PATH goes in `AGENTYARD_PATH`, so the harness's own login shells keep the virtualenv. After 30 s, or if they end their shell, or if the harness isn't on the PATH they leave, it starts without them; one that fails doesn't stop it. Its window and Activity say what went wrong.
  - **A tab:** the account's shell with its own startup files, then the commands, then the prompt (zsh through a ZDOTDIR of ours that hands back the user's, bash `--rcfile`, sh, dash and ksh `ENV`, fish `-C`, PowerShell `-NoExit`). Ctrl+C ends one that hangs. If they end the shell, a plain one opens and says so. nu, tcsh and elvish open without them, and say so. A tab with a command runs it after them.
  - **When:** at the next start, and in new tabs; a running agent shows "start commands changed". A tab that's open isn't touched. Reattaching runs nothing. After a Rex restart an unisolated agent's tabs are opened again too when it has any, since Rex brings back plain shells.
  - **Not covered:** a Mac tab of a sandboxed agent, and a tab made with a sandbox's own Rex (`rex: vm`) rather than agentyard, open without them. On Windows they need PowerShell; without it the tab or harness starts without them and says so, and PowerShell's execution policy has to allow a script such as `Activate.ps1`, as in the user's own window.
  - **Older versions:** a tab or harness whose daemon doesn't know the question starts without them and says so; the app's field is off for a machine with an older agentyard, and saving there changes nothing.
  - **Tested** on macOS in real zsh, bash 3.2 and 5.3, sh, dash, ksh and fish (quotes, unicode, exit, exec, `set -e`, loops, a missing virtualenv), and as an unisolated agent on a throwaway Rex server (`TestITStartCommands`). **Not tried:** PowerShell and cmd on Windows, and a real microVM, gVisor, dev container or other machine.
- [x] **Every login of the host's OpenCode, as they change (2026-12-29).** Reported: new OpenCode agents didn't reuse the login. They got one provider's only, the first usable, whatever the user's model needed; and when the active login of a provider became another kind, the next start of any agent dropped the placeholder that running ones had, so it went out unswapped and was refused. Now agents get all of them and follow the host's (§6, OpenCode). Checked with the real OpenCode 2.6.7, a fake store and stand-in providers (`TestITOpencodeLogins`), and with fakes for the sandboxes. pi has the same limit to one provider, by another mechanism (`HostLogin.Find`, a key in the environment or `auth.json`): not done.
- [x] **Always the newest coding agents (2026-12-27)** (`internal/versions`, `internal/selfcheck`; §2.2). Every harness is a tool layer now, so an update builds no template and makes no VM; sandboxes made before this are made anew once. Codex 0.180.0, opencode 2.6.7 and pi 1.12.0 passed with no change to their adapters, and are the built-in versions. Codex behind a linked agentyard home asked about hooks that agentyard trusts: it names them with links followed.
- [x] **Staying on a version (2026-12-27).** Machines has a menu per harness, and for smolvm: the newest that works, or one that passed on that machine (`versions.Choose`, `use_version` on the control socket and the link; no agent can reach it). A version that's kept isn't left by itself: not for a newer one, an update of agentyard, the user's own newer copy, or a failed start. Versions that passed are remembered (`Passed`, the last ten) and never tried twice.
  - **The way back is the last version an agent ran on that machine** (`lastWorking`), then the newest that passed. The one built into agentyard is what a new machine starts with, no more: an update of agentyard with a newer one built in tries it first, unless the one in use is older than agentyard can run (`MinVersion`).
  - A project's `harness_version` still goes first, for its sandbox.
- [x] **Installing ahead of an agent (2026-12-29).** Asked for: Machines lists every coding agent and tool that a machine can have, not only those its agents use, and installs one at a chosen version before there's an agent (`versions.Preinstall`; `install_version` and `remove_version` on the control socket and the link, which no agent can reach).
  - **What's listed** goes by the machine's isolation (`Daemon.canHave`): a coding agent that runs in none of it isn't, nor smolvm without microVMs, nor gVisor and the dev container tools where they don't run. Those two come with setup, so they're only shown, with their version to choose.
  - **What it gets:** a coding agent's own program, tried here like any other version, which an agent without a sandbox starts with; and smolvm, by the same path as an agent's first microVM. smolvm can't be tried before there's a template, so it's the version in use, and a newer one waits as it does otherwise.
  - **What it doesn't:** the template and the tool layer of a sandbox. They're made in one, from an agent's own plan, so they still come with that agent's first start; the button's tooltip says so.
  - **Installed ahead counts as used** (`Wanted` in the record): looked at daily, pruned like the others, shown with the ones in use. Remove is only for what no agent uses. smolvm stays while there are microVM templates, as `agentyard clean` needs it for what's left.
  - **The browser is in the list too (2026-12-30),** on a machine that has the app: no agent needs it, so it can be removed whenever it's there (`Have.Free`), unless it runs. The user's tabs and sign-ins are in another folder (`~/.agentyard/browser`; 0.10.0 had it in the app's own folder, so deleting agentyard's data missed it, and the app moves it on its next start) and stay. Another host doesn't see it to install, and is refused.
  - **In the Microsoft Store's version** the daemon runs from a copy outside the package, which has the browser's program since then: without it no browser would have installed there. The package's test installs one and has an agent open a page, before and after an update.
  - **Older ones:** the list is a field of its own in the machine's answer (`available`), so an older app shows what it did, and an older daemon's machine shows no more than its agents use. An install goes on in the daemon if the app or the link goes; how far it is comes with the machine's answer, so it's the same for a host.
  - **Not tried:** a real download from the app, on any system; only stand-ins.
- [x] **smolvm at its newest version too (2026-12-27; on Windows since 2026-12-29).** Like coding agents: the newest release, tried on this machine before agents use it, and back to the last one that worked.
  - **What was tried** (one Mac, 2 GB machines in folders of their own): the pin 1.45.1 against 1.45.16, 15 releases and three days later. The commands' options are the same; the driver, template, tab, worker and whole-daemon tests pass on both. `TestITRexVM` fails the same way on both, so it isn't smolvm.
  - **Machines move both ways.** One data folder, 1.45.1 → 1.45.16 → 1.45.1, with a machine running at each switch: 125 checks, nothing lost, also after a kill and with an agent's window open over the switch; templates packed by either work in the other; both used at once leave the database sound. The same for 1.42.0 and 1.45.16, and for 1.41.4 and 1.42.0: what broke 1.41.4 on 2026-12-20 didn't come back, so its cause isn't known, and going back is tried for each new release instead of trusted.
  - **No data folder per version, and no copy of the database.** Either would hide or lose the machines made since, and Homebrew's smolvm shares the folder anyway.
  - **The check** (`internal/smolvmcheck`, 11 s here; up to a minute when it fails, as a failure counts only if it happens twice with the smolvm in use passing in between). The smolvm in use makes a machine from one of this home's templates and leaves it running. The new one takes it over: list, exec, terminal, project folder, read-only folder, agentyard's socket, a key put in outside the machine and not in it, refused hosts, a socket and a port reached from here, stop, start, files kept. Then it builds, closes and packs a template and makes a machine from it. Then the one in use gets both machines back. Four broken versions (stop fails, read-only ignored, a host too many, machines the old one can't find) are caught.
  - **The key check asks for a file of a fixed smolvm release with the file's own ETag as the key:** 304 only comes back if it was put in. smolvm swaps keys on port 443 only, which a server here can't have, and hides them in answers.
  - **Not tried when** (`Hold`) there's no template yet, under 4 GB of disk is free, or memory is short; nor without a hypervisor, where setup uses no smolvm.
  - **It's a `versions.Tool`** (`internal/versions/tool.go`), which setup registers (`internal/setup/smolvm.go`): the same record, daily look, **Check now**, status and way back as a coding agent's. The try is `agentyard guest check smolvm`, a process of its own; the daemon ends what one that was killed left running. Looked for only on a machine whose agents run in microVMs.
  - **Tried live (2026-12-27, one Mac, a 2 GB agent):** 1.45.1 found 1.45.16, tried it beside the running agent (19 s) and used it at the next start, with the agent's files kept. A copy broken on purpose failed twice, and the agent came up on 1.45.1 two seconds later. That run found that the version in use was recorded but not linked, which the tests had missed.
  - **The switch is an agent's next start**, which links the version in use; machines that run go on. A version that passed and then can't make or start an agent's microVM twice in a row, before it ever has, gives way to the one before it (`otherSmolvm`). A version's folder stays while it's in use, the one before, linked, or a program in it runs.
  - **Windows has it since 2026-12-29.** The check could never pass there: smolvm names its pack `t.exe.smolmachine` on Windows, and the check looked for `t.smolmachine` (seen on GitHub's Windows). A machine's start or a pack that gets stuck there is tried twice more, a minute each, before the check counts it. On a real PC 1.46.2 ran 8 rounds of start, restart and pack with none stuck. Not tried: the whole check after these fixes, and 1.46.4, on Windows. The terminal check is left out there. Linux has it, and wasn't tried on a real machine.
- [x] **Rex at its newest version too (2026-12-27; not on Windows yet).** Superlogical's release list has each stable version with its commit and SHA-256s (on macOS its signature is checked too). `internal/rexcheck` tries one in 15 to 30 seconds on servers of its own, through agentyard's own driver, supervisor and terminal client: the new commands with the server that runs, a server replaced with its sessions kept, the old commands with the new server, and all of it back.
  - **Its server holds every agent, so a new version never stops it.** The commands are the new version's at once, the server when it's next started: after a restart of the machine, `agentyard down`, or a daemon start that finds nothing in it (`Own.Renew`). `status` says both.
  - **A server that can't be started** with a version that never ran here goes back to the last one that did (`Own.Other`); a damaged copy is downloaded again. A server that only looks hung because of the `rex` that asks it is never ended.
  - agentyard uses exactly the version in use, always its own copy (since 2026-12-30). It no longer installs Rex.app. `rex: vm` keeps Rex 1.0.1 inside the VM.
  - **Tried:** 1.0.1 with the real 1.1 previews, both ways, on a Mac and on Linux x86_64, and nine versions broken on purpose; a whole daemon that found, tried and used 1.1.0-preview.4 with a session open (macOS). Stable is still 1.0.1.
- [x] **The devcontainer CLI and its Node.js at their newest versions too (2026-12-27; macOS and Linux).** Two more `versions.Tool`s, registered and tried by `internal/devcheck`. npm gives the CLI's version and SHA-512; nodejs.org the newest LTS line's and its SHA-256s. Node.js is looked after from the first container that's made with it.
  - **The check** makes an agent's container from one of this home's images: the CLI in use makes one, the new one takes it over, stops and starts it and makes its own, and the CLI in use takes that over. It looks at the user, network, capabilities, privileges, read-only and project folders, environment, labels, terminal and relay. Without an engine that answers, or an image, it waits (`Hold`). agentyard only uses the CLI's `up`; the rest goes to the engine.
  - **Used** when a container is made (`Config.ContainerTool`), never for one that's there. Two failures in a row to make one go back to the last version that worked; what fails after it's made isn't blamed on them.
  - **Tried:** the real CLIs 0.70.0, 0.92.0 and 0.93.0, both ways, and a whole daemon that found 0.93.0 and Node.js 26.15.1 by itself, used them for the next container and left a copy broken on purpose. All on one Mac with a stand-in for Docker (`engine_test.go`). CI runs `TestITCheck` with 0.92.0 and 0.93.0 on Linux with real Docker and rootless Podman: both pass, in 5 to 9 s. **Not tried:** a whole daemon that updates itself on Linux.
- [x] **Awake until every agent is idle (2026-12-29)** (`desktop/core/awake.go`). "While agents are working" lets the computer sleep once every agent, on any machine, has been idle for 2 minutes. The user decided that only idle counts:
  - **These hold it, for as long as they last:** `working`, `waiting` (background work), `blocked` (an answer from a phone has to reach it), `starting`, `building`. **These start the 2 minutes:** `idle`, `stopped`, `error`, and `unknown`, as a machine that's gone would hold for good. The 2 minutes cover a daemon's restart and a link that drops.
  - **Who reports `waiting`:** Claude Code (background tasks and the session's crons) and agy (`fullyIdle: false`). Codex, Copilot, OpenCode and pi say nothing of background work, so they're idle then. A dev server left running in Claude Code, or a cron of its session, holds the computer for as long as it's there.
  - **A mesh.yaml with a typo** hid the agents, so one that began to work held nothing and one that ended was held for. The daemon still says how they are (`Snapshot.Live`). One that doesn't answer counts as unknown.
  - **The system is asked without the lock:** it answers on the main thread, which hung if you changed the setting in the moment an agent began or ended. A new hold is taken before the last goes, and again after the computer woke.
  - **The display stays on too (2026-12-31).** It turned off after 10 minutes on battery and locked the Mac while an agent worked, which to the user is not awake. No switch for it: the user decided that awake means the display as well.
  - **On macOS** the holds are `PreventUserIdleSystemSleep` and `PreventUserIdleDisplaySleep` with the reason as their name; they're gone when the app dies (`pmset -g assertions`). **Not tried on Windows and Linux.** Windows: a power request of the process's, not of a thread's; on battery, a computer with Modern Standby ends it 5 minutes after its sleep timeout, whatever asks. Linux: the desktop portal's `Inhibit` (suspend), else `org.freedesktop.ScreenSaver`, both bound to the app's connection to the session bus; with neither, nothing holds it and the app doesn't know.
- [x] **Awake with the lid closed (2026-12-28)** (`desktop/native/lid.go`). A closed lid puts a Mac to sleep whatever holds it awake otherwise (the power log says "Clamshell Sleep"). macOS has one switch for it (`kPMSetClamshellSleepState`, in the SDK's `IOPMLibDefs.h`, no administrator needed), for the whole Mac: it stays as it was left after the app that set it died. So a process of its own holds it, the app's program with `--hold-lid`, and lets go when the pipe from the app ends, however it does. It sets it again every 15 s, as other apps (Amphetamine) set the same one. Linux: logind's `handle-lid-switch` lock, through `systemd-inhibit`; **not tried on a real laptop**, and KDE is said not to heed it. Windows has no such thing: its power plan decides. Checked on a MacBook on battery (2026-12-28), with no display attached: with the lid closed for 2 minutes 9 seconds, a log written every 2 seconds has no gap and the power log no sleep.
- [x] **`make update` (2026-12-27)** for what no machine can update by itself, as it's built in: Go, the Go modules and GitHub's actions (`desktop/packaging/newest.go`), then vet, tests and builds. Run it once a month or so, look at the changes, and release. No job on GitHub does it: the user runs it.
  - **Only the modules go.mod asks for itself** are moved, and what they need follows: `go get -u` also moved modernc.org/libc, and SQLite works with only one version of that. MyGo is left: it's our copy, with patches.
  - Its first run is in: x/crypto, yaml, websocket, compress, purego, and the actions' new majors. **The actions are tried only once this is pushed** (CI, and a dry run of the release).
- [x] **gVisor at its newest version too (2026-12-27).** A `versions.Tool` like smolvm, on Linux machines whose agents run in gVisor sandboxes.
  - **Every release since 20261221.0 fails to start rootless** ("cannot set up cgroup for root") unless it's told `--ignore-cgroups`, which older ones take too: agentyard always passes it now. A bump of the pin alone would have broken every gVisor machine.
  - **Where releases come from:** the folders of gVisor's bucket, `<day>.<n>`, with a SHA-512 each (`newestGVisor`). The folder without `.<n>` changes when there's another release that day, and `latest` doesn't say which it is. They came weekly, and daily since 2026-12-21, 65 MB each, so it's asked for once a week (`Tool.Every`).
  - **The admin's AppArmor step isn't needed again:** the profile covers every version's folder in the home.
- [x] **Templates are built anew after 30 days (2026-12-27)** (`template.Refresh`, `internal/daemon/fresh.go`). A template is named by what goes into it, so Debian's fixes never reached one that existed.
  - **When:** the daemon looks 5 minutes after it starts and then hourly at the templates of this machine's agents, and rebuilds the old ones that are there, one after the other. The hash and the path stay the same, so no sandbox is made anew because of it. The new one takes the old one's place only once it's complete.
  - **It waits** while memory is short or the disk would be left with under 5 GB. One that fails is left alone for a day (`.<hash>.failed`, which a restart of the daemon doesn't forget), and agents stay on the old one.
  - **The base is really fetched again:** smolvm asks the registry for the tag at every first start, `gvisor pull` always downloads, and a container engine gets `--pull --no-cache`.
  - **What the old one leaves** (`DropOld`): smolvm's storage seed (macOS) or unpacked copy (Linux, kept by smolvm while a machine needs it), and untagged images, which the engine keeps while a container needs them. gVisor's sandboxes run on the template's folder itself, so a rebuild moves it aside (`<hash>.rootfs.old`) until none that started from it runs, and there's no other rebuild before that.
  - **Who gets it:** new agents, workers, sandboxes made anew for another reason, and gVisor agents at their next start. **A microVM or dev container that's there keeps its own system**, with the packages it was made with: making it anew would lose what the agent installed or wrote outside its project and state folders. Whether that should happen after some months is open.
  - **Tried live:** `TestITRefresh` (a Mac, 24 s for the rebuild): a machine that ran throughout kept its files and system, also over a stop and start and with the old seed gone; a new machine got the new template; a failed pack changed nothing. A whole daemon rebuilt an agent's old template by itself. On Linux, a gVisor sandbox kept running on the folder moved aside, and read files it hadn't opened before. **Not tried:** a real Docker or Podman, and smolvm on Linux and Windows.
- [x] **Newest toolchains for new projects (2026-12-27)** (`versions.LookToolchains`, `detect.Releases`). The daemon looks up Go, Node.js (LTS lines), Rust, uv and Miniforge once a day at their publishers and writes `<home>/toolchains.json`; `agentyard add`, `agentyard detect` and the app read it. The numbers in `internal/detect` are for a machine that hasn't looked, or when they're newer.
  - Only plain version numbers are taken, as they go into commands and URLs, and only releases with the Linux files for both architectures (Rust's page doesn't list them). The layers check them as before: HTTPS from the publisher, then the tool's own `--version`.
  - **A project in mesh.yaml keeps its versions** until `agentyard detect --apply`, or its toolchains are changed in the app. The Node.js an agent gets by itself for an `npx` MCP server stays the built-in one: another number there would make its sandbox anew.
  - **Tried live (2026-12-27):** a daemon found Rust 1.101.0, uv 0.14.0 and Miniforge 26.11.0-0, all newer than those built in, and two new projects got them installed in a microVM.
  - **A running sandbox keeps the runsc that started it** (`GVisorEnv.BinOf`, noted in `runtime/gvisor/started`), and new starts use the version in use, so no agent is restarted. 20261214.0 and 20261226.0 do run each other's sandboxes, both ways, but nothing relies on it. If the version in use isn't there and can't be had, it's the last one that ran.
  - **The check** (`internal/gvisorcheck`, 5 s on a small server; up to 45 s when it fails, as a failure counts only twice, with the gVisor in use passing in between): a build, and an agent's sandbox with its terminal, folders, relay, ports, coding agents, stop, start and files kept, beside a sandbox of the gVisor in use, which then takes the folders back. Eight versions broken on purpose (no start, read-only ignored, network open, no terminal, no stop, output cut, writes into the template, a file emptied) are caught.
  - **Tried live** (Ubuntu x86_64, throwaway home): found, tried beside a running agent and used at its next start; the user's choice kept over a daemon restart; a removed version fetched again without another try; a broken copy left after two starts for the last that worked; a check killed halfway cleaned up. **Not tried:** arm64.
- [x] **Any number of clients (2026-12-27)** (`internal/clientapi`, `internal/cli/client.go`, `internal/daemon/agentlist.go`). A machine's own list of agents is the list: computers that dial it follow it, and `agentyard client --stdio` gives it, live, to any other app, with starting, adding and removing agents, tasks and terminals. It's the desktop app's own backend behind types of its own, since what an app relies on must outlive changes of the daemon's socket.
  - **Kept to its word:** `testdata/v1.txt` lists every method, field and type of version 1. A test fails if one goes or changes, or if a param becomes required; another, if `docs/client-protocol.md` leaves one out.
  - **ssh is the login.** Nothing listens on the network. A web app needs a gateway of its own that runs the command.
  - **The state comes whole** each time it changes (a few KB), so a client has nothing to merge and nothing to miss.
  - **Terminals** have one size, the last client's in focus. A slow connection skips output rather than lag (`window`).
  - **Not there yet:** signing in, settings, files, git and the canvas; the state doesn't say how a machine's first setup goes. Keys of its own for a device, and taking one away, are ssh's for now (`authorized_keys`).
- [x] **Results: what an agent made for the user, kept (2026-12-31).** Asked for after a comparison with office agents: of their features, a place for finished work is one that fits a tool for many agents. (Scheduled jobs and connectors are the others, for later.)
  - **Published on purpose:** the MCP tools `result_publish` (Markdown, or a file or folder) and `result_list`, for all six harnesses. Watching an agent's folder for files was rejected: nobody could tell a result from a leftover. The guest sends files in parts of 4 MB over the agent's own socket, so it's the same in a VM, a container and on the host.
  - **Kept by the daemon** (`internal/results`, `<home>/results/r-N/vN/`), numbered on disk so that no name of the agent's becomes a path. It outlives the agent. 20 versions, 100 MB and 500 files each.
  - **Other machines:** each keeps its own agents'; the list, reads and changes go over the link, with ids ending in `@host`. Asking for a change is handled on the agent's machine, as a task from the user.
  - **Shown** in a view of its own and in a tab per agent (`desktop/ui/results`). Markdown, tables, text and pictures are native; pages and PDFs are in the canvas's shut-in web view, with their own files, inline scripts and eval, and no network.
  - **No notification:** a result asks nothing of the user. A dot on the header's button is all.
  - **Not there:** the client protocol, the command line, backups. PDFs in the web view on Windows and Linux weren't tried, so there they're only saved.
- [x] **Fewer shortcuts, and a list one can search (2026-12-31).** Agents, Activity, Peers and Machines have no key: they're in ☰ and ⌘K, and off macOS programs get those Ctrl+Shift letters back. The list starts with the eight essentials, folds the editor's and the browser's keys unless they're on screen (`keys.Group.Folded`), and finds by what a key does or how it's said (`keys.Search`).
- [x] **One menu for the app (2026-12-31).** ☰ at the top right (`App.AppMenu`) has the views, adding an agent or a machine, and each feature's part (`Feature.AppMenu`): settings, appearance, updates, reporting, the daemon. The daemon's line at the sidebar's foot only says how it is. The header has no view's button; ☰ itself counts the held tasks, with a dot for new results.
- [x] **The canvas keeps the keyboard (2026-12-31).** Shown again, its page was given the keyboard before it was back in the window, and macOS then gave it to nothing: ⌘1–9, the arrows, ⌘/ and the zoom did nothing. The toolkit gives it once the page is on screen, and again after a dialog. `make canvas-check` no longer hands the page the keyboard itself, which had hidden it.
- [x] **⌘ and an arrow in the browser (2026-12-31).** A page kept them always, as if it were one text field. Now watch.js tells whether a text of the page has the keyboard (`InText`, in frames and shadow roots too), and only then does it keep them and ⌘⌫. Elsewhere they're the app's, as Ctrl+Shift and an arrow are on Linux and Windows.

- [x] **Fewer things in the sidebar (2026-12-31).** Add a machine… is in ☰ (and ⌘K) alone. That the computer is kept awake is an icon beside "daemon running", which says why over it and to a click, and opens nothing.

- [x] **Subagents (2027-01-01).** The user: named agents inside an agent, as tabs and in the sidebar with their status, each with its own harness, model and lasting conversation, found and messaged over a2a by the main agent and by others. The base for scheduled tasks.
  - **An agent of its own, in its main agent's place.** `config.Subagent` is in the main agent's entry; `spec.ForSub` makes a whole spec of it: the same folder, sandbox, session, logins and rules, its own harness, model, instructions, conversation, window (`web/review`) and state dir (`<agent>/subs/<name>`). The sandbox is made for all of them, whichever starts first, and stops with the last. Only five keys may be set, so none can widen it.
  - **The address is `web/review`** (`config.MainOf`, `SubOf`, `SubAddress`), everywhere an agent's is. Links are between whole agents: `MayMessage` goes by the main ones.
  - **Conversations that share a place** (Claude Code with no isolation) are resumed by id; every other harness has its data in the state dir.
  - **Another harness** adds hosts and credentials to the sandbox, no template: programs are mounted layers. It takes the main agent's next restart.
  - **Other machines:** their agentyard has to know subagents; an older one says "too old".
  - **App:** `ui/app/crew.go` (folding; a subagent has one tab, its own, and none in its agent's bar or for a shell of its own: the user, 2027-01-01. Instances, which have no row, are the tabs of their subagent), `ui/agent/sub.go` (the sheet), `ui.OwnWindows` (which of a session's windows are whose, also for the client protocol, which has `parent`). Lists of whole agents (peers, connectors, machines) leave them out with `app.Whole`.
  - **Tried for real** (OpenCode, no isolation and microVM): three conversations at once each kept its own word across a stop; the main agent found and asked a subagent; both in one VM.
  - **Running only for work (2027-01-01).** Rex has no command to suspend a terminal, and it's the harness that takes the memory (300-450 MB each), so a subagent is stopped instead: its next message resumes it. `subagent_idle_timeout` (5m, or off) and `max_running_subagents` (no limit, see below) are the main agent's, or `defaults:`; both apply at once. Unlike `idle_timeout` the first applies however it was started and after you've looked, from when you leave it (`broker/idle.go`). The second (`broker/subroom.go`) holds a message that would start one more; the longest waiting goes first, and one idle for 10 s is stopped for it. Those that wait for another agent or for you don't count, or subagents that ask each other would wait for ever. Your own starts and Send now pass.
  - **A main agent runs its own (2027-01-01).** The user: the main agent should spawn subagents itself. `wire.MainMethods` are the tools it has for them (add, remove, start, settings, inspect, tasks, activity, machine), beside stop, restart and the tabs, which take a subagent's address. No approval, as a subagent's five keys can't widen it; purging one and a restart that replaces the VM still ask. A subagent has none of them, and an agent's own settings stay the user's. The daemon reloads mesh.yaml before the tool answers (`broker.Config.Reload`), so the next call may message the new one. Tried with OpenCode: one request made two, used both, changed one and removed the other.
  - **No limit, but the memory's (2027-01-01).** The user: with five subagents, all five should take a task. So `max_running_subagents` is a cap only when set. Without it a message that would start one more waits only while the computer is short of memory (`daemon.lowMemory`: under 1 GB free, or what the system says) and another subagent works; its task says so, and they then start one at a time. The first always starts, or nothing ever would.
  - **Which subagents to use (2027-01-01).** The user: agents should use agentyard's subagents, and clean up one they added for a short job. The brief says both (`wire.SubagentsUse`), to every agent that can have them: the harness's own only for a quick search, and one added for a single job is removed once its result is in and its work saved.
  - **Waiting for its subagents (2027-01-01).** A main agent whose turn ended with tasks still open at its subagents was idle to the eye. `broker.liveOf` now tells it as `waiting`, reason `subagents`, with how many of them (`awaits`; after v0.12.9 that's subagents, and no longer their tasks: two notes to ones at work had made 2 into 4). It's only how it's told: for delivery it's idle as before, so their replies go in.
  - **Instances (2027-01-01).** The user: one report subagent, three reports at once. `instances: 3` makes `web/report#2` and `#3` beside `web/report`, each a crew member with its own window, state dir (`subs/report.2`) and conversation (`broker/instances.go`). Tasks go to `web/report`, whose queue hands each to a free one (`shareOut`): one that's up and at rest, else one that's stopped, never one the user is at while another will do. Each task begins a new conversation, as nobody can tell which of them had the earlier one: a used one's harness starts again without its `--continue`. Others only ever see `web/report` (`config.FirstOf`), also in replies. Stopping it stops all; closing one's tab stops that one (`web/report#1` names the first alone). Sessions inside one process (OpenCode's server could) were left out: only one of the six harnesses has them, and the saving is one process's memory.
  - **Found on the way:** OpenCode 2.7.0 started with `--continue` and nothing to continue leaves its `--prompt`, so a new agent's first task waited 2 minutes for the retry; it's now passed only with a conversation, also one still in SQLite's log. MyGo's tabs take a closed tab for gone at once, so closing one to the left moved the user (`shell/header.go`).
  - **From the log of their first real use (2027-01-01).** One agent ran three subagents of Antigravity without isolation, and six things cost them time:
    - **Tools an older session lacks.** A session's MCP server is the one of the agentyard that started it, so after an update the brief named tools it hadn't got. The broker now keeps the names of what each session was started with (`agentRecord.Offers`, and `tools` in the MCP server's hello), and the brief says which are missing and that `agentyard_restart` brings them. Nothing kept: it says "if one is missing".
    - **Antigravity's own sandbox** (1.6.7, which it runs commands in when agentyard has none around it and it asks): no `.git`, no network, 127.0.0.1 included, and few other folders. Each such command was tried twice. `harness.Context.OwnSandbox` is the adapter's word for it in the brief. **Tried for real**, the same three jobs each time: without it both commands that had to fail (the tests, the commit) were tried inside first, with it neither. Codex has a sandbox too, and tells its model itself.
    - **Who commits.** The line after a task told a subagent to commit, and its brief to leave others' changes alone. A task from its main agent, or another of its subagents, now says not to commit unless asked to; one from outside, to commit only its own files.
    - **Failed tool calls** (`tool_failed`, op `tool` in Activity): the MCP server tells of each, also of one that never reached the broker. At most 20 a minute of an agent.
    - **Ports** were each told once per agent of the session. `wire.Port.Other` marks another's: a port is news of the agent whose own tab it's in, else of the main agent, and only that one forwards it by itself.
    - **`plugin_try` runs the functions of a chat** (`connectors.RehearseChat`), with something to stand in for the connection, which notes what's sent, heard and said of it.
  - **The chat plugins (2027-01-01)** were written in agentyard-plugins by three subagents, one for each service. They found faults in the first ones here, such as a second message after an error in Discord, and buttons that stayed after an edit in Slack. `internal/chat/testdata` now has copies of theirs.
    - **Tried with the real Telegram (2027-01-01):** the update of the plugin from api 4 (no new sign-in or pairing), messages in topics, `/name` and `@name` tags, two agents at once, "Who is that for?", an answer of 1,500 words, /status, /tasks, /stop, /restart's question, and a prompt's buttons before and after a restart of the daemon.
    - **A button was refused although the prompt was the same:** OpenCode adds a hint above it seconds later, and its screen being full, two lines under its title go. `Prompt.Shown` is now a sum per line, without what the harness calls an `Aside`, and `samePrompt` lets up to three lines at the top go or come. Anything else that changed still refuses the answer.
    - **An agent that ends its turn without a reply** left its task at "working" for good, and the chat without the answer. Seen with a message that said "with no tools", which the reply is one of. The user: yes, one reminder (`broker/unreplied.go`, `[a2a reminder · …]`). Once a task, for every harness, and ahead of the agent's other messages: with the next one typed first, the one before is forgotten. Not while its own work, its subagents or a peer's answer will start a turn, not when a person began the last turn, and not for what is older than a day. The same message sent again in Telegram: reminded after 2 s, answered 3 s later. "Typing" now ends once the agent is idle.
- [x] **A machine's default isolation (2027-01-02).** `defaults.isolation` in each machine's own mesh.yaml could be set by hand only, and the app showed the best as the default whatever it said. Now it's chosen in a machine's details, over the link for another one (`manage`'s `isolation`; `MachineInfo.Isolation` is nil from an agentyard that can't). Agents without a folder ignore a default of `none`.
- [x] **The coding agents are a table (2027-01-02).** The user: a box for each repeats itself and doesn't scale to hundreds, and "Installed 5, Available 1" reads wrong. One row each now, the problems first, ten to a page, with a filter on each tab; Available has all there are and marks those the user has, for connectors too (`ui/shelf`, `kit.Column`). Connectors keep a box each, as it holds their accounts.
- [x] **Commands that need the user (2027-01-02).** An agent's brief has it run them in a tab of its own (`wire.UserTypes`), so that the user only types the password there, and not copy a command.
- [x] **The settings are pages (2027-01-02).** The user: the menu is too long; connectors, machines, coding agents and peers are settings. `app.SettingViews` are views like any other, and the shell draws their list beside them (`ui/shell/settings.go`; icons alone with little room). ⌘, opens the one last seen and goes back. ☰ keeps the pages but Home, which the sidebar has, Add, Settings, the shortcuts, reporting and Stop; pausing and restarting the daemon are in Settings › Background process and in ⌘K.
- [x] **Machines as a table (2027-01-01).** The user: a card per machine takes too much room with ten of them. One row each, a field to find one, Update and + in the row, and a click opens the rest in a sheet (`ui/machines/table.go`, `sheet.go`). A row and its sheet share one `forms.Machine`, which remembers what was asked of the machine. Narrow windows drop columns from the right. "This computer" had no way to update agentyard there (the user missed it): its sheet and its row's menu have the same step as the app's menu now, `App.NextUpdate`.
- [x] **Home, and sheets beside the page (2026-12-31).** The user: the Agents page repeats the sidebar. Home now answers "what needs me, and what happened while I was away?": Needs you (agents and tasks, with Approve and Deny), Problems, Worth knowing, Since you last looked, Go on. A part with nothing in it isn't there. It's the first row of the sidebar and ⌘⇧H; an agent's description is its tooltip there.
  - **Features bring their own lines** (`Feature.Problems`, `Feature.News`, `app/home.go`): machines, connectors, results and messages. Home knows none of them.
  - **A question has its two answers wherever it's asked.** Home and the corner's messages first offered Approve only for one short line, else Read it; what the broker writes for an orchestrator is never that, so its requests had no Approve (the user, 2026-12-31). Now all of the text is there, scrolling or behind Show all of it, with hidden characters shown, and a press of the corner's text opens it in Messages. Read it is left for a task whose text can't be got. Home asks, so the corner doesn't ask the same over it.
  - **No charts, and no tokens or costs:** agentyard doesn't record them.
  - **Page, sheet or dialog:** a page is where one stays and comes back to; a sheet is the details of one thing of what's on screen; a dialog is one short task. A sheet (`kit.Dialog.Sheet`) no longer takes the window: nothing is dimmed, and the page beside it stays in use. An agent's settings follow the agent on screen, and ask first when something isn't saved. **A click beside it closes it** (2027-01-01, the user; `kit.SheetsIn`), after what was clicked had its click; not a drag, a right click, or one on a toast, a menu or a dialog; another row of its list has the sheet be of that. So agents' settings are only followed by the keys. A connector opens in one, not inside the list.
- [x] **The agentyard tools can do what the app can (2026-12-31).** They had fallen behind: `agentyard_add_project` wanted a folder, though agents without one had been there since v0.11.1, and it named an isolation (`container`) that isn't one.
  - **One tool adds every kind,** as the app's dialog does: `agentyard_add_agent` (project, scratch, orchestrator), and `agentyard_remove_agent`. The old names still work, for a guest or a held request from before an update.
  - **Orchestrators** also got `agentyard_machine` (isolation levels, coding agents, logins, versions, models) and `agentyard_set_version`. A new agent, a version, a check and start commands wait for the user. Mounts, SSH keys, logins, machines and the daemon stay the user's.
  - **`agentyard mcp`** acts as the user, so it sets those too (all but logins), and has machines, versions, ports, results, activity, Send now, canceling and the daemon. Approvals, sign-ins and connector access stay in the app: a program shouldn't be able to give an agent the user's mail.
  - **Watching agents:** `agentyard_status` counts them by state and names those that wait for the user; `agentyard_inspect` is one agent in one look (state, open tasks, error, end of its terminal, ports, last events); `agentyard_tasks` and `agentyard_activity` are the tasks and the log. An orchestrator sees its own agents' only.
  - **The client protocol's** `agent.add` takes the kinds too.
  - **So that it doesn't happen again,** both share the arguments' descriptions (`internal/wire/addagent.go`), and a test fails when the app gets a setting the tools don't know.

- [x] **Connectors: services agents use, with the user's sign-in kept from them (2026-12-31).** agentyard has only the system. A connector is one Lua file (`docs/connectors.md`), and those people share are in a repository of their own, [agentyard-plugins](https://github.com/guptap504/agentyard-plugins): GitHub, Gmail, and Google Calendar, Docs, Drive, Sheets and Slides, each on its own so that an agent can have one and not the others.
  - **Why Lua, not MCP servers:** a script needs nothing installed, runs the same on every system, and can be held to its hosts. An MCP server is a program with the user's rights and its own copy of the sign-in. golua was picked over gopher-lua, which couldn't be stopped inside a long pattern search.
  - **Shut in** (`internal/connectors`): no files, programs or modules; limits on steps, memory and time; only the hosts it declares; a tool that says it reads can only GET. agentyard adds the sign-in to each request, and hides it if it comes back in an answer.
  - **Two MCP tools for all six harnesses:** `connector_list` and `connector_use`. A tool per service would flood an agent and need a restart at each change.
  - **The user's choice, per agent:** nothing (the start), read, ask, everything. No tool of an agent's changes it. Asking is a held task, as for approvals elsewhere; the call waits up to 2 minutes, and a later answer is typed in.
  - **Google:** the user's own client in Personal mode, a desktop app with a loopback redirect and PKCE. No review by Google, and no sign-in that ends after 7 days. App passwords and a client shared by all users were rejected: the first are on their way out, the second needs a yearly audit.
  - **The plugins repository**: a folder for each, `github/github.lua` or `google/gmail/gmail.lua`, and nothing else to keep up. Its CI checks them with agentyard's own code (`internal/connectors/publish`) and writes `index.json` and `files/<sha256>.lua` to the branch `published`. agentyard gets the index over https when the page is opened and an hour has passed (`plugins.go`, `<home>/plugins.json`), and one file when the user looks at that plugin, checked against its hash. Adding it copies it to `<home>/connectors`, and `added.json` there has the list it came from and the hash: so a newer one shows as an update, a changed one as the user's version, and nothing is replaced without a yes, since a script has the user's sign-in.
  - **An index made to last** (`index.go`): unknown fields and kinds are left out, `api` says what a script needs of agentyard, `kind` and a list of files leave room for other plugins. A clone was dropped: it needs git and gets everything. Submodules were rejected: two steps for each fix, and a repository for each plugin.
  - **Written in the app** (`develop.go`, `desktop/ui/connectors`): an editor that checks as you type, a panel that runs a tool of the text as it is and shows its requests, and `setup`, Markdown that walks the user through signing in. The page follows the file, so another editor or an agent can write it.
  - **A plugin and its connectors (2026-12-31)** (`made.go`): the user has several logins at one service, for different agents. A plugin is the script, there once; a connector is a plugin, a name and a login, and agents get connectors. So assigning stays one flat list, and each has its own access. `connectors/connectors.json` has them; sign-ins and access are by an ID that a new name doesn't change, and that no other gets after it's removed. What the user said yes to is for that ID. Without the file, each script is one connector, with its own name as the ID: what was signed in up to 0.12.0 stays. Accounts inside one connector were rejected: two lists to choose from, and an agent with one of them could name the other. The script and the index don't know about it.
  - **A key in the address (2027-01-01)**: `key { path = "/bot{key}" }`, `api = 3`, for Telegram and its like. agentyard puts it before the request's own path after the host check; answers, headers and errors are hidden before the script gets them; a redirect gets neither the key nor a Referer.
  - **Agents test the plugins they write (2026-12-31)** (`rehearse.go`, `internal/guest/plugins.go`): `plugin_check` and `plugin_try`, for every agent. They run in `agentyard guest mcp`, where the agent's files are, and not in the daemon: its scripts stay in its sandbox, and no sign-in is near. The engine is the app's own; only the network is replaced, by answers the agent gives. So a clone of agentyard-plugins and an agent is all a contributor needs.
  - **Tried** with Claude Code, Antigravity and OpenCode, and read-only from a microVM, with a stand-in service. Gmail itself by the user; GitHub only against a stand-in so far.
  - **Not there:** agents on other machines, ephemeral workers, the command line, backups.
  - **MCP servers on the web (2026-12-31)** (`mcp.go`): a plugin says `mcp = "https://…"` instead of having tools, so sign-ins, accounts, access and the editor are the same. **Add an MCP server…** finds out how it's signed in to (protected resource metadata, then the authorization server's), and registers agentyard as an app there if it may. The tools are kept per connector, as another login may have others; read or change comes from `readOnlyHint`, and what doesn't say changes. An agent gets them in short and asks for one's schema (`connector_list { connector, tool }`): Google's are 40 to 150 KB for each server. A yes is for the tool as it was shown. Scripts with it need `api = 2`.
  - **The page (2026-12-31)**: plugins in folders (`google/gmail/gmail.lua` in the repository, `folder` in the index, which older agentyards ignore), with a search and pages; the agents of a connector are chosen in a dialog with checkboxes. Three tabs (Installed, Available, On this computer) were tried in 0.12.8 and confused the user: "Installed" had the logins, and the Update button was on the third. So since 2027-01-01 the app has two words and two tabs. A **connector** is what you install (the code's plugin), an **account** is a login in it (the code's connector). Installed has a box for each connector, with Update, Add account and its script's menu at the top and its accounts under it; Available has the rest. What can be updated comes first. "Plugin" stays the word in the code, in the repository's name and in the agents' `plugin_*` tools, and agents still get accounts as `connector`.
  - **A link in Markdown has a menu (2027-01-01)**, which the user missed: open in your browser or agentyard's, copy it (`App.LinkMenu`, the terminal's own items). In a message it's the browser of who wrote it, or of the other one. A setup's text belongs to no agent, so it has no agentyard browser.
- [x] **Scheduled tasks (2027-01-01).** The user: an agent does something every night or every Monday, in a conversation that's kept, and not the main one. So a schedule is only a message to an agent or subagent at a time (`internal/schedule`, `broker/schedules.go`): delivery, starting a stopped agent, the reply, checks and approvals are a task's, and a subagent of its own is the kept conversation.
  - **The agent's machine keeps and runs it** (`<home>/schedules.json`; the broker's tick). Linked machines' are read and changed over the link, named `s-1@box` (`daemon/schedules.go`), so a server's run with the Mac off.
  - **When:** every day at a time, days of the week, a day of the month, or every 5 minutes to a week (`schedule.When`). No cron lines: nobody reads them. The time zone is the machine's own, or the user's for an agent elsewhere. Times are compared without Go's monotonic clock, which stands still in sleep.
  - **A missed run** is made once, a run is skipped while the last is under way, and after 3 failures in a row it's paused and the user told (`schedule.paused`).
  - **Agents only propose one** (`agentyard_schedule` is held for approval), for themselves and their subagents; an orchestrator for its projects. Deleting one they asked for is direct, one of the user's asks. Changing, pausing and running are the user's.
  - **App:** the Scheduled page and its sheet (`ui/scheduled`), "Repeat…" in Messages, "Next up" and paused ones on Home.
  - **In a backup** since format 2. One without schedules is still written as format 1, which older agentyards read.
  - **Left out for now:** tasks on an event (a push, a new mail), chains, and one-time runs.
  - **Tried for real:** Claude Code, agy and OpenCode, every 5 minutes and at a time of day. Two subagents counted their runs right (4 of 4), and a stop over two due times gave one run each at the next start. **Not tried for real:** an agent on another machine (the test links two daemons here), the other three harnesses, and the page in the running app.
- [x] **Chat: the user writes to their agents from Telegram (2027-01-01).** The message bus reaches outside the app: a task to an agent from the phone, and word when one needs the user.
  - **A service is a plugin** (`connectors/chatbot.go`, api 5). The user wanted no service in the core, so a script's `chat { … }` says how to sign in, listen, write and edit there, by asking or by a connection (`chat/feed.go`), and what the service can do. What's said, to whom, who may, approvals and the machine that stands in are agentyard's own (`internal/chat`), the same for all. So Telegram, Discord and Slack are three scripts, and another needs no release. A script sees what the user writes and approves, so the page says to use one that's trusted. v0.12.7 had Telegram inside, for `chat = "telegram"` (api 4): such a script has to be updated. So each bot has its name, its key, and its list of agents; what an agent may send with the bot itself is the access it always was.
  - **One account** (`Service.Pair`): a code of 192 bits in a link that only the app shows, for 10 minutes and one use; a private chat; nobody else gets an answer. Another bot's key ends the pairing.
  - **A topic per agent**, in the private chat, and without it `@name`, or a reply. One chat with names alone was the other way; both are the same code.
  - **Prompts** (`broker/prompt.go`): an answer names the screen it's to, by a hash without clocks and spinners, and isn't typed if that changed: `1` would say yes to something else. A text is pasted without Enter, which would take the choice that's marked. Ctrl-C can't be sent.
  - **Approvals** are shown in full or can't be given there.
  - **20 seconds** before it tells, as the user may be at the computer; none while they're writing there.
  - **Link previews are off:** Telegram would open an address an agent wrote.
  - **A machine that stands in (2027-01-01, `chat/stand.go`).** The user wanted a bot to run on a server that's always on. Control over a link goes only from the computer that dials to the one it dials, so a bot moved to the server for good couldn't reach the computer's agents. So the computer keeps the bot, and hands the machine all it needs every few seconds (`chat_stand`: key, settings, where the chat is). Silent for 45 s, the machine listens: same topics, its own agents, and it keeps what's for others. Before the computer listens again it asks for the chat back and merges. If the link is down but both are awake, Telegram itself ends the older listener's wait (409): the machine lets go for 5 minutes, and the computer tries again in a second. Each message is passed on once (`kept.Did`), as both may have got it. The key is a file of its own there (`secrets/stand-*.json`, 0600), gone when it's over (`connectors/stands.json` remembers whom to tell) or after 14 days.
  - **Approvals on linked machines** (`held`, `decide`), asked for with the whole message. **Commands:** `/waiting`, `/tasks`, `/changes`, `/interrupt`, `/stop`, `/restart`, `/mute`. `/interrupt` is the one place where agentyard sends a harness's own interrupt key, as the user asked for it just then (§3 guard 7); once per 5 s, since Esc twice is another key; the task fails back as "interrupted by user". All of these are calls of the link and of the user, and agents have none of them.
  - **Left out:** pictures, groups. Teams isn't settled.
  - **Discord and Slack (2027-01-01)** need no public address either. Discord is a server of the user's own, with a channel and a role per agent, so `@web` is a real mention; Slack is the app's own messages, with a thread per agent and `!` for commands, as its API adds no names to `@`. In Telegram each agent is a command too. They're connected by a code the user writes there. Both let several programs listen at once, so a mark in the chat, a message that's changed every 15 s, says who does (`attend`, `yield` in `chat/stand.go`). Only tried with stand-ins for the services so far.
  - **Marks** (`screen.Marks`): OpenCode marks a choice by its background alone, which a text loses. It's put in brackets, and is part of the hash: Enter takes what's marked.
  - **Tried** with real Telegram and OpenCode: a stopped agent started by a message, topics, a prompt answered with the arrows, and Enter on an old screen refused. There, a message outside a topic begins a new thread unless the bot disallows it, so the app says to turn on both switches; **All** shows every topic, so notices are in the agent's own.
- [x] **A start with no login asks first (2026-12-25)** (`internal/daemon/signin.go`, `internal/signin`). Before an agent starts, at every isolation level and on every machine, the daemon looks for the login it would reuse. With none, or one that's refused, expired or can't be reused, the start waits and says every place it looked in. The user signs in on that machine (the harness's own program, as them, in a terminal of its own; every agent that reuses the login gets it), or for this agent only (`mode: login` in its entry; not for Claude), or in a terminal of theirs with the command to copy. The agents that wait start once a login is there. An agent never starts a sign-in, and its screen is never read, logged or kept. OpenCode on its own provider, or with no model set, starts signed out without a question: its free models need no login.
- [x] **A repo spec applies only what the user said yes to, whoever starts the agent (2026-12-25)** (`internal/spec/hold.go`, `internal/broker/repohold.go`). What widens the agent waits: harness, looser permissions, MCP servers, image, `init`, packages, layers, more CPUs or memory, egress, ports, and windows when there's no isolation. The app asks at the start, the command line on a terminal; without an answer the agent starts with what was allowed before, and `agentyard approve <project>` shows the rest. Taking something away never waits. So §8's rule, that additions are listed before the next spawn, is now that they wait for a yes.
- [x] **The Wails app** (`gui/`, Wails v3 + React + shadcn on Base UI + wterm with the Ghostty core; spikes P15 and P18; replaced by the entry above and removed in 0.9.0). `make gui` built `bin/agentyard.app`, with the CLI inside. It was its own Go module, so the CLI stayed cgo-free.
  - **What it is:** a sidebar of agents (state, inbox, "finished since you looked", who needs you), each agent's Rex windows as tabs, and a live terminal per window that takes every key. Plus Messages, Activity (progress and the audit log), Peers (a from/to grid), add project (folder picker, detection preview, the exact mesh.yaml entry), per-agent settings, a ⌘K palette and toasts. The toasts cover a task held for you (Accept/Later, Approve/Deny on the toast itself), an agent that finished while you looked elsewhere, and one that's blocked. Navigation follows herdr: ⌘↑/↓ agents, ⌘1–9 tabs (every one, by its place in the bar), ⌘J whoever needs you, ⌘T a shell in the VM, ⌘⌫ back. On Linux and Windows it's Ctrl+Shift, so no terminal key is taken.
  - **How it drives agentyard:** `internal/cli/gui.go` exposes the UI backend (`uiBackend`) plus `Open`/`Windows`/`Shell` to the app's module, so every action is the CLI's own code. Terminals are `rexattach.Attach` with `NoDetach`, streamed to the page. Windows stay attached while hidden (8 at most) so a switch is instant, and only the one on screen holds its block (`rexattach.Options.Own`, new). Holding is how the daemon knows you're at a pane, so a terminal kept alive off screen doesn't make an agent's tasks wait for you.
  - **Fixed on the way:**
    - an agent `unknown (broker_restart)` after a daemon restart now counts as running everywhere (`tui.Running`). The daemon knows which agents are stopped, so unknown is one it adopted, and the UIs showed its live session as stopped;
    - the shadcn `CommandDialog` no longer wraps `Command`;
    - a store selector that closes over props has to be recomputed when the selector changes, not only when the state does.
  - **Checked (2026-12-18, e2e home, real VMs, Haiku):**
    - starting from the app: the template and layers build, step by step in the agent's view, then Claude's terminal opens;
    - real keys (CGEvent) in a VM shell: `uname -sm` gives `Linux aarch64`;
    - ⌘1/⌘2, ⌘↑, ⌘T, ⌘K plus typing plus Enter, with focus following;
    - a shell's `exit` closes its tab and falls back to the agent window; stop shows Start;
    - settings saved to mesh.yaml (`inbound: ask`), then a restart from the toast;
    - frontend's Claude sent backend t-2/t-3 while backend was on screen: held, the toast's Accept delivered it, and the toast went once the task wasn't held;
    - with frontend on screen and backend's terminal kept alive off screen, t-4 went in after 0.3 s;
    - Messages, Activity, Peers, add then remove a project;
    - the older-daemon banner, and its restart: the agent was adopted and its terminal reattached, with no second start;
    - the bundled production .app found its own CLI.
    - Integration: `TestITAttachLetsGo` (a let-go block isn't watched, output still flows).
  - **Added after the first round of use (2026-12-18):**
    - **No more `unknown` after a daemon restart:** adoption reads each agent's `program_status` (`driver.Rex.ProgramStatus`) and applies Claude's own record, so an idle agent shows idle and gets its tasks at once. `TestAdoptedWithoutStatus` keeps the old behaviour when there's no record; checked live (`daemon restart` kept backend idle).
    - **Closing a tab:** a × on every shell tab (shown on hover and on the active one), middle-click, and ⌘W (Ctrl+Shift+W elsewhere, so Ctrl+W stays delete-word). It calls `session.close_window` (`rexattach.CloseWindow`, `TestITCloseWindow`). The agent's own window refuses, with a toast that says to stop it instead. The Window menu is built by hand, since Wails' stock one adds Close Window on Ctrl+W.
    - **Settings in tabs, with the rest of the entry's keys:** General (agent, model, description, instructions), Tools (`permissions`: skip, default, or allow with rules, edited as chips), MCP (servers by name: a command run in the VM or a URL, with env), Access (`egress` as chips, `reads` as a checkbox per other local project, `ports`), VM (lifecycle, inbound, idle timeout, approval, CPUs, memory, setup). `config.ProjectUpdate` gained `Reads`, `Ports`, `Instructions`, `Permissions` and `MCP`, so the CLI's dashboard form keeps them as loaded. Checked live: rules, a server, a folder, two ports and two hosts typed in and saved, then a restart from the toast showed `permissions skip → allow`, the egress and `/peers/frontend`, and Claude's `settings.json` had the rules; clearing them gave back the file byte for byte.
    - **The daemon starts with the app:** if none runs when the app opens, it starts one, with the CLI inside the app (the CLI does the same for any command that needs one). A daemon starts no agents by itself; it takes back the ones still running. The sidebar footer shows "starting the daemon…", or why it failed with a Try again.
    - **Rex starts with the daemon:** the daemon starts agentyard's own Rex server (`rex server start` with its state dir and config under `<home>/rex/`, detached, owner-only socket) if none answers, and supervises it: a server that stops answering is started again with backoff (one that runs but hangs gets a grace period, then is stopped and replaced), and the broker relaunches each harness the restart ended. One server per home; a second daemon is refused. A server named with `-S` or `$AGENTYARD_REX_SERVER` is only started if it's local, never supervised. While a server is down, every event subscription waits on one shared check (at once, quickly at first, then every 30 s; the supervisor's restart wakes it), so a dead server costs one rex run every 30 s, not one per session every 2 s; the outage is logged once and shown in each agent's Activity.
    - **A restart keeps the VM** unless its template or VM settings changed (above, under lifecycle): checked live with a shell's `sleep` job surviving a restart for an `instructions` change, then a host added to `egress` giving the confirm, a new VM and the new allowlist.
    - **A lost WebGL context is replaced:** WebKit can drop a page's WebGL contexts (a window long behind others, sleep). The terminal then draws with the DOM renderer, and a new WebGL renderer takes over a second later (after three losses, the DOM one stays).
    - **A restart re-opens the session:** the app lets go of an agent's session when it restarts, and a restart is often too quick for a snapshot to see it stopped, so `restartAgent` drops its windows, shows it opening, and opens it again after. Before, a new shell after a restart said "backend isn't open".
  - **Not yet:**
    - Linux and Windows builds;
    - IME, mouse reporting and copy/paste in the terminal;
    - another host's agents' terminals (the app says to use `agentyard attach`);
    - system notifications (they need a signed app);
    - a light theme (the app is dark, as the terminal is);
- [x] **The canvas on Windows, and its frame's guard (2026-12-22; the Wails app's).** The canvas (Excalidraw in `canvas.html`, a frame sandboxed to an opaque origin) was blank on Windows.
  - **Why:** Wails v3.1.0 serves the app's files on Windows by catching WebView2's `WebResourceRequested` for `http://wails.localhost/`, with the deprecated `AddWebResourceRequestedFilter`. Microsoft documents that it raises the event only for the main frame and its same-origin iframes, so the frame's page and scripts went to the network. No Wails release or nightly fixes it (checked up to v3.2.0-nightly.20261216).
  - **Fix:** the app builds on a fork of Wails, `github.com/guptap504/wails`, branch `agentyard-every-frame` (now `agentyard-v3.2.0`, the same commit on Wails v3.2.0): v3.1.0 plus one commit that registers the filter with `ICoreWebView2_22::AddWebResourceRequestedFilterWithRequestSourceKinds` (DOCUMENT) when the runtime has it (1.0.2365.46 on), else the old call. `gui/go.mod` replaces Wails with it, and `TestWailsIsThePatchedFork` keeps it that way. The patch's tests are Windows-only and run in CI's Windows job. To move to another Wails version, rebase that commit onto its tag, push, and point the replace at the new commit. Drop the fork when a Wails release has the fix.
  - **Found on the way, on every OS:** `frameGuard` took any `x-wails-*` header as proof that a request came from the app's page. But Wails adds `x-wails-window-id` to every request, the frame's included. So a no-cors GET from the frame, with the call in the query, reached the bound methods. A sandboxed srcdoc frame wrote to an agent's canvas through `CanvasSave` on macOS. The guard now asks for `x-wails-client-id` or `x-wails-stream-session`, which only the runtime sends. Its test sends Wails' own headers on every request and fails on the old guard.
  - **Checked:** macOS dev build, throwaway home: the canvas loads, merges a scene, and the frame's own save reaches the daemon; the exploit is refused. Windows: cross-built only (no Windows machine). Linux: not run (no display on wtt). WebKitGTK's `wails://` handler gets every frame's requests, so only CORS for the frame's module scripts is in question, and macOS's WebKit allows it.
- [x] **The canvas and an editor, on demand (spike, 2026-12-22; in the Wails app, now native but for Excalidraw).** Both are tabs an agent's header has only once you open them (its ⋯ menu, ⌘K's Canvas/Editor: show/hide), after its own tab and before its shells; ⌘→/⌘← go through them, ⌘⌫ doesn't (they're the agent's tabs), ⌘W closes them (the canvas's drawing stays). Which are open is remembered per agent in the page's localStorage (`agentyard.panes`). An agent's canvas_write opens its canvas tab without taking the screen.
  - **The editor** (`src/editor/`, its own chunk, loaded with the tab; each language its own chunk): a lazy file tree of the project's folder (.git left out, dotfiles shown, folders first), files as tabs, CodeMirror 6's basicSetup with ⌘S, themed with the app's CSS variables and the terminal's palette. Open files are polled every 1.5 s while the editor's on screen: one you haven't changed reloads, one you have opens @codemirror/merge beside the disk's (keep theirs, keep yours, or save the merge). A save carries the stat it read and is refused as a conflict if the file changed since.
  - **Files go through the daemon** (`file_list`, `file_read`, `file_write`, `file_stat`, and `file_part` for any file in pieces, on the control socket; over the link for another machine's project), never the page, so a remote project and a stopped agent work the same. `internal/projectfs` keeps paths inside the folder (no absolute paths or `..`; the deepest existing part is resolved and must stay under the folder's real path; the calls go through an os.Root), writes atomically with the file's mode, and refuses files with NUL bytes, not UTF-8, or too large to travel: a file goes whole in one message each way, and a message is at most 16 MB, so its text may take at most 12 MiB once JSON-escaped (`projectfs.MaxEncoded`, counted as encoding/json writes it). Ordinary text up to about 12 MB opens; a save too large is refused, with a reason, before it's sent. They're the user's calls: no agent MCP tool or guest API has them.
  - **Links and paths open (2027-01-02).** Any link or path an agent wrote opens with a click: in a terminal (⌘, or Ctrl), a message, a result, a Markdown page, the canvas. `core.Follow` decides: pages in the browser, mail in the mail app, another app's link after a question that shows it whole, text of the project in the editor at its line, every other file and folder in the system's app for it; what would run (programs, scripts, installers, shortcuts to them) is shown in its folder instead. A path in a sandbox or on another machine never opens this computer's file of the same name: a project's file comes as a read-only copy (`file_part`, up to 256 MB, kept a week in `opened-copies`), any other only gets a word on where it is. `desktop/term/links.go` finds paths that the terminal wrapped and those that agents cut themselves, each row with an indent; `testdata/links` has the screens of Claude Code, Codex and OpenCode at four widths. Nothing says for sure whether the next row goes on with a path, so a click tries the likeliest first and takes what's there. Only a person's click opens anything: no agent tool does.
  - **Find in Files (0.9.1).** ⌘⇧F (Ctrl+Shift+R off macOS: Ctrl+Shift+F is Find, Ctrl+R a shell's history) lists the lines of the project's files that have a text, as it's typed; Enter opens the line in the editor with the match selected. `file_search` on the control socket and over the link, so it runs where the project is: the files `git ls-files` gives Go to a file (git-ignored ones aren't searched), read through the same os.Root, symlinks never followed, by `projectfs.Search`, in Go, up to 8 files at once. Plain text with smart case (capitals in the text make them count), whole words, or a Go regular expression (RE2: linear time; at most 1,000 instructions). Bounds: 300 lines shown ("more than 300 matches: keep typing"), one match a line, 240 bytes of a line, files up to the 12 MiB the editor opens, binary files and those not UTF-8 skipped, 10 seconds. Each search has the app's session: the next one, or closing the list, ends the one before it on both machines. A machine on 0.9.0 says to update it in Machines. The user's call only, like the editor's: no CLI command, no agent tool.
  - **The text's size has keys (0.9.1).** ⌘+ (and ⌘=), ⌘-, ⌘0; Ctrl+Shift+=, Ctrl+Shift+- and Ctrl+Shift+0 off macOS, where plain Ctrl+- and Ctrl+/ type a shell's undo and stay the program's. One size (the pref `terminal-size`, 7 to 32) for the terminals, and the code in the editor and in changes follows it, half a point smaller. On the canvas the keys are Excalidraw's zoom (`keys.PageKeeps`), so the menu has no accelerator for them on macOS.
  - **Not yet:** language servers and diagnostics, git status in the tree, file create/rename/delete, a push watch (fsnotify on the daemon, over the link) instead of polling, asking before quitting the app with unsaved files, a Windows or Linux run.
- [x] **The editor's git pane (2026-12-23).** The editor's side panel (right of the code since 2027-01-02, and a button hides it; its width and that are remembered, for all editors) switches between the folder and **Changes**: the branch (switch, or make one), ahead and behind, fetch, pull and push; a commit box (⌘↵, amend); merge conflicts, staged and unstaged files, each with stage, unstage, discard and open; a click shows the file's diff side by side (@codemirror/merge, read-only). Polled every 3 s while the editor's on screen.
  - **Git runs where the folder is** (`internal/vcs`, the control socket's `git_status`, `git_diff` and `git_do`; over the link for another machine's project), with that machine's git, never git in the agent's sandbox. The calls are the user's only, like the editor's.
  - **Nothing the repo names runs** (`internal/gitsafe`, shared with checkpoints): hooks, fsmonitor, filters, textconv, credential helpers and ssh commands from any config are off. What's yours (git's system and global config, which no sandboxed agent writes) is put back where an operation needs it: your name and email (by environment, so a repo's `author.*` can't win) and signing for a commit; your credential helper and ssh command for sync; your filter drivers (Git LFS) for reads and writes. A commit with no name of your own is refused rather than made in the repo's. Sync is refused when the repo's own config sets how git connects (`http.*`, `url.*`, `credential.*`, `protocol.*`, `core.sshCommand`, a remote's `uploadpack`/`receivepack`/`vcs`/`proxy`): your login would go where it says. A filter the repo itself defines stays off, so the files it applies to aren't staged, restored, switched or pulled from the pane (they'd be stored or written raw).
  - **When it writes: the agent idle, and git's lock.** Reads never take the lock (`GIT_OPTIONAL_LOCKS=0`, which gitsafe sets for every git it runs). A write is refused unless the agent is stopped, idle or errored (`waiting`, with background tasks, counts as busy), and a stale `index.lock` can be removed from the pane, after a warning. The user chose this over holding deliveries during a write or handling a half-done rebase: idle is the guarantee, the lock the backstop.
  - **Why idle matters (spike, 2026-12-23: a smolvm VM on this Mac, a smolvm VM and a gVisor sandbox on wtt; raw logs not kept in the repo).** git's lock is exclusive across the mount on all three (no double win in tens of thousands of tries), but a smolvm guest sees a file the host replaced by rename 30–50 ms late (in place: ~1 ms; gVisor ~1 ms). So two gits committing at once lost commits on smolvm (Linux: 6 of 200, staged files silently dropped; Mac: the guest's git died with SIGBUS and left a stale lock), and gVisor stayed consistent. Never write while the agent may.
  - **`core.checkStat=minimal` everywhere.** The sandbox sees other owners (the Mac's VM 1000 for your 501; gVisor 0), so with git's defaults each side's git rehashed every file after the other's and rewrote the index (100k files: 1.7 s on the Mac host, 9–19 s in gVisor). With `checkStat=minimal` (and `trustctime=false`) on both sides there's no rehash and no rewrite: agentyard's host git has it (gitsafe), and every agent gets it through `GIT_CONFIG_*` (`spec.GitEnv`, with `safe.directory=*`), for smolvm, gVisor and containers. Your own git in a project folder still rehashes once after the agent's, unless you set `core.checkStat minimal` yourself. Modes, symlinks and case agreed everywhere; status on 100k files took 0.1–0.3 s on the host.
  - **Looking at another branch or worktree (2027-01-02).** From the branch's button, which now always opens, or ⌘P: the editor shows that one's files read only, under a line that says so and leads back. At any time, also while the agent works. Switching still waits for idle. The folder's own files, and what isn't saved in them, stay as they were.
    - **How:** the calls that were there take a `look`: git's full name of a branch, here or a remote's as last fetched, or `worktree/<git's name for it>` (`vcs.Look`). `git_status` with `places` lists what there is. A branch's files come from git's objects (`ls-tree`, `cat-file`), with no checkout; a worktree's from its folder. Find a file and find in files go through what's looked at. The daemon refuses every write with a look. A machine on an older agentyard lists no places, and the app says to update it: it would answer with the folder's files.
    - **Changes** shows what the commits changed since the branch left the repo's default branch (what `origin/HEAD` says, else main or master, else the folder's branch), and for a worktree also what isn't committed. Against the default branch, and not the one the folder is on: the agent changes that, and a pull request shows the same.
    - **Worktrees** are found by files an agent can write, so the folder's `.git` must point back to this repo, and one inside the project is opened through the project's folder: a link put in its place leads nowhere. git in a sandbox writes `/workspace/…`, which is read as the project's folder. One made elsewhere in the sandbox is only there: the list says so, and its branch can be looked at.
    - **It doesn't hamper the agent (measured, this Mac).** An agent's git (commit, switch, rebase, merge, worktrees, branch -D, pack-refs, gc) without a pause for 20 s, beside four readers without a pause: 32 rounds, 0 of its commands failed, none of our reads of what was there did, no lock stayed. A plain `git status` in our place failed 55 of its commands in 12 s. `TestReadsDontGetInTheWay` holds it (`AGENTYARD_BESIDE=1m` for longer). In a repo of 100,000 files and 5,000 remote branches, the agent's status and commit took 349 ms with someone looking (450 without: noise), and 483 with two looking without a pause. There a folder takes 13 ms, a file 27, what a branch changed 106 (3,500 files), a text in every file 352; the folder's own status 324.
    - **Nothing is fetched:** in a partial clone what isn't here is said (`GIT_NO_LAZY_FETCH`), and renames aren't looked for where that needs such files. A shallow clone may lack the commit that a branch left from: the pane says that too.
    - **On Windows, to try:** without the right to make symlinks, gitsafe holds the repo's config open against writers for as long as each of its gits runs. An agent's git that writes `.git/config` just then (`git switch -c x origin/x`, `git remote add`) could fail. That's so since the pane's first version; looking adds reads, each a few tens of ms. Read in the code, not measured.
  - **Not yet:** a commit history view, stashes, tags, hunk staging, editing in the diff, git status in the file tree, per-task changes from checkpoints, a Windows run.
- [x] **smolvm only when an agent uses it (2026-12-24).** The user: smolvm shouldn't be set up on first setup, only when it's actually used. Setup still finds the hypervisor (the sandbox, and what the app says), but on a home that hasn't set smolvm up (no runtime/bin/smolvm link, or on Windows no record) it only says what an agent's first start in a microVM will do (Skip: Homebrew's pinned smolvm, else a download of its size). The broker's `VMTool` hook, before a microVM agent's template, calls `setup.EnsureSmolvm` (the daemon serializes it): it links or downloads smolvm, records it in the manifest, and the daemon puts it on its PATH and sets `spec.SetSmolvmBin` (now atomic: the Rex windows of a Rex server started before the install need its path). A home that has smolvm keeps getting the pinned version with setup, so a pin bump doesn't leave its VMs on the old one until a start. With no binary, the smolvm driver reports `ErrNoSmolvm` (also ErrNotFound): no machine, an empty list, a delete that does nothing, a create that says why; clean and uninstall already read a manifest without smolvm as "this home doesn't use it". Tests: setup (a fake Linux host and Windows), the broker (VMTool before the build; its failure fails the start), the driver with no binary. Live, this Mac, a throwaway home: setup linked only Rex and said the first microVM agent would use Homebrew's smolvm; `agentyard up` then linked it (its smolvm step), built the template and came up idle.
- [ ] **Windows CI: relay tests' Unix-socket reads time out, now and then (2026-12-24).** Twice in many runs (TestRelayCarriesHooksEgressAndPorts in run 51021271275; TestASecondGuestLeavesTheSocket in 51513269722, which passed on rerun), `ask` dialled a Unix socket on the Windows runner, wrote its line, and read neither an answer nor EOF within 10 s. In the second, the socket is the test's own echo listener, not the relay's: the code under test had done its part (the second Guest refused the taken proxy port, leaving the socket alone). So it looks like Windows AF_UNIX, or the echo helper's close there (no CloseWrite before Close), not the relay. To look into on the Windows laptop: loop the relay tests, and try echo with CloseWrite and ask reading a line instead of to EOF where EOF isn't what the test checks.
- [x] **Wails v3.2.0 (2026-12-24; the old app's, as the fork above).** The fork's one commit, rebased onto v3.2.0 as branch `agentyard-v3.2.0` (it applied as it was; v3.2.0 still calls the deprecated AddWebResourceRequestedFilter, though it now has the ICoreWebView2_22 bindings in its generated `webview2` package). The `wails3` CLI and `@wailsio/runtime` move with it; the generated bindings come out the same. `TestWailsCLIIsTheLibrarysVersion` keeps the CLI installs (CI, release, Makefile) and the npm runtime at go.mod's version, and the Makefile's wails3 is stamped by version, so an old checkout installs the new one.
  - **What v3.2 gives us:** fixes only, by upgrading: on Linux, Backspace no longer bound to the Edit role's Delete (our menu has that role, so GTK could take Backspace from the page), every window destroyed synchronously on quit, ShouldQuit asked once (Windows), (OnShutdown hooks now run on Windows when the last window closes: we use none, the service closes after Run), WKWebView no longer holding back paint while loading on macOS 26+, large events kept, a panicking runtime call rejected instead of crashing, GTK4 window position and WebKitWebView disposal, a data race in SetResizable. **Used:** its Linux hicolor icon generator (`wails3 generate icons -linuxoutputdir`): the AppImage now carries `usr/share/icons/hicolor/<size>/apps/agentyard.png` for 16–512, which desktop integrators install. **Not for us:** DisableOverscroll (Android only), WebView2 single sign-on, systray changes (no tray), Windows SetIcon, FluidUI/Constructor, `wails3 mcp`, iOS/Android. **Used too, after the user's yes:** `Mac.TranslucentMaterial`: the window's backdrop is `MacBackdropTranslucent` in `NSVisualEffectMaterialSidebar`, and on macOS (`html[data-platform=mac]`) the body and the desktop sidebar (`[data-slot=sidebar-inner]`) are transparent, so the frost shows behind the sidebar only; the main pane and the narrow window's sidebar sheet (over the terminal) stay opaque. The effect view follows the window's NSAppearance, which SetTheme sets, so it matches the theme (checked on this Mac in a debug build with its own bundle id: dark #282828 where the old sidebar was #171717; light near white).
  - **The AppImage adds itself to the app menu** (the user asked whether it did: it didn't). AppRun, after the copy, writes `$XDG_DATA_HOME/applications/agentyard.desktop` (Exec, quoted per the Desktop Entry spec, and TryExec at the copy in `agentyard/app`, which the self-updater keeps current, so the entry outlives the AppImage) and the hicolor icons into `$XDG_DATA_HOME/icons/hicolor`, only when they differ, then `update-desktop-database` if there is one. A failure there never stops the app. Checked on wtt with a fake AppDir: a home with a space, the entry's Exec runs the copy, a second launch rewrites nothing. An AppImage integrator (AppImageLauncher, Gear Lever) may add a second entry of its own.
- [x] **The built-in versions, moved to the newest (2026-12-29).** smolvm 1.45.1 → 1.46.4, gVisor 20261214.0 → 20261229.0, OpenCode 2.6.7 → 2.7.0, agy 1.6.4 → 1.6.5, and for new projects Rust 1.101.0, uv 0.14.0 and Miniforge 26.11.0-0; the checksums are each publisher's own. The others already were the newest. Not tried yet: no tests ran with them, and OpenCode 2.7's config, plugin and session ids are only known from 2.6.
- [x] **smolvm 1.45.1 (2026-12-24).** The pin moves from 1.42.0 (checksums from the release's checksums.sha256). agentyard uses only smolvm's CLI, so 1.43's exec-as-the-machine's-user (an API change) and the new opt-in flags (`--enforce-sni`, a listen address on `-p`) change nothing; pack_seed.rs, whose hash the driver copies, is unchanged, and the pack format only gains an optional field.
  - **1.45 won't pack, or make a machine from, a policy that reaches the host.** Templates were closed with `machine update --outbound-localhost-only` (P8), which allows 127.0.0.0/8: `pack create` now fails ("a pack cannot grant access to this host"), and `machine create --from` a pack made that way does too. Templates are now closed with `--no-net` (checked against 1.45.1: an instance's `--allow-host` still opens just its hosts; one with none has no network).
  - **Old templates are built again, VMs aren't.** A build writes `.<hash>.closed` beside the pack (template.ClosedMark), and a pack without it isn't cached, so it's built again at the same path once. The hash and path stay, so the instances' labels do too: an existing VM is just started (it never reads its pack again). A format bump would have recreated every VM.
  - Live: wtt (KVM) — a v0.8.2 agent (smolvm 1.42.0) started with 1.45.1 as it was; a new VM from its old template failed until the rebuild; after the one rebuild the VM was started, not recreated, a new one came up from it, and egress allowed only its hosts. This Mac — setup took Homebrew's 1.45.1, a fresh template built, the agent came up idle. Windows untried (the laptop was off).
  - The CLI tests' fixture now gives smolvm a data dir of its own: TestBuildCached, whose fake template lost its cached status, ran a real build with the smolvm on PATH in the default data dir (it created and deleted its build machine).
- [x] **Light mode (2026-12-24).** The app was dark only (main.tsx forced `.dark`). Now System (the default, live), Light or Dark: lib/theme.ts keeps the choice in localStorage, an inline script in index.html applies it before first paint, and `Svc.SetTheme` gives the window its background and macOS appearance and keeps a copy for the next start (gui/appearance*.go).
  - Terminals (a light palette, term/theme-light.json: every ANSI color ≥ 3:1 on white, text 14.6:1), the editor (colors from CSS variables, restyled in place), the canvas, toasts and ~100 dark-only status colors follow it. "Dark terminal in light mode" keeps terminals dark (off: the user wants them to follow the theme wherever they can).
  - Open terminals' Rex gets the new colors mid-attach (`rexattach.Options.Retheme`, `Svc.ThemeTerms`), so bat, delta and neovim asking again get them. TestITAttachRetheme (real Rex) fails without it.
  - Not done: Windows and Linux title bars follow the OS, not the choice. On Windows, whether ConPTY passes programs' color queries to Rex is untried (the laptop was off). Not tried in the running app.
- [x] **Tabs run in the login shell, and print what they run (2026-12-24).** A tab's command ran straight from `smolvm machine exec` / `docker exec` / `runsc exec` (no profile: nvm, conda, the tool layers' PATH missing), sandbox shells were always `/bin/bash -l`, and an unisolated tab used the Rex server's `$SHELL` (a systemd-started daemon: `/bin/sh`). Now one POSIX script (spec/tabshell.go) finds the account's shell where the tab runs (getent, /etc/passwd, dscl, $SHELL, /bin/sh), and runs a command as `$shell -l -i -c` (interactive too: ~/.zshrc and ~/.bashrc are where nvm and the like set PATH) after printing `$ <command>`. Quoting means the same in POSIX shells and fish. Windows: no login environment to load; `agentyard guest launch --echo` prints the line.
  - Agent command tabs get Rex's `--keep-open`, as the tool description already promised. agentyard_open_tab's description says the tab prints its command (so no echo of the agent's own), and asks the agent to start a background monitor on the tab with agentyard_read_tab where its harness can (the user checked that a monitor can call it).
  - Live on wtt (smolvm): the tab printed `$ sh tabprobe.sh 'it'\''s a $HOME; test'`, ran under the passwd shell with the tool layers on PATH. Not tried live: gVisor, containers, rex: vm, Windows.
- [x] **A sandboxed agent's output can't have Rex open files here (2026-12-24).** The kitty graphics protocol can name an image's file or shared memory instead of sending it, and Rex, outside the sandbox, opened what the program inside named; Rex 1.0.1 showed no setting against it. Sandboxed windows (smolvm, gVisor, dev containers) now run through `agentyard guest window` on the host: a terminal of its own for the sandbox's exec, whose output passes `internal/ttyfilter`. A refused command becomes one that fails, so Rex itself answers and programs send the data instead. `rexattach` filters too, for your own terminal and the app: a remote host's or an in-VM Rex server's stream isn't trusted, and Rex sends a file's image on as data, so nothing is lost.
  - **Not filtered:** unisolated agents' windows and host tabs (their programs can open the files themselves; but printing a file an agent wrote, in a host tab, has the terminal read it as it would anywhere). Windows opened before the update, until the agent restarts.
  - **Windows hosts (2026-12-24).** `guest window` gives the sandbox's exec a pseudo-console of its own (`internal/sys`, `console_windows.go`), hosted by the OpenConsole.exe beside Rex, the one Rex runs the window itself in. OpenConsole 1.25 passes a program's output and a terminal's input on byte for byte. Windows' own conhost (26100) redraws the screen and drops every image command, good or bad: it's only for a Rex with no OpenConsole.exe, and still filtered. There is no unfiltered form left (`spec.FilterWindows` is gone): with no console, the window fails.
  - **Rex on Windows, unfiltered:** it opened (and for `t=t` deleted) host files in its temp folder, as elsewhere. Rex 1.0.1 made no connection for UNC paths (`\\host\share`, `//host/share`, `\\?\UNC\…`, tried against 127.0.0.1 only), so no login hash left that way; the filter keeps those commands from it whatever a later Rex does.
  - **Checked on Windows 11** (a stand-in for the VM's exec): `TestWindow*` in both consoles, and `TestWindowRex` against a throwaway Rex (217 of 609 forms opened a file without the filter, none with it). 10 MB of output: 0.35 s with it, 0.23 s without; a window opens 40 ms later. Not tried: a real microVM there.
  - **Checked:** a smolvm VM and a container against a throwaway Rex; `AGENTYARD_IT=1 go test ./internal/cli -run TestWindowRex` (fixed and random forms, with and without the filter); `go test -fuzz FuzzFilter ./internal/ttyfilter`. gVisor by its command line only. 10 MB of output from a VM took 7 s instead of 5.5 (smolvm's exec sets the pace); 0.08 s instead of 0.03 with no sandbox.
- [x] **The editor's ⋯ menu and keys (2026-12-23).** The editor had no menu, and only ⌘S was written anywhere in it. Now a ⋯ menu beside the file tabs has every command (file, edit, find, lines, folding), the ⌘/ sheet has editor sections, the empty editor lists the main keys, and the status bar shows line and column (a click: go to line).
  - **One source for the keys** (`editor/commands.ts`): each command's key is read from the keymaps basicSetup installs (`defaultKeymap`, `searchKeymap`, `historyKeymap`, `foldKeymap`) for this platform (`mac`, `win`, `linux` over `key`; a key with ⌘, Ctrl or Alt over a bare F3), so neither the menu nor the sheet can drift from what the keys do. The sheet loads that list when it opens, so CodeMirror stays out of the app's first load.
  - **A key the app takes first shows as none** (`appTakes`: `actionOf`, the sidebar's key, and `editorKeeps`, the ⌘F and ⌘/ the editor keeps on macOS, now in keys.ts for Notify too). On Linux and Windows that's Ctrl+Shift+K (delete line) and Ctrl+Shift+L (select every match): menu only there. The native Edit menu has only undo, redo, cut, copy, paste, delete and select all, which don't clash.
  - Checked: every command's key printed for macOS, Linux and Windows user agents against CodeMirror 6's keymaps. Not tried in the running app.
- [x] **A stop while an agent starts cancels the start (2026-12-23).** Seen on this Mac: a stop during a new agent's template build said "stopped: its VM wasn't running", the build went on, a restart meanwhile was refused ("try again once it's up"), and 50 s later the agent came up, after being stopped and removed. Each start now runs on its own context (`spawnCancel`):
  - A stop while it starts cancels it (`cancelStart`); once the start has ended, cancelled or up just before the cancel came, the stop runs as any stop does (its window, VM and session go, its open tasks fail back). It runs in the spawn's goroutine after the lock, so the pump can't start it again in between.
  - A restart while it starts cancels it and restarts; a start after a stop's cancel starts it again (`cancelRestart`, `cancelUp`). Such a cancel isn't a final event, so `agentyard up`, `restart` and the app follow the next start to ready.
  - A cancelled start is no failure: nothing is retried, and the message it was starting for is queued again (a stop then fails it back, a restart delivers it). The template build already deleted its build VM with an uncancelled context; smolvm calls now have a 10 s `WaitDelay`, so a killed smolvm whose VM holds its pipes can't hang the cancel.
  - **Tests:** fakes with a build held open (`fake.Templates.Hold`): stop, stop with a task, restart, stop then start, and a start that won the race. All five fail on the old code. **Live on wtt** (KVM, throwaway home and smolvm data dir, fake key): a stop during the template VM's first boot answered in 0.4 s and left no VM; a restart there came up idle, with the waiting `up` and the `restart` both exiting 0; stop then start came up once.
- [x] **A launch that dies says why** (`internal/broker/launchfail.go`). When the harness exits before SessionStart, or start_timeout fires, the broker reads the agent's window (`screen.Text`) and keeps its error: it ends the start's progress (`its window shows: …`), shows as `error (start_failed)` with `start_error` in status, list and the UI, and goes in the audit log (`the agent exited at launch: …`). Such a start isn't retried until asked; a message waiting for it backs off like any failed start, so a launch that always dies doesn't loop. The dead window stays for `agentyard open` and is closed at the next start.
  - **smolvm's broken exec** (`run interactive: File exists (os error 17)`): seen on a VM whose persistent container had ended while the VM ran on; every interactive exec fails until the VM restarts. The broker restarts the VM once and starts the agent again in the same start. smolvm 1.41.4 normally cleans this state itself ("main container not running, cleaning up stale state"); the failing case wasn't reproduced on demand, so the recovery is covered by the broker tests only.
- [x] **A start that fails on another machine says why here (2026-12-28).** An open of `agent@host` first asks for its start, then opens it, and the far daemon's open didn't count a start that somebody else had asked for as its own: it waited five minutes and said "didn't start within 5 minutes". It now ends with the start it waits for, and with the harness that dies at launch before its window is seen.
  - **Same words, plus the machine** (`broker.OnHost`): what another daemon says of its agent is put as it reads here: `agent@host`, "this computer" is the host's name, and a command that only works there says "on host, …". Used on the answer, the card's `start_error`, the steps, and a waiting task's note, so an older daemon there is covered too.
  - **The steps carry what to do** (`hint` and `reason` on the link's steps). The whole error stays in that machine's log.
  - **A start that's tried again by itself** keeps its reason in `start_error` too, with the state still `stopped`: `status`, `list`'s table, the agent's row and its page show it, here and there. A waiting task's note has it as well.
  - **A dropped link isn't a failed start:** `up` and `restart` say that the link is down and wait; once it's back, the agent's state says how the start ended. An older daemon that gives no reason gets none made up.
- [x] **Tool layers** (`internal/layer`, P13, P14). Claude at its pinned version and the toolchains `detect` proposes (Go, Node, pnpm, yarn, Rust, Python, uv) are read-only shared folders under `~/.agentyard/layers`, not template content (§2.1). `agentyard detect <project> --apply` moves an older entry's own `curl` lines to layers. `spec` shows each layer and its fill, `build` and `up` say what's filled and what's missing, and `clean` removes unused ones.
  - **Live run (e2e, Haiku):** the cold build (template, then Claude, then Go) took 93 s. The second project needed nothing (0.02 s). `up` reached idle in 1 s, VM creation included. Inside the VM, Claude ran `go version` from the layers, and a login shell had both on its `PATH`. 17,390 Go paths came through the Mac's virtiofs unchanged.
  - **Not yet tried:** `rex: vm` (its login drop keeps the environment, so `AGENTYARD_PATH` should survive), pnpm and yarn fills, an x86_64 host, and Windows.
- [ ] **The Microsoft Store's package (2026-12-29; public in the Store since 2026-12-31, and the main Windows download since v0.12.7)** (`internal/store`, `desktop/packaging/store.go`, `desktop/packaging/windows/store/`, `.github/workflows/store.yml`; `docs/microsoft-store.md` has the steps and the listing's texts). An MSIX of the same files as the setup. The Store signs it, so Windows doesn't warn about it.
  - **What a package changes:** its folder is read-only, has the version in its name and goes at an update, with every program that runs from it. What packaged programs write to AppData goes to a private place that the user's other programs don't see.
  - **The command runs from a copy, `~/.agentyard/app/agentyard.exe`**, with the Linux builds beside it. The app makes it, and so does the package's own `agentyard.exe`, which an alias puts on the PATH and which only passes on to the copy. The alias is an extension of the app's own entry: the Store refuses a second one that isn't in the Start menu (a "headless app"), and a logo that's only there in sizes, without a file of the manifest's plain name. The daemon, hooks and MCP entries name that one path. An update moves the running program aside, as the setup does, so the daemon and agents live on, and the new version's first start replaces the daemon. A packaged program's children are outside the package by default (Microsoft's `PROC_THREAD_ATTRIBUTE_DESKTOP_APP_POLICY`), so agents and their tools use the real AppData.
  - **Updates are the Store's:** MyGo's updater isn't loaded, Settings says so, and Check for updates opens the Store. The app asks Windows to open it again after one.
  - **Uninstalling runs nothing of ours.** The daemon asks Windows once a minute whether the package is still there; after three noes it runs `guest uninstall`, which stops everything and keeps the data. To delete that too, Settings › Removing agentyard does it before the uninstall. With the setup's agentyard also installed, the agents run on.
  - **Both kinds on one computer** share the home, the daemon and one window: the second to open brings the first to the front. The Store's alias should win on the PATH: its folder is there from the start, and the setup adds its own at the end. The setup's uninstaller stops the agents of both.
  - **Decided:** the version is ours with 1 added to the first number (the Store refuses 0.x, and only takes higher ones); pre-releases aren't sent; the workflow is one of its own, so it can't fail a release; it signs in with GitHub's OIDC token from the `store` environment, so there's no secret.
  - **Run here (macOS):** the unit tests, the package's folder with its manifest and logos, and vet for Windows. **Not run:** all that needs Windows: `makepri` and `makeappx`, installing, the alias, the copy while it's in use, the update, the uninstall, both kinds at once, and the upload.
- [x] **No console windows on Windows** (`internal/sys`, `proc.go`). Every child process starts through `sys.Command` or `sys.CommandContext`; a guard test (`internal/sys/guard_test.go`) fails on any `exec.Command`, `exec.CommandContext`, `exec.Cmd{}`, `os.StartProcess` or `syscall.StartProcess` elsewhere.
  - **The rule:** a child gets `CREATE_NO_WINDOW` only when this process has no console (`GetConsoleCP` fails: the app, a detached daemon). A process with a console (a terminal, ConPTY, the daemon's hidden one) passes it down, so `attach`, a guest launch and a login stay interactive. Flags a call site already set are kept.
  - **The daemon** now starts with `CREATE_NO_WINDOW`, not `DETACHED_PROCESS`. A detached daemon had no console, so each console program it ran (rex, smolvm, PowerShell, git, wsl) opened a window of its own. With a hidden console, its children share it.
  - **PowerShell** host installs run with `$ProgressPreference='SilentlyContinue'`. Never `-WindowStyle Hidden`: it hides a console PowerShell shares with you.
  - **Not yet checked on Windows:** Rex's own autostart and `rex server start` (what Rex spawns is Rex's own).
- [x] **Downloads show their bytes.** A progress event may carry `bytes: {done, total}` (total 0: not known). Ticks are info events, at most 10 a second, and on each whole percent; the hub keeps none in its history, and the wire omits the field when it's nil, so older readers see no change. The link passes it on (`StepParams.Bytes`).
  - **Real numbers:** smolvm, Rex, gVisor, the devcontainer CLI and Node (setup's fetch, against Content-Length), gVisor image pulls (the registry transport, against the layers' sizes), app updates, and a harness's pinned host install (its adapter gives `HostInstall.Download`, a glob of where its script downloads, and `Package`, the URL a HEAD sizes).
  - **No numbers (an indeterminate bar with the step):** VM image pulls and template builds (smolvm 1.42 prints none), devcontainer and docker builds, Claude's own installer, layer fills inside a VM.
  - **CLI:** on a terminal, one line per download, redrawn with `\r` ("34% downloading smolvm 1.42.0 — 16.5 MB of 48.3 MB · 4.1 MB/s · 8s left"). Piped, the output is as before; `--json` adds the bytes to each tick.
  - **App:** shadcn's Progress (Base UI) in an agent's start steps, the first start's setup, adding a machine, and an update's download.
- [x] **One stop: `agentyard down`, the app's Stop agentyard… and the Windows uninstaller** (`internal/cli/uninstall.go`, `stopAgentyard`). It stops every local agent with its VM or sandbox, then the daemon, then agentyard's own Rex server through the `StopOwnRex` hook, which the daemon's own Rex server sets. It never stops a Rex server agentyard didn't start. Agents on other machines keep running. It sticks: the daemon leaves `agentyardd.stopped` in the home, and until someone starts agentyard nothing else does: not the app (its pages open agents that run and start none, `OpenRunning`; it says agentyard is stopped and offers to start it), not another machine's `link --autostart`. A daemon that died has no such file, and the app starts it again.
  - **App:** Stop agentyard… is in the app menu (File on Linux and Windows), the palette and the sidebar footer, separate from Quit. It lists the agents that stop, the open tasks that fail back as "stopped by user", and the agents elsewhere that keep running. It shows each step, then quits. There's no stop for another machine's daemon: the link has a stop for one agent but not a daemon-wide one.
  - **Windows installer** (the Wails app's; now only the uninstaller does this, and an install over an old one leaves the agents running)**:** before it touches any files, the installer runs `agentyard guest uninstall` without a window. That command quits the app, stops cleanly, then ends what's left of agentyard's own: the daemon's pid, this home's VMs, and this install's agentyard.exe (Toolhelp, by image path). It has a timeout. Interactively it lists the running agents and asks first; with /S it just stops them. An upgrade stops agentyard the same way, instead of failing with "agentyard is running". The unticked "Also remove agentyard's data" adds `--purge`, which removes only a folder that is an agentyard home.
  - **Checked live on macOS** with a throwaway home, its own Rex server and a stub harness: the dialog listed the agent, showed "demo: stopped", "daemon: stopped" and "agentyard stopped", and the app quit. The stub's process was gone, and the Rex server it hadn't started kept running. `guest uninstall` and `--purge` behaved the same from the CLI. Not yet run on Windows (needs makensis, and a Windows machine).
- [ ] Codex harness, `agentyard move` (needs a Linux host), Windows on arm64.
- **Checked with real Claude (haiku) on 2026-12-18**, through the A2A endpoint with curl as the outside client:
  - **ephemeral backend:** a worker committed and landed `agentyard/t-2` in 29 s, with its tests passing. Your checkout stayed on main, and the VM and clone were removed.
  - **pause / kill / resume:** the task was held as `paused`, kill cancelled it, and no worker started after resume.
  - **rollback:** the preview was clear, and a worker's task points at its branch.
  - **idle_timeout:** an on-demand agent stopped at exactly 60 s.
  - **lead orchestrator:** it split one request into backend and frontend tasks, and both committed with passing tests (49 s).


### A first task waits for the sign-in (2027-01-02)

Found by trying all six harnesses with no login: Copilot, OpenCode and pi show their input box all the same. agentyard took them for idle, and the first task, given at launch, was dropped (Copilot) or failed.

- An agent that begins at its sign-in (`Config.AtSignIn`) isn't started with a task. It stays in the queue, and the agent is blocked (`sign_in`), which notifies the user, whatever its harness's status says.
- That ends when its own login is seen (`HostLogin.Own`, looked at every 9 s), or when a prompt of the user's goes through. A harness that can't say whether it has a login isn't held.
- Seen with Copilot 1.0.129 and a made-up login. Not kept over a restart of the daemon: an agent that's adopted while it's at its sign-in goes by its harness's status again.

### Repositories of the user's own (2027-01-02)

The user: "it is important for people to be able to point to their own plugins and harnesses repo". The environment variables did it only for who starts agentyard from a shell.

- **Beside agentyard's own, not in place of it**: each kind has a list of repositories, asked at the same time, the user's first. The first that has a name gives it. agentyard's own can be turned off. Priorities or a choice for each plugin were left out: the order does it.
- **What a repository is**: GitHub's `owner/name`, which is the list on its branch `published`, as the repositories' own workflow writes it, so a fork works as it is; an https `index.json`; or a folder. Private ones came later, over ssh (below).
- **Which one a plugin is from is part of what's in use** (`Plugin.From`, `Release.From`). Version numbers of two repositories say nothing about each other, so one from another repository is newer whatever its number. One that can't be reached keeps its place, by what it had: an hour without a network mustn't swap a company's harness for the public one.
- **Harnesses move by themselves, after their try, and connectors when the user says so**, as their updates do.
- **Linked machines** got the harnesses' repositories with the list. Since the machine pages (below) each has its own, and what it was told became that.
- **Only the user's**: no agent's tool adds or removes one. An environment variable is still the one place for all, and the app then says so.

### NATS carries the messages (decided 2027-01-02)

**Why:** NATS's message keeping is proven at a scale ours never will be, and a central agentyard server for several people is planned. Nobody else uses agentyard yet, so the wire changes at once: no old and new side by side.

**Trial (nats-server 2.15.4, nats.go 1.56):** two daemons, each with a server of its own, one reaching the other through a pipe only. Killed at random about 420 times while 20,000 messages went: none lost, none twice, and in order with one in flight. No port open. A kept message costs 4 ms (synced to the disk), the server 68 ms at the start and 3 MB; the binary grows by 14 MB. It builds for Windows. Open: with about 5,000 waiting, catching up took 14 s and more.

**What changed, and what didn't** (built 2027-01-02)
- `internal/bus` is new: the server inside the daemon, its store in `<home>/bus`, who may connect and what each may do.
- `internal/link` kept its name and what the daemon calls (`Manager`, `Local`), and was made anew on the bus: `session.go`, `outbox.go`, and the versions, acks and window of `proto.go` are gone; `store.go` is only what was answered, and the host ids.
- `internal/broker` stays: when a message is typed into an agent, and that it arrived there, is agentyard's own. So are starting agents and everything else it does. New there: what the link brought is on the disk before its answer goes, and a task that the daemon died on before it was queued is sent after its next start.
- ssh stays what connects two machines: `agentyard link --stdio` pumps bytes into the daemon's link socket, whose connection is handed to the server (`InProcessConn`). Nothing listens on a port.

**How it works**
- **Each daemon has a server, and the one that dials is a client of the other's**, over the pipe. Both send and take the same messages over that one connection. Neither server needs the other to be there. It doesn't reach the other's streams: the client library would need rights there that say nothing about whose messages they are.
- **A short hello comes first**, in lines of JSON, as a login shell may print what it likes before NATS's first line, which has to be the very first its client reads. Both say who they are, and the dialer gets a ticket for the server, good once. Both must run the same version of the link.
- **Names say for whom and from whom, by host id:** `to.<to>.<from>.<what>` is kept by its sender until it's answered (task, cancel, reply, kill); `now.<to>.<from>.<what>` is for now (cards, progress, start steps, pings) or is asked and answered (control, login, browse). The server lets a host write only names with its own id as the sender, and read only those for it. An answer goes only to a name of the one that asked.
- **A kept message is in a stream of its sender's server** (`out-<host>`, by the host's name there, as its id isn't known before the first link), until the receiver has done it and answered. Up to 256, or 32 MiB, are on their way at once; only those about one task wait for each other, and a kill waits for its trace's. "Busy" has it sent again after 0.1 s, then more and more slowly, up to 2 s. Answered ones leave the disk together: that, and not one at a time, is what made the trial's catching up slow.
- **The answer comes back at once, and isn't a second kept message.** It's recorded for good in the receiver's database, with the sender's id and the message's key, before it goes. If it's lost, the message comes again and gets the same answer. So NATS's own window for doubles isn't used at all.
- **A message that the daemon dies of** is begun three times, and then refused: it would keep all others from it.
- **Cards** are messages too, and not a key-value bucket, which would need the streams: all of them at each link-up, then each that changes. They come in order, so they have no versions.
- **Logins never touch a stream.** They're asked and answered only, so nothing of them is written to a disk.
- **Of two hosts that dial each other** the link dialled by the one with the smaller id stays. The other dials once more to show that it can, so both may open the other's agents.
- **A host that's renamed in mesh.yaml** gets what was kept under its old name, once it links.
- **A dead link** is told by the bytes that arrive, as before, and not by NATS's own pings: those wait behind a big message. Three seconds without one, counted by ticks, so a computer that slept has missed none.

**The store**
- Every message waits for the disk (`SyncAlways`, which has to be the server's own option: the streams don't look at JetStream's).
- **Limits:** 256 MiB and 100,000 messages for a host. Tasks are refused at three quarters of that, and their sender is told; how earlier ones ended still fits. Nothing is dropped for its age.
- **A full disk, or one that fails:** NATS doesn't answer a write that failed, and refuses all later ones. Its log tells us; what's sent is refused with the reason, links and everything for now go on, and the store is opened again once it can be written.
- **A damaged store:** NATS cuts off what it can't read and doesn't say so, and with its index there it doesn't even look. So the index is deleted before each start, and a copy from before is compared with what there is after: if anything is missing the copy is kept (`bus.damaged-<time>`) and it's said. The number of messages at the last stop tells a file that's gone altogether.

**Numbers** (this Mac): a kept message costs 4 ms and more, by how busy the disk is; 3,000 waiting are caught up with in 1.1 s; a silent line is noticed in 3 to 4 s; the binary grew from 43.3 to 57.2 MB.

**Not covered:** the receiver's database waits for `fsync`, which on a Mac isn't the disk itself: a power cut in just that moment can lose what it had answered.

**For the central server later:** the same names and the same bus, with the daemons as clients over TLS, a key for each machine, and an account for each team. Nothing now may assume that the two ends are one person's, or that there are only two.
- **One program with NATS inside, and daemons as plain clients** that queue in their own server while it's away. Not leaf nodes: in the trial they caught up in 42 s where clients took 5, and took three times the memory.
- **A key for each machine,** checked by our own Go code. The company's sign-in (OIDC) adds a machine, for that key only, and is asked for again every so often: OIDC doesn't say when somebody leaves.
- **The server checks which machine may send what to which;** which agent may message which stays with both daemons (`peers`), as a daemon speaks for all of its agents. Only the server's own program may make readers of a stream: NATS doesn't check where they deliver.
- **One message on its way at a time** for each receiver keeps the order, and is fast enough (1,000 waiting: 5 to 6 s after the server is back). Ids there begin with the sender's, as the senders share a stream. Cards stay in memory.
- **Messages are signed from its first day,** with sender, receiver, kind and id outside the body, so that sealing them can come later. Until then whoever runs the server can read them. Logins are lent over ssh only, never through it.
- **One machine with a backup first,** three when a customer asks (a leader lost: 50 to 75 ms without one).
- Measured with 30 daemons and 300 agents: 55 MB. Not tried: slow networks, days of running, three servers apart, a real company's sign-in.

**Must hold:** nothing lost or doubled whoever dies when; a full disk or a broken store says so and never keeps the daemon from starting; a dead link is noticed in about 3 s; a computer that slept goes on; Windows, Linux and macOS alike.

### Reliability tests (agreed 2027-01-01)

In this order: timing on a fake clock, and starts that are interrupted; the coding agents' screens against the stand-in model; fuzzing what a harness's script is given; TLA+ models of message delivery and of the standby. Not Lean, nor Bombadil.

**Interrupted starts:** an agent is never left in "starting", and never "stopped" or "unknown" while it runs. Every step of a start is cut by a stop, a restart, a second start, the daemon ending or being killed, its sandbox or Rex dying, and all at once: on stand-ins for every isolation (`TestInterruptedStarts`), and for real (`TestStartCuts` in `desktop/uitest/matrix`). Found so far, by the real ones:
- **The daemon killed as the start's hook came:** the agent stayed unknown. What no daemon took is read from its spool when it's adopted.
- **The app's "open" cut off by a restart** wasn't made again.
- **A folder that a shell still wrote to** couldn't be deleted. It's renamed first, so that nothing finds it.
- **Started again while a stop was still ending its start:** it stayed stopped.
- **A hook in the daemon's first moments:** the agents' sockets were open before the records were read, so it overwrote its agent's, which then counted as stopped; a message sent then got an older one's id. The records are read first now.
- **An agent's program died and it was started again within a moment:** the app kept "This window's connection ended" over the old window, as it never heard of a stop. It looks for the agent's new session by itself now.
- **agentyard restarted as the app opened an agent:** the closing daemon answered "context canceled", which the app showed and stayed with. It answers nothing then, so the app knows to ask the next one.
- **What an agent said while agentyard restarted was thrown away:** a daemon that ends in order takes its agents' sockets with it, and a hook that found no socket took itself for one outside agentyard. An agent that got ready in that moment stayed "unknown" until somebody typed to it. Where there's a state folder the hook is kept now, as after a crash.
- **Rex restarted as the app asked for an agent's session:** the page stayed with "session not found" though the agent was up again a moment later. The app tries a running agent again a few times, and once more when it has started.

**The border around the scripts:** `TestChains` calls a script's functions in any order, 1–2 million calls in 40 s, and looks for the login in all the script sees, asks for and runs; nine ways of breaking the seal on purpose are each found by it or by the tests beside it. `TestBrokenLogins` gives the real scripts login files that are wrong in any way, and `TestBrokenScripts` loads scripts that are damaged. Found and put right: a service's answer could be run as a command (`h.run`, `h.value`), past the commands a script says it runs; and a token standing where a date belongs was in the error. None of the six scripts did the first. Not reached: a login in a database (OpenCode's), which its own tests in agentyard-harnesses are for.

**The machine that stands in:** `TestHistories` has a computer, its standby and the link between them sleep, be killed, restart, be cut off and lose answers in any order, on the real code with a clock of its own, while the user writes. Afterwards the computer alone listens, and each message got to its agent once. It found one wrong: with the link back, the computer gave the standby's agent what it had kept before it heard that the standby had done so. It waits for that word now, up to 45 s (`unheard`). `AGENTYARD_HISTORIES=300` tries others. This does on the code itself what a TLA+ model would do on a copy of its design.

### Who changes what, and who has gone quiet (from pi-mesh, built 2027-01-02)

- **Agents in one folder reserve the files they're about to change** (`files_reserve`, `files_release`), and are told who has one. All or nothing, 100 at most, and given back when the agent stops or has rested for 5 minutes. It's an agreement: nothing is blocked.
- **"Working, silent":** an agent at work that no event came from for 15 minutes is marked, with the tool it's in if it's in one. Not while it waits for another agent's answer.
- Both show for agents on other machines. Reserved files only on the machine of the agents' owner: file names say what somebody works on.

### A page for each machine (agreed 2027-01-02)

The user: a clearer picture of each machine, a Telegram bot on a server rather than the laptop so that no message is lost, and "why do scripts and repos need to be shared? a machine can have access to an internal repo with proprietary connectors."

- **Settings are the app's own things. A machine has a page of its own**, opened in the sidebar: Overview, Coding agents, Connectors, Programs. ☰ › Machines lists them all. No picker of machines on the page: the sidebar is that. The machine's ⋯ in the sidebar (a right click too) has Add an agent…, Settings and Shell. Its Shell is a view of its own: a shell isn't a setting.
- **Nothing is shared between machines:** versions, scripts, repositories and connected services are each machine's. Telling the others at each link-up is gone (`follow_harnesses`), and with it the question of whose choice was the last. What was chosen before stays on each machine, and repositories it was told of became its own. "Use on all machines" copies one choice once.
- **The machine does it itself.** The app's daemon passes `harnesses` and `connectors` calls on over the link, for a machine that it dials; a machine that was dialled can't ask back. An older agentyard is said to need an update.
- **A machine says what it has** (`harness.Offer`, in its `machine` answer), with what each coding agent can do there. Its page and the form for a new agent go by that, not by this computer's list. The form offers this computer's too: the machine gets one with the first agent there that is one. This computer's login is looked up for the machine's coding agents, also for one that isn't on the list here.
- **Signing in to a service on another machine** uses the browser of the computer the user is at. The service sends it back to that computer's `127.0.0.1`, whose daemon passes the answer on. The sign-in's secret half (PKCE) and what comes of it never leave the machine the account is on.
- **Private repositories over ssh:** the machine gets the branch `published` with its own key, from any git server. Git keeps it in a bare clone under `<home>/repos`: nothing is checked out, and no hook or filter of it can run. Every script is still checked against the list. ssh never asks (`BatchMode`): a server it doesn't know, or a key with a passphrase and no agent, is said in words, with what to do. agentyard sees no key. A GitHub app or a token was the other way: more to set up, and only for GitHub.
- **The shell** is one of the machine itself, in no agent, with tabs, and goes on when the app closes. It's the user's alone.
- **Accounts live anywhere.** An agent on any machine uses an account where it is: the call is made there, and the sign-in and the script stay there.
  - **The user gives access where the account is**, with the same four levels. An agent of another machine is `web@laptop` there. When an agent is gone, the computer that dials both says so, and the next of its name starts at nothing.
  - **Who asks whom:** a machine asks any it's linked with, whichever of them dialled. Two servers aren't linked with each other, so the computer that dials both passes it on (one step, no further). A machine speaks for its own agents alone, and only the computer that dialled it may name another's.
  - **Names:** the agent sees `work mail@devbox`, always with the machine, so that a name never comes to mean another account when one is added.
  - **"Ask me first"** asks on the agent's machine, whose task it is, with the text the account's machine made; that one checks the script, the account and the access again when the yes comes. It takes that machine's word for the yes: a server that's been broken into could use what its agents may use with "ask" without asking. Accepted for now.
  - **A machine that's away** is named in the list, so an agent doesn't take what's missing for what it hasn't got.
  - **Moving one** takes the sign-in along, through the computer that asks for it, which neither writes nor shows it. It's on the new machine before it goes from the old. If the sign-in was renewed in between, the move is undone: a service may take a refresh token only once.
  - **A chat isn't used across machines.** A bot reaches the agents of its own machine and those that one dials. One for all agents stays on the user's computer, with a server as its stand-in, which loses no message either.

---

## 11. Open decisions

Each one is settled at the point named in brackets.

1. **Language** [P3/P4]: **Decided: Go.** Go SDK v1.9.1 handles Claude's MCP protocol, and static `linux/arm64` guest binaries work.
2. **Default `inbound` when you're driving the target** [P2]: **Decided: `auto` unless active.** Messages are sent automatically, except while you're human-active in the pane (§3), when they ask first. `ask` and `queue` stay available per agent.
3. **Where backend's changes land** [walking skeleton]: **Decided: the current branch by default.**
   - It worked 4 of 4 times in the skeleton, and it's what you'd get running Claude in the repo yourself.
   - Every inbound task is checkpointed first (`refs/agentyard/checkpoints/<task>`), and the reply carries the commit SHA, so `agentyard rollback` undoes it in one step.
   - The per-project opt-in `land: branch` lands on `agentyard/<task>` from the current HEAD. It isn't the default: it moves your checkout, so your editor's view switches branch, and a second task stacks on the first.
4. **Orchestrator placement** [Phase 3]: **Decided: a VM with read-only mounts.**
   - **Where it runs:** `lead` runs in `lead-agent`, in `/home/agent`, with none of its projects mounted (it asks their agents). It has no `/workspace` and no write access, and its peers are its coordinates list.
   - **Where you see it:** Rex session `mesh`, with one window per orchestrator. It never gets a Rex socket.
   - **How it changes anything:** every change goes through the project's own agent via `a2a_send_task`, so ACLs, approvals, checkpoints and guardrails all apply.
   - **Rejected:** the host, with full Rex access, because a Rex connection can drive any pane and run host programs (P8).
5. **`wait=true` behaviour** [P4]: **Decided: keep Claude's default 2-minute hand-off to the background.** Short delegations return in the turn. Longer ones run as a background task, and the reply starts a new turn by itself (§4.2).
6. **Host login unused for 8 h or more** [P6]: **Decided:**
   - **Default:** when the host login is close to expiring and nothing has refreshed it, agentyard asks you (a Rex badge or notification) to run the host harness once.
   - **Opt-in for always-on agents:** a long-lived token from `agentyard login claude` (it runs `setup-token`; one browser click), used instead of the host login.
   - **Never:** agentyard refreshing the host login itself.
   - The login's hard end (`refreshTokenExpiresAt`) gets the same prompt.
7. **Build output shared by the VM and the host** [P8]: `/workspace` is the same folder on both sides, so platform-specific output collides. `npm install` in the VM writes Linux native modules into `node_modules`, which then break on the Mac, and the same goes for Python venvs, Rust `target/` and compiled extensions. This happens whenever you also work on the project from your Mac, even with every tab in the VM. Options:
   - **(a)** mount VM-only storage over known output folders (`node_modules`, `.venv`, `target`), listed in the spec with defaults per toolchain. The agent and VM tabs see their own copy, and the Mac keeps its own.
   - **(b)** do nothing, and document that the project is built in one place.
   - **(c)** set per-platform paths through environment variables (`CARGO_TARGET_DIR`, `UV_PROJECT_ENVIRONMENT`), where the tool supports it.
8. **An agent can write the project's `.git`** [P10]: it commits there. A repo's config and hooks can name commands (`core.fsmonitor`, `core.hooksPath`, `filter.<x>.clean`, `diff.<x>.textconv`, …), so an agent could plant one that runs on the Mac the next time anyone runs git in that folder.
   - **agentyard's own git is safe (built).** Every host git call turns off each command-running key with `-c`. A test plants a hook, an fsmonitor and a filter, and checks that none runs; without the fix, a `reference-transaction` hook ran during a checkpoint.
   - **Your own git: Decided: (b), a watch, on by default.**
     - **What it records:** each project's command-running config keys and hooks, at the agent's first start. That includes commondir, a `.git` file, includes, `config.worktree`, submodules and hooksPath folders, all read without running anything the repo controls.
     - **When it compares:** at every task end, turn end and stop, and every 60 s while the agent runs.
     - **A change** raises a `git.guard` warn event, an audit `git_config_changed`, and a `status` warning until `agentyard git review` then `agentyard git accept`. Accept only takes the exact state review showed. It never blocks a task.
     - **(a), read-only mounts, is rejected** (P11). smolvm mounts only folders, and a read-only `.git/hooks` mount is bypassed by `core.hooksPath`, `.git/commondir`, or renaming `.git`.
     - **Gaps:** nested repos the agent makes, other worktrees' `config.worktree`, and a change you make while the agent is stopped (it is blamed on the agent, and needs one accept).
