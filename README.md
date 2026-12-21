<p align="center"><img src="assets/icon.png" width="128" alt="agentyard"></p>

# agentyard

[![CI](https://github.com/guptap504/agentyard/actions/workflows/ci.yml/badge.svg)](https://github.com/guptap504/agentyard/actions/workflows/ci.yml)

**Docs: [the agentyard wiki](https://github.com/guptap504/agentyard/wiki)**: [install](https://github.com/guptap504/agentyard/wiki/Install), [quick start](https://github.com/guptap504/agentyard/wiki/Quick-start), [the app](https://github.com/guptap504/agentyard/wiki/The-app), and every command and setting. This README is the developer's view.

agentyard runs a coding agent for each of your projects (Claude Code first), each in its own isolation: a **smolvm** microVM, a rootless **gVisor** sandbox, a **dev container**, or none, whichever the machine can run, chosen per agent. Agents run on your computer and on other machines over ssh, set up as your user with no root. Each is bound to one project folder in that project's **Rex** session, and they hand work to each other safely, on one machine or across machines. agentyard is the identity, delivery and policy layer between them; Rex is the terminal multiplexer, and the sandboxes are smolvm, gVisor and Docker or Podman.

**Sessions are persistent.** Every agent's windows are terminals in a Rex session, held by the Rex server, not by the app. Quit the app, restart the daemon or close Rex.app, and the agent, its shells and whatever runs in them carry on; reopen the app (or `agentyard attach`, or Rex.app) and they're where you left them. Only a stop (below) ends one.

Site: [prashgu.pt/agentyard](https://prashgu.pt/agentyard/). Download the app for macOS (Apple silicon or Intel), Linux (x86_64 or arm64) or Windows (x86_64) from the [latest release](https://github.com/guptap504/agentyard/releases/latest); it updates itself from then on. Or build it from source (below).

The design, and the findings of every spike behind it, are in [PLAN.md](PLAN.md).

## Status

**0.1.0** is the first release (2026-12). Scenario 1 runs end to end through the real `agentyard` binary (see [End to end](#end-to-end)), and every backend is tested live on macOS and Linux (below). The daemon drives real smolvm VMs, gVisor sandboxes, dev containers, Rex servers and Claude Code, reusing each machine's own Claude login.

| Works now | Not built yet |
|---|---|
| `mesh.yaml` and `.agentyard.yaml` parsing and validation, with `file:line:col` errors; spec resolution with the source of every value; template hash and the exact spawn plan (`agentyard spec`) | harnesses beyond Claude Code and agy (Codex, OpenCode, …); the credential swap already takes any harness's |
| the daemon (`agentyard daemon`, started on demand by the commands that need it): one per home (pid lock), the agent sockets, the control socket, the real smolvm/Rex/template/Claude drivers, and the host login's token file kept fresh (it asks you to run `claude` on the host when nothing has refreshed it; it never refreshes the login itself) | the daemon as a Windows logon task (`agentyard service` is macOS and Linux) |
| the broker: a2a tools, the §3 delivery state machine and guards, spawn and recovery (exec or VM death, Rex restart), stops by `agentyard stop`, a closed window or `/exit`, checkpoints, traces and guardrails, approvals, held messages (`accept`, `defer`), emergency stops (`pause`, `resume`, `kill`), badges on the agent's own pty | Windows on arm64 |
| persistence: tasks, traces, id counters and agent blocks live in the audit SQLite database, so a daemon restart loses no task; audit writes go through a queue | noticing repo spec changes between spawns (a file watcher) |
| `add` (with toolchain detection), `remove` (`--purge`), `clean`, `peer`, `unpeer`, `detect`, `list` (live, `--watch --json`), `spec`, `status`, `up`, `down`, `open` (shows the session in Rex.app), `attach` (the session in your own terminal), `shell` (a VM or Mac shell in the session), `stop`, `restart`, `discard`, `accept`, `defer`, `approve`, `deny`, `pause`, `resume`, `kill`, `log`, `rollback`, `git review\|accept`, `build`, `reset`, `events`, `send`, `task`, `a2a`, `mcp`, `skills`, `host add\|forward`, `setup`, `service`, `daemon restart`, `version` | |
| harnesses: Claude Code, and agy (Antigravity's CLI) in a microVM; other machines over ssh (`host add`), with forwarded short-lived logins; the A2A 1.0 HTTP endpoint; the desktop app, with signed self-updates | |
| step-by-step progress for every start (spec, template cached or built, credentials, VM, config, Rex, harness, ready), shown by `up`, `open`, `restart`, `build` and `events`, and written to the daemon log (JSON Lines in `agentyardd.log`) | |

**Backends tested live** (build, start, the isolation and key-swap checks, ports, a daemon restart, stop and up, `remove --purge` and `clean`):

| | smolvm microVM | gVisor | dev container | none (unisolated) |
|---|---|---|---|---|
| macOS (Apple silicon) | ✓ | not on macOS | ✓ OrbStack | unit tests only (a live run would start Claude on the Mac's own login) |
| Linux x86_64 (Ubuntu 24.04, KVM) | ✓ | ✓ with the AppArmor profile | ✓ rootful Docker; ✓ rootless Docker, with a warning (ACL sharing) | ✓ up to Claude's first-run screen |
| Linux arm64 (Ubuntu 26.04, no KVM) | no hypervisor | ✓ the default | no engine there: refused with the reason | ✓ beside gVisor |
| Linux x86_64 cloud VM (Ubuntu 26.04, 2 cores, AppArmor on, rootless Docker) | admin step shown; ✓ after it (the kvm group), the default | admin step shown | ✓ rootless Docker, with a warning (ACL sharing) | ✓ the default before the kvm group |

**agentyard never stops an agent on its own.** Stopping the daemon (Ctrl-C, SIGTERM) leaves every agent running; the next daemon adopts them (`unknown` until their next hook). Only `agentyard stop <project>`, `agentyard down`, closing the agent's window or `/exit` in it stops one.

## Setup

There's nothing to install by hand. The first time anything starts the daemon (the app, `agentyard up`, or another host's link), agentyard sets the machine up as you, with no root:
- **smolvm and Rex:** it uses the pinned versions if they're already installed (Homebrew's smolvm, Rex.app). Otherwise it downloads those releases from smol machines and Superlogical into `~/.agentyard/runtime`, and checks their pinned checksums and, on macOS, their signatures.
- **Sandbox check:** agents run in smolvm microVMs when the machine has Hypervisor.framework or a `/dev/kvm` you can open. On Linux without one (most cloud VMs have no `/dev/kvm`), they run in rootless gVisor sandboxes (below).

**Machines with no sandbox** (no hypervisor, and gVisor can't run either): agents still run, without isolation. Each agent is your own Claude Code, started in its project folder in the project's Rex session. It uses your login and settings, and agentyard adds only its hooks, its MCP server and the spec's instructions (`--settings`, `--mcp-config`, `--append-system-prompt-file`). Setup uses the `claude` already installed, or installs it with Anthropic's installer into `~/.local/bin`. It can read and change everything your account can, so:
- Claude asks before each tool use unless the spec sets `permissions: skip`.
- Every start, `agentyard add`, setup and the app say that the agent isn't isolated, and why.
- When an admin step would give isolation (a `/dev/kvm` you aren't allowed to open, Ubuntu's AppArmor rule that blocks gVisor, or Podman for dev containers), agentyard shows the exact command, such as `sudo usermod -aG kvm you`, and never runs it itself. In the app, each unavailable sandbox says so on its card. Below the cards, each fix is numbered steps: the command with a Copy button, logging in again when it adds a group, then **Check again** (on another machine, the command to run there). The Home screen shows the same steps while agents run unisolated. In the CLI, `agentyard setup` again and `agentyard daemon restart` switch to what's now available.
- Not yet without a sandbox: agy, `rex: vm`, orchestrators and ephemeral workers. A start of one says it needs a VM.
- On a Mac, computer use or screenshots by an agent without isolation need Screen Recording and Accessibility (Device Control and Data Access on newer macOS). macOS gives them to the app responsible for a process: a terminal app like kitty vouches for everything run in it, but Rex doesn't, so macOS judges each program in a Rex session by itself, and never asks for these two on its own. Add the agent's harness to both lists by hand: **Machines › This computer › Mac permissions** names the file (for Claude Code, the one `~/.agentyard/runtime/bin/claude` links to), with Show in Finder, Copy path and a link to each list. A running agent gets it at its next restart; an update moves the file, so add the new one then.

On a new machine the first start stops at Claude's own first-run screens (theme, login). Answer them once in the agent's window (`agentyard attach <project>`).

**gVisor sandboxes** (`isolation: gvisor`; the default on Linux without a usable hypervisor): the agent runs in a rootless [gVisor](https://gvisor.dev) sandbox, whose own kernel answers the agent's system calls, so it doesn't share the machine's. Setup installs gVisor 20261214 into `~/.agentyard/runtime/gvisor` (checksum-pinned, about 77 MB) and checks that a rootless sandbox starts. Nothing needs root, Docker or a daemon.
- **Template:** the same base and init as the VM templates, pulled from the registry into a plain folder (`~/.agentyard/templates/<hash>.rootfs`) and built in a sandbox. The tool layers are the same folders, shared with VM and container agents.
- **No network of its own:** the sandbox has only `lo`. Hooks, egress and ports go through the same relay as dev containers, so egress gets the daemon's allowlist and credential swap, and the sandbox only holds a placeholder.
- **What maps:** folders, the egress allowlist, the credential swap, ports, the env, git identity, the timezone, and every harness but agy. **Disabled:** agy, `rex: vm`, ephemeral workers, and CPU and memory limits (a rootless sandbox gets no cgroup of its own, so they aren't enforced; the settings sheet says so).
- **Differences from a microVM:** the agent is the sandbox's root, mapped to your account, so files it writes are yours. Anything outside the mounted folders (packages it installs, `/tmp`) is lost when the agent stops. Builds are slower than in a VM.
- **Ubuntu 24.04 and later** block the user namespaces gVisor needs. Setup then writes an AppArmor profile for runsc into `~/.agentyard/runtime/gvisor/` and shows the one admin command that installs it (`sudo install … /etc/apparmor.d/agentyard-runsc && sudo apparmor_parser -r …`). Until that's done, agents run unisolated.

**Isolation per agent.** An agent gets the machine's best by default. `isolation: none` in its mesh.yaml entry runs it unisolated even where a sandbox exists (Claude Code is installed as you on its first start, if the machine has none); `isolation: vm` refuses to start it on a machine without microVMs, and `isolation: gvisor` on one without gVisor. A repo's `.agentyard.yaml` can't set isolation. The add dialog and the settings sheet ask for it with cards that say what each option gives, why one isn't available, and the admin command that would make it so.

**Dev containers** (`isolation: devcontainer`, never the default): the agent runs in a Docker or Podman container instead of a microVM. There's no devcontainer.json in the repo: agentyard writes one from the agent's settings into `~/.agentyard/containers/<agent>/`, where the agent can't change it, and runs it with the devcontainer CLI (setup installs a pinned copy, and Node if the machine's is older than 22.12). The template is an image built from the same base and init as the VM templates, and the tool layers are the same folders, shared with VM agents.
- **What maps:** folders (read-write or read-only), the egress allowlist, the credential swap, ports, CPUs and memory, the env, git identity, the timezone, and every harness but agy.
- **No network of its own:** the container has `--network=none`, no capabilities and `no-new-privileges`. Hooks, egress and ports go through a relay on the stdio of a `docker exec` (one yamux session; OrbStack can't pass a Mac socket into a container). Egress goes to the daemon's proxy, which allows only the allowlist and swaps in the credential, so the container only ever holds a placeholder and the proxy's CA (never its key). Tools must honour `HTTPS_PROXY`, and plain http is refused.
- **Disabled, because they don't map:** agy (it runs only in a microVM so far), `rex: vm`, ephemeral workers (each task's fresh clone needs a microVM), and `auth: login` (it falls back to reuse, and says so).

**Rootless Docker on Linux** works, with a warning. Rootless Podman maps the agent to your account with `keep-id`. Rootless Docker can't: the agent (uid 1000 inside) is a subordinate uid on the machine, such as 100999. The agent never runs as root. Instead:
- agentyard shares the project, the agent's state and its writable folders with that uid through POSIX ACLs. You set those as the files' owner: no root, no `setfacl`. Default ACLs keep what either side creates open to both.
- When the agent stops, or is removed or purged, agentyard gives its files back to you. It runs `agentyard guest reclaim` in rootless Docker's own user namespace, through `nsenter`, which needs no sudo because you own that namespace.
- Until then, files the agent made show as owned by its uid, and a file it makes private stays private to it.

Setup and the app say all this before you choose it. Rootless Podman, or the kvm group for a microVM, avoid the difference.
- **How strong:** a container shares the kernel. On a Mac the engine runs in its own Linux VM, so an escape lands in that VM. With rootful Docker on Linux an escape is root on that machine, and the add dialog says so; rootless Podman keeps it to your account.
- `agentyard clean` and `remove --purge` delete an agent's container, its generated files and template images nothing uses.

**Other machines** (`agentyard host add devbox me@devbox`): over ssh, as your user there and never root (like VS Code Remote-SSH), it copies the right agentyard build for that machine's OS and CPU into `~/.agentyard/bin`, runs setup there, and adds the host to both machines' mesh.yaml so the daemon links to it. Running it again updates the binary. In the app, **Machines** (top bar, or **Add a machine…** in the sidebar) does the same: pick a Host from your `~/.ssh/config` or type `user@host`, and each step shows as it runs. Then come the machine's isolation, any admin command it needs, and, when it has no Claude login, whether to forward this one's. Each machine there shows whether it's linked (or the ssh error when it isn't), with **Update** (host add again) and **Remove**. Remove takes it out of this mesh.yaml, along with the entries and peers for its agents here, and changes nothing on the machine.

**Windows.** A Windows PC runs agents too, as an agentyard of its own or a machine you add: setup installs smolvm and Rex as your user, and agents run in smolvm microVMs. Those need the Windows Hypervisor Platform and Developer Mode (smolvm unpacks Linux files, links and all); without them, setup and Machines show the one command for an administrator, `dism … /featurename:HypervisorPlatform` and a `reg add` for Developer Mode, and agents run without isolation until it's done and Windows has restarted. Add a machine reaches a PC over Win32-OpenSSH, with no admin there either. Ephemeral workers run there too (Git for Windows on the PC makes their clones). A worker's VM works on its own disk's copy of the clone (smolvm's `:staged` mount), because git in a VM sometimes can't read back an object it has just written to a Windows folder (smolvm 1.42); only its result comes back to the PC. A resident VM agent works on your folder itself, so a commit it makes there can hit the same thing: if git in one says an object is corrupt, run the commit again, or commit from Windows. An agent without isolation runs your own Claude Code there, and its shell windows open PowerShell. Dev containers and gVisor aren't on Windows yet, nor is Windows on arm64.

**Projects on other machines:** in the app, **Add a project** has a Machine row once a machine is linked (also **+** on a machine's sidebar group, and **Add a project** on its Machines card). The folder browser lists that machine's folders (git repositories first), its toolchains come from the files there, and the isolation and login choices are that machine's. The project goes in that machine's mesh.yaml, as if `agentyard add` had run there, and `name: { host: devbox }` goes in this one's, so it shows here as `name@devbox`. Start, stop, restart, settings, remove and the terminal (Rex's server there, reached through an `ssh -L` tunnel to its socket) all work from here. Only the computer that dials a machine can manage it: that side logs in over ssh as you, so the machine shares all its agents with it, and takes start, stop and settings from no one else. A machine with an older agentyard says so: **Update** it in Machines. From the CLI, `ssh devbox '~/.agentyard/bin/agentyard add ~/code/project'` and then `name: { host: devbox }` here does the same.

**Logins on other machines.** Nothing is copied: an agent reuses the login of the machine it runs on. When that machine has none, `host add` asks whether to forward this machine's login there instead (`--forward-login yes|no`; later `agentyard host forward devbox on|off`, or the machine's sheet in the app, from the gear on its sidebar group). Forwarding means the other machine's daemon asks this one over the link for a short-lived access token:
- never the refresh token, which stays here (it isn't even decoded);
- only while this machine is linked to it, and only for hosts with `forward_login: true` here; each answer is logged and audited, without the token;
- the agent never holds it, isolated or not: in a microVM smolvm's proxy swaps it in for a placeholder, and without isolation the daemon's own swap proxy does the same (below);
- anyone with root there could read the token until it expires (within hours).

An agent can also say so itself: `auth: {claude: {mode: forward}}`.

**Agents without isolation never hold a credential either.** When the account has no Claude login of its own (or the agent forwards one, or names an API key), the daemon runs a swap proxy on loopback. Claude gets a placeholder and `HTTPS_PROXY`; the proxy swaps the real token in on its way to Anthropic, re-reading it on every request, so a token can rotate under a running agent. Any harness can use it: a credential is an env var, the hosts it may go to, and a secret file. The proxy's certificate authority can only vouch for those API hosts, and only the agent's own processes trust it. The proxy only serves processes holding its session token (from the agent's private env file), and it scrubs the secret from any response that echoes it.

`agentyard setup --check` shows what's there and changes nothing. `agentyard setup` runs it now.

## Build and test

Requires Go 1.27.

```sh
make                                # bin/agentyard (host) and bin/linux-arm64/agentyard (guest, mounted into every VM)
make linux                          # bin/linux-{arm64,amd64}/agentyard, which host add copies to other machines
go vet ./... && go test -race ./...
go test ./internal/cli -update      # rewrite the golden files after an intended output change
AGENTYARD_IT=1 AGENTYARD_CLAUDE_TOKEN_FILE=… go test -count=1 -run IT ./...   # real smolvm, throwaway Rex servers, real Claude
```

The integration tests never touch your default Rex server or `~/.claude`, and never read the Keychain: they need `AGENTYARD_CLAUDE_TOKEN_FILE`, a host-only file holding an access token.

## The desktop app

```sh
make gui                            # bin/agentyard.app on macOS (drag it to /Applications), bin/agentyard-gui elsewhere; needs Node
```

Or download it from the [latest release](https://github.com/guptap504/agentyard/releases/latest): a disk image for macOS (`agentyard-darwin-arm64.dmg`, `-amd64.dmg`; drag agentyard to Applications), an installer for Windows (`agentyard-windows-amd64-setup.exe`: per user, no admin, and the `agentyard` command on your PATH if you tick it), or an AppImage for Linux (`agentyard-linux-amd64.AppImage`, `-arm64.AppImage`). The AppImage uses the system's GTK 4 and WebKitGTK 6.0 (`libgtk-4-1`, `libwebkitgtk-6.0-4` on Ubuntu 24.04 and later), says what to install when they're missing, and copies the app to `~/.local/share/agentyard/app` to run it from there, since the daemon outlives the app. Every platform also has a zip (`agentyard-<os>-<arch>.zip`), which is what updates install. Every agent in a sidebar and its windows as tabs, each a live terminal in the agent's sandbox (Rex's session, so closing the app closes nothing). The top bar's five buttons, at the right, are the views: **Agents** (⌘⇧A), **Messages** (⌘⇧M, with the count held for you), **Activity** (⌘⇧E), **Peers** (⌘⇧P) and **Machines** (⌘⇧H).

- **Messages:** send a task to any agent on this machine from the box at the top; it arrives as a peer's task would (a stopped agent starts). Every task is a line, with who sent it to whom, its status and when. Click one to open the whole message and the reply: the summary, anything done differently, the commit, files and tests. Remove finished ones one at a time (✕) or all at once (**Clear finished**). Checkpoints stay, and a reply an agent hasn't had yet stays until it has.
- **Peers:** one row per agent, with the agents it's linked to as chips (⇄ both ways, → it sends to, ← it takes tasks from). **+ Link** links it with another agent, both ways; click a chip to make it one way or unlink.
- **Activity:** what the daemon is doing (Live) and what happened (Log): starts, stops, deliveries, links made or taken back, and each settings change, with what changed. Notifications, at the bottom right, are only for what needs you: an error, an agent that failed or is blocked, a task held for your approval.
- **Machines:** this computer and the others over ssh: add, update or remove one, or add a project on one (see Other machines above).
- **Toolchains:** adding a project, you tick the ones its sandbox gets: Go, Node.js, Python, Rust, Ruby, Java, CMake. The ones the folder's files call for start ticked, marked with the file (`in go.mod`). Each gets the version the files name, else the pinned one. Python's environment (uv, pyenv or conda) is asked only when Python is ticked. An agent's settings have the same boxes; saving another choice re-plans its layers, and its template rebuilds at the next start.

⌘L goes to an agent (type to find one of its windows too), ⌘K runs a command, ⌘J goes to whoever needs you, ⌘↑/↓ and ⌘1–9 switch agents and windows, ⌘T opens a shell in the VM, ⌘W closes it, ⌘F finds text in a window and its history, and ⌘/ lists every shortcut (Ctrl+Shift instead of ⌘ on Linux and Windows). Opening the app starts the daemon if none runs, and the daemon starts the Rex server if none runs. See `gui/README.md`.

**The terminal.** Every window gets the same terminal, whatever runs it: `TERM=xterm-256color`, `COLORTERM=truecolor`, `TERM_PROGRAM=rex`, a UTF-8 `LANG` (`C.UTF-8` in a sandbox; your own on the host) and your time zone. Nerd Font icons (nvim's file icons, prompts, powerline) draw from a Nerd Font installed on the machine, such as Symbols Nerd Font Mono: the app serves it to the terminal itself, since the web view shows only system fonts. Without one they're boxes, as in any terminal. The app's terminal is [wterm](https://github.com/vercel-labs/wterm) on Ghostty's core (libghostty-vt in WebAssembly), so it speaks the kitty keyboard protocol (Shift+Enter, Ctrl+I and Esc reach programs that ask for it, such as Claude Code and neovim, as themselves), draws kitty graphics images (PNG, RGB and RGBA; there's no sixel), and draws emoji, flags and Indic scripts whole. A link a program prints, with OSC 8 or as a plain URL, opens in your browser with ⌘-click (Ctrl-click elsewhere). A program's copy (OSC 52, as tmux and neovim over ssh do) reaches your clipboard from the window on screen only, and no program can read your clipboard. Images don't come back when a window is drawn again from Rex (a restart of the app, or a window you hadn't looked at in a while), because Rex keeps only text.

**When a VM restarts.** Changing an agent's settings never restarts it; it shows what changed above its terminal. A restart then restarts only the agent (Claude, with its conversation) in the same VM, so shells and anything running there carry on. The VM is replaced only when its template (image, setup, MCP packages, harness version) or its VM settings (folders, network, ports, tool layers, CPUs, memory) changed, which closes its shells and loses what was installed outside `/workspace`. The app says so and asks first.

**Updates.** An app installed from a release checks for a newer one at launch and every 6 hours. It downloads the update in the background, then shows **Restart to update** at the bottom of the sidebar (the daemon's menu also has **Check for updates**). It installs only a manifest (`latest.json`) signed by the release key, and only an archive whose SHA-256 matches it. Restarting swaps the new app in beside the old, relaunches it, and restarts the daemon: agents keep running. Each installer puts the app where the updater can replace it: `agentyard.app` wherever you dragged it, `%LOCALAPPDATA%\Programs\agentyard\app` on Windows (the uninstaller stays beside it), `~/.local/share/agentyard/app` from the AppImage (an older AppImage opened later doesn't undo an update). On macOS, move agentyard.app out of Downloads first, because macOS runs a downloaded app from a read-only copy. A development build (`make gui`) doesn't update itself. `AGENTYARD_UPDATE_URL` points the check at a mirror; the signature must still verify.

**Releasing.** Push a tag `v<semver>` (`v0.2.0`). `.github/workflows/release.yml` builds macOS (arm64, amd64), Linux (amd64, arm64) and Windows (amd64) with `scripts/release-build.sh`, then each platform's installer with `scripts/release-installer.sh`: the dmg (hdiutil, signed ad-hoc like the app), the NSIS installer (`gui/build/windows/installer.nsi`) and the AppImage (pinned appimagetool and runtime, `gui/build/linux/appimage/AppRun`). Every download also carries agentyard's static Linux command in `linux-amd64/` and `linux-arm64/`, whatever it's for: agents' VMs run the computer's own architecture's, and Add a machine copies a Linux machine's own to it. A Linux download leaves out its own architecture's, since its command is that build; `linux-builds.txt` in each says so. It then writes `latest.json` with `tools/release`, signs it with the `AGENTYARD_SIGNING_KEY` secret (an ed25519 seed whose public half is in `internal/update`), and publishes the GitHub Release. Running the workflow by hand only builds; nothing is signed or published.

## Using it

`AGENTYARD_HOME` replaces `~/.agentyard` (where `mesh.yaml`, templates, state, sockets, the daemon's log and `audit.db` live), so you can try it without touching your real config. `-S <server>` (or `AGENTYARD_REX_SERVER`) picks the Rex server; the default is your default server.

```sh
export AGENTYARD_HOME=$(mktemp -d)
bin/agentyard                        # grouped help; with no mesh.yaml yet it starts with these three steps:
bin/agentyard add ~/code/backend     # register a folder; detects its toolchain and writes it to its mesh.yaml entry
bin/agentyard add ~/code/frontend --peer backend   # --peer (repeatable) connects it both ways
bin/agentyard open frontend          # its Rex session, the agent started if stopped, shown in Rex.app
```

Then:

```sh
bin/agentyard shell frontend         # a new window in frontend's session: a login shell in its VM, as agent in /workspace
bin/agentyard shell frontend -- nvim .   # a command in the VM instead of a shell
bin/agentyard shell frontend --host  # a Mac shell in the project folder (no VM, the agent isn't started)
```

And:

```sh
bin/agentyard peer frontend backend  # let them message each other (--one-way: only frontend → backend); unpeer takes it back
bin/agentyard detect backend         # re-run toolchain detection and show the diff; --apply writes it
bin/agentyard spec backend           # the resolved spec, template hash and spawn plan
bin/agentyard build                  # optional: build the templates now (about a minute each)
bin/agentyard up                     # start the resident agents (starts the daemon if needed), step by step
bin/agentyard events --json          # live progress from the daemon (spawns started by messages too), until Ctrl-C
bin/agentyard list                   # a table on a terminal, TSV in a pipe, --json for JSON Lines; --watch streams
bin/agentyard status                 # the daemon (or "not running"), the login's expiry, agents, tasks, active traces
bin/agentyard send backend "add a /health endpoint" --wait 600   # a task from you, and its reply
bin/agentyard log -f --trace tr-1    # the audit trail: sentences on a terminal, columns in a pipe, --json
bin/agentyard rollback backend t-1   # put backend's folder back to before task t-1 (the replaced state is kept at refs/agentyard/rollbacks/t-1)
bin/agentyard stop backend           # its in-flight tasks fail back to their senders as "stopped by user"
bin/agentyard down                   # stop every agent, then the daemon
```

**One folder, one agent; names unique on a machine.** A folder that's already a project can't be added again: `add`, the app and an orchestrator all refuse it and say which project it is. An agent's sandbox is named after it (`<name>-agent`) in smolvm's, gVisor's and Docker's namespaces, which are per user, not per agentyard home. So a new agent can't take a name another home of yours on the same machine has; the refusal names that home. Homes list themselves in `~/.agentyard/homes` when their daemon starts or they add an agent. A name already shared by two homes isn't broken: `status` and the app warn, and whichever starts second is refused ("belongs to another agentyard home"). The same name on two machines is fine (`api`, `api@devbox`).

**Orchestrators.** An orchestrator is an agent with no project of its own: it gets no copy of the projects it coordinates, so it can coordinate any number of them. It asks their agents about their code, plans across them, and sends each agent its part. Add one in the app (the lead icon by the sidebar's **+**, or ⌘K › Add an orchestrator…: its projects, agent, model and sandbox; never unisolated), or in `mesh.yaml` as `orchestrator: { lead: { coordinates: [backend, frontend] } }`. A link from it in Peers (or `agentyard peer lead docs`) makes a project one of its own; a link to it goes one way only, since it takes tasks from you alone.

It also manages agentyard for you, with `agentyard_*` tools only orchestrators get:
- **Its own projects:** `agentyard_start`, `agentyard_stop` and `agentyard_restart`, even for an agent you stopped.
- **agentyard itself:** `agentyard_add_project`, `agentyard_remove_project`, `agentyard_get_settings`, `agentyard_set_settings`, `agentyard_link`, `agentyard_unlink`, `agentyard_pause`, `agentyard_resume` and `agentyard_status`.

Each runs the same code as the app's buttons and takes a reason. Activity and `agentyard log` show it under the orchestrator's name.

Some requests wait in Messages as a task from the orchestrator to *the user*, with **Approve** and **Deny**: deleting an agent's VM and history (remove with purge), a restart that replaces a VM, and anything with no isolation. Approving runs the request and types the result into the orchestrator; denying tells it not to try another way.

Some things are left to you: managing itself, your machines (ssh), the daemon, and logins (`auth`, API keys). Your home folder, folders above it, and the hidden and Library folders in it can't become projects, because a project's folder is shared with its agent.

**Toolchain detection.** `add` looks at the folder's top level and proposes what its template needs, for the default `debian:trixie-slim` image:

| Files | Template gets | Agent egress (run time) |
|---|---|---|
| `go.mod` | Go from the go.dev arm64 tarball, at the `toolchain` line's version, else the newest patch of the `go` line's minor | `proxy.golang.org`, `sum.golang.org` |
| `package.json` (+ `.nvmrc`, `.node-version`, `engines`, `packageManager`) | Node from the nodejs.org tarball (exact pin, else the newest release of the requested major, else the current LTS); pnpm, yarn (classic or berry) or bun from the lockfile | `registry.npmjs.org` (yarn: `registry.yarnpkg.com`) |
| `pyproject.toml`, `requirements.txt`, `uv.lock`, `environment.yml` | one of three Python environments, each a layer: **uv** (a standalone CPython at the `.python-version`, else 3.13, plus uv), **pyenv** (CPython built by pyenv at that version) or **conda** (Miniforge; environments go to the agent's `~/.conda`). conda for an `environment.yml`, else uv, unless you pick: `add --python uv\|pyenv\|conda`, `detect --python …`, or the Python choice in the app. Pip asks for a venv, since the layers are read-only | `pypi.org`, `files.pythonhosted.org` |
| `Cargo.toml` (+ `rust-toolchain.toml`) | a Rust layer: rustup's minimal profile with rustfmt and clippy, at the pinned stable or the file's version (a channel such as nightly installs through `init`); its linker comes with the base | `index.crates.io`, `static.crates.io`, `crates.io` |
| `Gemfile`, `pom.xml`, `build.gradle`, `CMakeLists.txt`, `Makefile` | Debian's ruby-full, default-jdk-headless (+ maven), cmake; make is in the base | `rubygems.org`; Maven Central; Gradle's hosts |

Every template's base has `make`, `build-essential` (a C toolchain) and `vim` besides git, curl, ripgrep and the like, so a project needs a template of its own only for what the base lacks: a Makefile alone, or no toolchain at all, shares one. An older entry's `apt-get install make` (or `build-essential`) is left out of its template for the same reason.

It writes the `init` lines and the egress hosts into the project's entry in `mesh.yaml` (never into the repo's `.agentyard.yaml`), with a comment saying where they came from, and says what it costs: the template builds once at the next start (about a minute plus the downloads). The template build itself has open network; only agents get an allowlist. Before packing, the build machine is set to `--outbound-localhost-only`, so a template (and anything created from it without its own egress flags) is closed to the network by default. Nothing is written if the repo spec sets its own `toolchain`, if your other `init` lines already install that toolchain, or if the image isn't Debian trixie (`detect --apply` writes it anyway). `--no-detect` skips it.

**`open` and Rex.app.** After the daemon has the session, `open` asks Rex.app to show it (`rex -C <app> do session.select`). If the app isn't running and the server is your default one, it starts it (`open -a Rex`) and waits up to 5 s for it to connect. If the app refuses, turn on Rex.app › Settings › General › Remote Control (or press ⌘K S and pick the session). `--no-focus` skips all this; `--json` carries the session id and whether it worked.

**Every tab runs in the VM.** Claude runs on Linux in the project's VM, so the other tabs of its session do too: `agentyard shell`, the spec's `windows:` (opened by `open` and when the agent starts, if the session lacks them) and, by default, a plain tab you open in the session from Rex.app (new tab or split). Rex starts that one with your Mac shell; the daemon sees it appear and, about 0.1 s later, before you type, puts a VM shell in its place (a split anchored on it, then a close of the Mac one: Rex 1.0.1 can't change a running block's command). A tab running a command of your own is left alone, and so is a tab opened while the agent is stopped (its VM is down; `agentyard shell` starts it). Mac shells: `agentyard shell --host`, a `windows:` entry with `host: true` (`mac: { host: true }`, `logs: { host: true, cmd: [tail, -f, log] }`), or `tabs: host` on the project in `mesh.yaml`, which turns the replacement off. None of these tabs is the agent's: closing one or its shell exiting isn't a stop or a crash, typing in one doesn't hold the agent's inbound tasks, and a stop keeps a session that has other windows. A VM tab ends when the VM stops.

**`rex: vm` (opt-in, `mesh.yaml` only).** With `rex: vm` on a project (or in `defaults`), the project's Rex session lives on a Rex server inside its VM instead of your Mac's: every tab is a Linux shell by construction, with nothing to replace. The template gets the Rex .deb for the host's `rex version` (sha-pinned; the version is in the template hash), the VM runs `rex server run` as its workload (hardened: the server runs as root, its tabs drop to `agent` in `/workspace`, and the agent can't reach the server's socket), and the socket is exposed at `~/.agentyard/rex/<project>.sock`. agentyard never adds it to your Rex hosts: `open` and `shell` print the one-time `rex hosts add <project>-vm unix://…` and say which host and session to pick in Rex.app. `host: true` windows are skipped there.

`up`, `open`, `shell`, `restart`, `build` and `events` print each step as it happens: coloured on a terminal (`--color auto|always|never`, `NO_COLOR`), plain in a pipe, `--json` for JSON Lines (one event per line: `time`, `agent`, `op`, `step`, `status`, `msg`, `detail`, `elapsed_ms`; fields are only ever added). `-q` prints only each agent's final line, `-v` adds the template build's output. A failed step carries the error and the next command to run (`detail.hint`).

With no daemon running, `list` and `status` still work (§8.1: the registry is config, and live state is layered on top). One `smolvm machine ls` tells them which agents have a running VM: an agent with no VM or a stopped one is `stopped`, one whose VM runs is `unknown` (`state_reason: daemon_down`) until the daemon is back. `list` appends a `PEERS` column (and `peers` in `--json`); an empty `list` on a terminal says how to add an agent.

## Your own agents and programs

Your coding agents outside agentyard (Claude Code, Codex, Copilot, OpenCode, pi, Gemini CLI on your computer) can manage it too, two ways:

- **The skill.** `agentyard skills install` writes the agentyard skill (`SKILL.md`) where each agent you have looks for skills: `~/.claude/skills` for Claude Code, `~/.agents/skills` for Codex, Copilot, OpenCode and pi, `~/.gemini/skills` for Gemini CLI. It teaches them the commands. `--project DIR` writes it into one project instead; `agentyard skills` shows where it is, and `remove` takes it out.
- **MCP.** `agentyard mcp` is an MCP server on stdio, for any MCP client: `claude mcp add agentyard -- agentyard mcp`, or the command `agentyard` with the argument `mcp` in Claude Desktop or an editor. It has 16 tools: status, start, stop, restart, send a task and read its reply, look at an agent's screen, add and remove projects and orchestrators, settings, links, and pause and resume. It acts as you, as the app does, over every agent. Stop, restart and remove are marked destructive, so a client asks before it calls them. Approving an orchestrator's held request stays yours.

Either way, a task from outside is a task from you: `agentyard send backend "add a /health endpoint" --wait 600` prints the reply, and `agentyard task t-12` reads one later.

## A2A endpoint

Outside A2A clients (another A2A agent, a web tool, a script) can discover the mesh's agents and send them tasks over HTTP on localhost. It's off unless `mesh.yaml` has an `a2a:` section; the daemon picks a change up within seconds:

```yaml
a2a:
  listen: 127.0.0.1:7841        # loopback only, unless allow_remote: true
  # token: env:VAR | file:PATH | keychain:SERVICE   (default: generated into ~/.agentyard/secrets/a2a-token, 0600)
  clients:
    webtool: { peers: [backend] }                    # the principal http:webtool may message backend
    ci:      { peers: [backend], token: env:CI_A2A } # a client can have its own token
  # cors: [http://localhost:3000]                    # browser origins allowed (none by default)
  # limits: { requests_per_minute: 60, burst: 20, max_body_kb: 256, max_streams: 4, max_open_tasks: 10 }
```

`agentyard a2a status` shows the address, the clients and their peers, where the token comes from and the limits, with a curl line to try; `agentyard a2a token` prints the token (`--client C` for a client's own). `agentyard status` has an `a2a:` line while it's served.

It speaks **A2A 1.0**, JSON-RPC binding (the framing is the official Go SDK's, `github.com/a2aproject/a2a-go/v2`): `SendMessage` (blocking by default; `configuration.returnImmediately` returns the submitted task), `SendStreamingMessage` (SSE: the task, a status update per step and state change, the reply as the artifact `reply`, then the final status), `GetTask`, `CancelTask`, `ListTasks`, `SubscribeToTask` and `GetExtendedAgentCard`. A2A 0.3 names (`message/send`, `tasks/get`, …) get an error naming the 1.0 method; push notifications aren't served.

- **Discovery.** Each agent is an A2A agent: its card is `/agents/<name>/.well-known/agent-card.json` (also `GET /agents/<name>`), its JSON-RPC endpoint `POST /agents/<name>`. The mesh card at `/.well-known/agent-card.json` is a router agent at `POST /` with one skill per agent, routing by `metadata.agent`. Cards list only the client's peers; without a token the mesh card lists nothing.
- **A task from outside is an ordinary task** from `http:<client>`: its `peers` are its ACL, and the target's inbound policy (`ask`/`queue`/`auto`), `approval_required`, guardrails, `pause`/`kill` and checkpoints all apply. The task id is the agentyard id (`t-7`), `contextId` is its trace (send the same `contextId` to group tasks, where `max_tasks_per_trace` applies). States: submitted (also while held for approval or accept), working, completed, canceled, failed, and rejected for a task you `deny`. The reply is the final status message and an artifact: the summary as text, `{files, commit, branch, tests, deviations, breaking}` as data. The audit log records the `http:` principal.
- **Safety.** A bearer token on every call (constant-time compare, never logged; bad tokens are audited as `a2a_refused` and rate limited), loopback only, and a `Host` check against DNS rebinding unless `allow_remote`; per-client request rate, body size, open streams and open tasks are capped; no CORS unless `a2a.cors` lists the origin, and any other browser origin is refused.

```sh
TOKEN=$(agentyard a2a token)
curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:7841/agents/backend/.well-known/agent-card.json
curl -sN -H "Authorization: Bearer $TOKEN" -H 'A2A-Version: 1.0' -H 'Content-Type: application/json' http://127.0.0.1:7841/agents/backend \
  -d '{"jsonrpc":"2.0","id":1,"method":"SendStreamingMessage","params":{"message":{"role":"ROLE_USER","messageId":"m1","parts":[{"text":"Add a /healthz endpoint."}]}}}'
```

## Disk use

What agentyard puts on disk, roughly:

| What | Where | Size |
|---|---|---|
| a template (one per toolchain, shared by agents with the same one) | `~/.agentyard/templates/<hash>.smolmachine` | about 0.3 GB |
| its storage seed (macOS: smolvm prepares one per template at the first VM create from it) | `~/Library/Caches/smolvm/vms/_pack-storage-seeds/` | 0.6 to 0.9 GB |
| an agent's VM | smolvm's cache, `vms/<hash of the name>/` | about 0.6 GB, growing with what the agent installs |
| an agent's state (logins, conversation history) | `~/.agentyard/state/<project>/` | MBs |
| a template build while it runs | the build VM, the pack and its temp copy | about 3 × the template |

smolvm caps its seed cache at 20 GiB and evicts the oldest seeds past that (`SMOLVM_PACK_CACHE_MAX_BYTES` sets a lower budget). Evicting a seed doesn't affect VMs already made from it: the next create from that template prepares it again.

**Before a build or a VM create**, agentyard checks the free space on the volumes of the home and of smolvm's cache. A build needs about 3 × the expected template size (at least 3 GB), a create about 1 GB. If there isn't enough, it fails at once, before any smolvm call: the `template` or `vm` step says how much is free, how much it needs, the biggest things agentyard has, and what `agentyard clean` would free. If less than 5 GB would be left afterwards, it goes ahead with a warning.

**A start that fails is retried only if retrying can help.** Out of disk space, a bad spec or a failed template build (init, pack, the template's marker) won't fix itself: the agent shows `error` (`state_reason` `no_disk_space` or `start_failed`) in `list` and `status`, its queued tasks stay queued, and a sender waiting on it is told why (`backend: can't start: out of disk space …`). It starts again by itself when its spec or template inputs change, when its template appears (`agentyard build`) or when there's room again (checked every 15 s, so after `agentyard clean`), and at once on `agentyard up`, `open` or `restart`. Anything else (smolvm busy, Rex unreachable, a VM that didn't boot) is retried after 30 s, 1 m, 2 m, then every 5 m.

`status` has a disk line (`disk: templates 0.6 GB, VMs 2.9 GB, free 4.2 GB`) and warns under 5 GB free.

`agentyard clean` lists what nothing uses any more, with sizes and why, and removes nothing; `--yes` removes it, `--json` prints the plan (and what was done) as one object:

- templates no agent's current plan uses (unless a running VM uses it, or a build holds it);
- build leftovers: `templates/.build-*` and `templates/build/<hash>` with no build running, and build VMs (`agentyard-build-<hash>`) left by a build that didn't finish;
- VMs of agents no longer in `mesh.yaml`, and their state dirs (logins and history), if they're this home's: a `agentyard.home` label (set at create since this version) or a mount under the home says so;
- with `--seeds`, smolvm's storage seeds of templates nothing uses. A seed is tied to its template by the pack's SHA-256, which smolvm records in the seed's `seed.json` and caches in `.digests`; seeds of other packs are only counted.

It never touches a running VM, a template a running VM or a plan uses, or a VM it can't tie to this home: other homes' VMs and unlabelled ones are listed under "Not ours, left alone".

`agentyard remove <project>` stops the agent first if it runs. It says what it leaves behind (the VM, the state dir, the template if no other agent uses it), which `agentyard clean` removes later; `--purge` deletes them at once (the state dir holds the agent's logins and conversation history).

## End to end

`e2e/` runs scenario 1 (frontend asks backend for an API change, backend makes it and replies, frontend carries on) through the real binary, the way the skeleton did, but with nothing hand-made: `agentyard up` starts backend (resident), `agentyard open frontend` starts frontend, and a script types the one human prompt into frontend's pane. Everything is throwaway: `AGENTYARD_HOME=/tmp/e2e-sm`, fixture copies in `/tmp/e2e-sm-projects` (cloned from `skeleton/projects`, reset to the `base` or `base-slow` tag before each run), and a Rex server of its own on `/tmp/e2e-rex/rx.sock`. The default Rex server is never touched.

```sh
make
export AGENTYARD_CLAUDE_TOKEN_FILE=~/path/to/host-only-access-token   # never the Keychain in tests
e2e/setup.sh                        # Rex server, home, mesh.yaml (e2e/mesh.yaml), fixtures
AGENTYARD_HOME=/tmp/e2e-sm bin/agentyard build
e2e/series.sh run 3                 # three runs in a row: down, reset, up, open, the prompt, watch until it passes
e2e/run.sh slow1 base-slow          # backend's pre-commit check takes 100 s: the >2 min background hand-off
e2e/run.sh kill1 base --action kill-exec --after 15        # kill backend's exec mid-task: recovery re-delivers
e2e/run.sh close1 base --action close-window --after 15    # close backend's window mid-task: fails back as stopped, no respawn
e2e/run.sh restart1 base-slow --action restart-daemon --after 15  # restart the daemon mid-task: the task survives
e2e/down.sh                         # stop agents and daemon, delete the e2e VMs, stop the Rex server
```

`e2e/watch.py` watches through `agentyard status --json`, `list` and `log`, writes `e2e/logs/<run>/timeline.txt`, and decides pass or fail; `e2e/collect.sh` keeps the evidence (daemon log, audit, status, panes, git state and diffs, both transcripts, egress denials) in `e2e/logs/<run>/`.

Results (2026-12-17, smolvm 1.41.4, Rex 1.0.1, Claude Code 2.1.351, haiku; IST). "Delegation" is from `a2a_send_task` reaching the broker to backend's `a2a_reply`. Backend's pane was never touched, and frontend's got only the one prompt.

| Run | Fixtures | What | Delegation | Reply path | Result |
|---|---|---|---|---|---|
| run1, run2, run3 (in a row) | base | scenario 1 | 43 s, 42 s, 30 s | tool result | pass ×3 |
| slow1 | base-slow | the >2 min delegation | 142 s | Claude moved the call to a background task at 2 min (frontend `waiting`); the reply came back as its result and started a turn by itself | pass |
| kill2 | base | backend's `smolvm machine exec` killed 15 s into the task | 43 s | `child_exited` → relaunched with `--continue` and the task as first prompt in 0.2 s, delivered, replied | pass |
| close1 | base | backend's agent window closed 15 s into the task | — | `block_closed` with no `child_exited` → stop: t-1 failed back as "stopped by user" (tool result), backend's VM stopped, nothing respawned; frontend asked whether to re-send | pass |
| restart1 | base-slow | the daemon killed (SIGTERM) 15 s into the task and started again by `agentyard up` | 137 s | t-1 reloaded from SQLite; both agents adopted (`unknown` until their next hook); frontend's waiting call ended, so the reply was typed into its pane | pass |

Two more runs passed but don't count as checks: smoke2 (the first pass) and kill1-nokill (the kill matched no process, so it was a plain run).

## Layout

| Path | What |
|---|---|
| `cmd/agentyard` | The one binary: CLI, daemon and `guest` subcommands. `main` only gathers the environment (TTY, width, home, time zone) and calls `internal/cli` |
| `internal/cli` | Commands. `Run(ctx, args, Env)` takes everything from `Env`, including a `Dial` for the daemon, so tests need no terminal, home or daemon. Golden files are in `testdata/` |
| `internal/config` | The two config files: parsing over `yaml.v3` nodes (positioned errors, unknown keys rejected, typo hints), validation of cross-references (hosts, peers, reads, coordinates, `name@host` addresses), `~` expansion, and comment-preserving `add`/`remove`/`peer`/`unpeer`/`detect --apply` edits with atomic writes (text edits in place where the file's shape allows, so the rest stays byte for byte) |
| `internal/detect` | Toolchain detection from a project's files: init commands for Debian trixie (pinned), the hosts the build fetches from, and the run-time egress the package managers need |
| `internal/spec` | The resolved spec of one agent, its template hash, the rendered Smolfile and `init.sh`, and the spawn plan (§2.1). The Claude adapter's render and launch rules live here for now |
| `internal/registry` | Agent cards (§4.1, §8.1) from specs plus live state; the `Source`/`Watcher` interfaces the daemon implements; filters; per-caller peer visibility |
| `internal/state` | The state model and a deterministic machine that combines hooks, Claude's OSC 7501 status, Rex `child_exited` and screen samples (§3). Tests replay excerpts of the recorded Phase 0/1 logs |
| `internal/broker` | The daemon core (§3, §4): tasks, inboxes, the a2a tools (`Call`), hooks (`Hook`), the delivery decision (`policy.go`: the §3 table, inbound policies and guards as one pure function) and its pump (`deliver.go`), spawn and recovery (`spawn.go`), stops (`lifecycle.go`), persistence (`persist.go`), agent sockets (`listen.go`). It implements `registry.Watcher`. Scenario tests drive it on a fake clock against fake drivers, replaying the skeleton's runs |
| `internal/driver` | Interfaces for smolvm (`VM`, `Templates`), the harness renderer and Rex (sessions, windows, writes, captures, focus, event streams, block close, server instance); `driver/smolvm` and `driver/rex` are the real ones (CLIs), `driver/fake` has scripted fakes. `internal/template` builds templates, `internal/harness/claude` renders Claude's config, `internal/creds` projects the host login |
| `internal/disk` | Free space, sizes on disk, and the free-space preflight before builds and creates (`ErrNoSpace`: free, needed, what clean frees) |
| `internal/clean` | `agentyard clean` and `remove --purge`: what this home has on disk, what nothing uses, and whose each VM is (`agentyard.home` label or mounts); smolvm's VM dirs and storage seeds are mapped in `driver/smolvm/inventory.go` |
| `e2e/` | The end-to-end harness (scripts, the e2e `mesh.yaml`) and the logs of every run |
| `internal/screen` | The input-box classifier, a port of spikes/02's `claude-box.py`, tested on real captures |
| `internal/progress` | Progress events (`Event`: time, agent, op, step, status, msg, detail, elapsed), the `Reporter` the spawn path and drivers report through, the daemon's `Hub` (fan-out to control-socket subscribers and the log), and the `Renderer` (colour on a terminal, plain in a pipe, JSON Lines) |
| `internal/logx` | The daemon's `log/slog` logger: JSON Lines in `agentyardd.log`, readable coloured text when `agentyard daemon` runs on a terminal; `AGENTYARD_LOG_LEVEL=debug` adds template build output |
| `internal/setup` | `agentyard setup`: pinned smolvm and Rex releases (URLs and SHA-256s), installed as the user under `runtime/` or found already installed, the sandbox this machine can run (and, with none, the account's Claude Code), the manifest, and `runtime/bin` on PATH |
| `internal/driver/host` | the backend with no sandbox: the host as an always-running machine, nothing to build, and the rendered `--settings`/`--mcp-config` files written as they are |
| `internal/daemon` | `agentyard daemon`: the pid lock, the real drivers wired into the broker, the agent and control sockets, the guest binary install, the login refresh loop, and `up`/`down`/`open`/`stop`/`restart` |
| `internal/a2a` | The A2A 1.0 HTTP endpoint (`a2a:` in `mesh.yaml`): agent cards, JSON-RPC and SSE through the a2a-go SDK's transport, bearer tokens, the loopback, Host, CORS, size and rate checks. The broker's `SendExternal`/`ExternalTask`/`CancelExternal` (`broker/external.go`) do the task work; the daemon runs it (`daemon/a2a.go`) |
| `internal/control` | The host control socket (`agentyardd.sock`): live state, watch, status, accept/approve/deny. Its `Client` is the CLI's `registry.Watcher` |
| `internal/ui` | What the desktop app drives: the `Backend` contract (snapshot, events, log, lifecycle, tasks, add, settings, peers), which `internal/cli/uibackend.go` implements with the commands' own code |
| `internal/attachui`, `internal/rexattach` | `agentyard attach`: a plain terminal (kitty, Ghostty, iTerm) attached to a block of a Rex session, as `tmux attach` does; the keys after its prefix and the go-to picker with its preview |
| `internal/driver/gvisor`, `internal/driver/container` | The other sandboxes: rootless runsc sandboxes, and dev containers over Docker or Podman (the devcontainer CLI), each as `driver.VM` and the template builder's runner. `internal/relay` carries hooks, egress and ports into a sandbox with no network of its own; `internal/userns` shares folders with a rootless Docker container's uid |
| `internal/harness` | The harness adapters by spec (`claude`, `agy`): config, launch and conversation detection. `internal/layer` is the tool layers' catalogue (a harness or toolchain at one version, filled once and shared read-only) |
| `internal/link` | The daemon-to-daemon link between machines over ssh (newline-delimited JSON-RPC on `agentyard link --stdio`): agents, tasks, terminals and forwarded logins |
| `internal/swapproxy` | The credential swap for agents without isolation: a loopback proxy that puts the real token in on its way to the API host, for any harness |
| `internal/gitguard`, `internal/guest` | What in a project's `.git` could make your own git run a command (`git review\|accept`); the inside-the-sandbox half (`agentyard guest`: the hook relay and the stdio MCP server) |
| `internal/update` | The app's self-updater: the signed manifest, the download's SHA-256, staging and the swap |
| `gui/`, `site/`, `scripts/`, `tools/release` | The desktop app (Wails v3, React, wterm with the Ghostty core); the landing page; the release build; the release manifest and signing |
| `internal/audit` | The audit trail in SQLite (`modernc.org/sqlite`, pure Go), the broker's persisted state (a key-value table), and the write queue |
| `internal/checkpoint` | `refs/agentyard/checkpoints/<task>`: a commit of the working tree (tracked, staged, untracked) that leaves HEAD, the index and the branch alone |
| `internal/clock` | Real and fake clocks; the fake runs timers inside `Advance` |
| `internal/wire` | Newline-delimited JSON-RPC 2.0 (hello, hook, ping, progress, cancel, tool calls) with a bounded line reader |
| `spikes/`, `skeleton/` | Phase 0 and 1, kept as evidence. Each has its own `go.mod`, so the root module never builds them. Nothing in `internal/` imports them |

Dependencies: `go.yaml.in/yaml/v3` (the maintained home of `gopkg.in/yaml.v3`), `golang.org/x/term`, and `github.com/a2aproject/a2a-go/v2` for the A2A endpoint (only its `a2a`, `a2asrv` and, in tests, `a2aclient` packages: no gRPC or protobuf in the binary).

## Config in brief

`~/.agentyard/mesh.yaml` is personal. It says which projects exist, where they live, who may message whom (`peers`), what each may read (`reads`), and how each authenticates (`auth`). `<project>/.agentyard.yaml` is checked in, and describes the agent: harness, model, permissions (default `skip`: the VM, egress allowlist and checkpoints are the boundary), MCP servers, toolchain (the template), resources (`cpus`/`memory`, create-time, not in the template hash), egress and windows (`name: [cmd…]`, `{}` for a shell, `{ host: true }` for a Mac one). A mesh entry can override any spec key (`backend: { path: …, model: sonnet }`). `egress`, `ports`, `mcp` and `init` add up across mesh defaults, the repo spec and the mesh entry rather than replacing each other; a mesh entry can drop hosts with `egress_remove: [...]`, and `agentyard spec` shows where every entry came from. `agentyard add` prints the egress and MCP servers a repo asks for. A repo can never set `peers`, `auth`, `reads` or personal policy (`lifecycle`, `inbound`, `idle_timeout`, `approval_required`, `rex`, `tabs`), so a cloned repo can't grant itself access. The full examples are in PLAN.md §8 and `internal/config/testdata/`.

`auth: {}`, the default, reuses the host's existing login: the VM gets a placeholder, and the host swaps in the real token on egress (§6). An explicit key is a reference such as `keychain:anthropic`, `env:VAR` or `file:~/path`, never the key itself.

## License

MIT: see [LICENSE](LICENSE).
