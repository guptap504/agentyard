<p align="center"><img src="assets/icon.png" width="128" alt="agentyard"></p>

# agentyard

[![CI](https://github.com/guptap504/agentyard/actions/workflows/ci.yml/badge.svg)](https://github.com/guptap504/agentyard/actions/workflows/ci.yml)

**A coding agent for each of your projects, each in its own sandbox, all able to work together, on your computer and across machines.**

## Why

Coding agents work best when each one stays in one project. But real work crosses projects: the frontend needs an API change, a library fix has to reach three services, a plan spans every repo. agentyard gives every project its own coding agent (Claude Code, agy, Codex, Copilot CLI, OpenCode or pi), keeps each one isolated from your machine and from the others, and lets them hand work to each other safely, with you able to see and stop all of it.

## How it works

1. **Add a project.** Choose its folder and press **Add and start**. agentyard looks at the folder, picks the toolchains it needs (Go, Node, Python, Rust…), and gives it an agent.
2. **The agent runs in a sandbox** that sees only its project and the folders you share, and can reach only the hosts you allow. It can't widen that itself: what the `.agentyard.yaml` in its folder asks for, or what it asks an orchestrator for, waits for your approval, whoever starts the agent. It reuses whatever login its harness already has on your machine, a sign-in or an API key for any provider the harness supports, with nothing to set up and without ever holding it (for OpenCode, every provider you are signed in to, followed as that changes): the sandbox gets a placeholder, and the real token is swapped in on its way to the model's provider. With no login there, agentyard says so before the start and helps you sign in. One harness never gets another's login.
3. **Its session is persistent.** Each agent and its shells live in a terminal session, on a Rex server agentyard runs for itself, that keeps running when you close the app or restart the daemon. Reopen the app and everything is where you left it; stop an agent, and its tabs come back at its next start. Commands you give an agent in its settings, such as `source .venv/bin/activate`, run as it starts and in each of its tabs. **Stop agentyard…** in the app (or `agentyard down`) stops it all, until you start it again.
4. **Link agents, and they delegate.** A linked agent can send another a task ("add a `/health` endpoint"), keep working while it runs, and get the reply: the summary, the commit, the files and the tests. Give a project its check, such as `npm test`, and once all the parts are done agentyard runs the checks itself, in each project that changed, and hands back what fails. A task can wait for your approval, every change is checkpointed and can be rolled back, and an emergency stop pauses everything.
5. **Give an agent subagents.** `web/review` and `web/tests` work in web's folder and sandbox, each with its own coding agent, model and conversation that it keeps. They show under web in the sidebar, and any agent that may send web a task can send one straight to them.
6. **Go across machines.** Add a dev box or a cloud VM over ssh. It's set up as your user, with no root, like VS Code Remote-SSH, and its agents show up in the same app and can work with the ones on your computer. They use the logins on your computer, for every harness, so there's nothing to sign in to on the server; you can turn that off per machine. Everything of yours there is in one folder of your own, apart from anyone else's agentyard on that machine, and removing the machine deletes it. That keeps people apart, but it's no protection from others who use the same account.
7. **Coordinate from the top.** An orchestrator agent plans across projects, asks their agents about their code, sends each its part, and can start, stop and configure agentyard itself, with your approval for anything that widens what an agent can reach.

You drive it from a native desktop app for macOS, Linux and Windows, or from a command line that does everything the app does and pipes into other tools. In the app each agent also has a canvas, an Excalidraw whiteboard beside its terminal that you both draw on: ask it to explain the architecture, and it draws the diagram there (its tab opens when it does, or from the agent's ⋯ menu or ⌘K). What an agent makes for you to read or keep (a report, a page, a chart, a file) it publishes as a result: agentyard keeps its own copy with every version, all of them in one view (⌘⇧D), where you can ask the agent for a change. A task can come back by itself, every night, every Monday or every few hours ([scheduled tasks](https://github.com/guptap504/agentyard/wiki/Scheduled-tasks)): the agent's own machine keeps it and runs it, with the app closed too. Connectors let agents use services such as Gmail and GitHub: you sign in once, no agent gets the sign-in, and you choose what each may read, change, or ask you about first, on whichever machine it runs. They come from [agentyard-plugins](https://github.com/guptap504/agentyard-plugins), and each is [one Lua file](docs/connectors.md) you can edit and try in the app, or write your own. With a bot of yours in Telegram, Discord or Slack you [write to your agents from your phone](https://github.com/guptap504/agentyard/wiki/Chat), and hear there when one needs you, to answer or approve. A project also has an editor tab: its folder as a tree, and an editor for its files, here or on another machine, with the agent's own changes reloading as it makes them, and its git changes, to diff, stage, commit and push with your own git login. ⌘P finds a file of the project by its name and ⌘⇧F a text in its files, as you type (Ctrl+Shift+G and Ctrl+Shift+R on Linux and Windows); ⌘+, ⌘- and ⌘0 size the text of the terminals and the editor (Ctrl+Shift+=, - and 0). Each agent has a browser too (experimental), on Chromium: your pages beside its terminal, with a searchable list of tabs in folders and an ad blocker you can turn on, and pages of its own that it opens, reads and clicks through to test what it builds, reaching only what its sandbox may. If you like, it keeps the computer awake until every agent has been idle for 2 minutes (**Settings**). Other programs can use it too, through an MCP server, a skill for your own coding agents, and an A2A endpoint.

## Technologies

- **Go**, one language for everything: the command line, the daemon, the guest half inside sandboxes, and the app. Only the canvas's page is TypeScript.
- **Sandboxes**, chosen per agent from what each machine can run: [smolvm](https://github.com/smol-machines/smolvm) microVMs (macOS, Linux with KVM, Windows), rootless [gVisor](https://gvisor.dev) (Linux without a hypervisor), [dev containers](https://containers.dev) on Docker or Podman, or none, said plainly. agentyard never needs root: when an admin step would unlock a sandbox, it shows you the command instead of running it.
- **[Rex](https://superlogical.com)**, the terminal multiplexer that holds every agent's persistent session, on agentyard's own Rex server, apart from yours.
- **The desktop app**: [MyGo](https://github.com/egoist/mygo), a native interface in Go drawn on the GPU, with a terminal on [Ghostty](https://ghostty.org)'s library (kitty keyboard and graphics protocols, links, OSC 52) and MyGo's editor for files and diffs. The canvas ([Excalidraw](https://excalidraw.com)) is in the system's web view, and the browser is [Chromium](https://www.chromium.org) through [CEF](https://github.com/chromiumembedded/cef), downloaded when it's first used.
- **Agents talk** over the [A2A protocol](https://a2a-protocol.org) and MCP, and every message, start and setting change goes into an audit log in SQLite.

## Docs and downloads

- **Windows:** get it from the [Microsoft Store](https://apps.microsoft.com/detail/9N9G9ZMQ966D), which also updates it.
- **macOS and Linux:** download it from the [latest release](https://github.com/guptap504/agentyard/releases/latest). It updates itself from then on.
- **It sets the machine up** on first run. It needs macOS 13 or later, GTK 4.14 or later on Linux, or Windows on x86-64 (tested on Windows 11). Coming from 0.8.5 or earlier, [install it once by hand](https://github.com/guptap504/agentyard/wiki/Install#from-085-or-earlier).
- **Windows without the Store:** the latest release has a setup too, which gets new versions first and updates itself. Edge and Windows warn about it, since it isn't signed ([what they say, and what to choose](https://github.com/guptap504/agentyard/wiki/Install#windows-without-the-store)). PowerShell installs it without a browser:

  ```powershell
  curl.exe -L -o "$env:TEMP\agentyard-setup.exe" https://github.com/guptap504/agentyard/releases/latest/download/agentyard-windows-amd64-setup.exe
  & "$env:TEMP\agentyard-setup.exe"
  ```

- **Something wrong?** Help › Report a Problem… writes the issue, with names and keys taken out; you read it and send it. Coding agents can [work from one](docs/reports.md).
- **Read the [wiki](https://github.com/guptap504/agentyard/wiki)**: [install](https://github.com/guptap504/agentyard/wiki/Install), [quick start](https://github.com/guptap504/agentyard/wiki/Quick-start), [the app](https://github.com/guptap504/agentyard/wiki/The-app), [what's different from the old one](https://github.com/guptap504/agentyard/wiki/Whats-different-from-the-old-app), [isolation](https://github.com/guptap504/agentyard/wiki/Isolation), the [harnesses](https://github.com/guptap504/agentyard/wiki/Harnesses), every [command](https://github.com/guptap504/agentyard/wiki/Command-line) and [setting](https://github.com/guptap504/agentyard/wiki/Configuration), what [works today](https://github.com/guptap504/agentyard/wiki/Status), and [building from source](https://github.com/guptap504/agentyard/wiki/Development).
- **Write your own app** for the agents on a computer, for a phone, the web or a script: [the client protocol](docs/client-protocol.md), with [a sample](examples/client/main.go).
- **The site:** [prashgu.pt/agentyard](https://prashgu.pt/agentyard/).

## Thanks

agentyard is built on the work of these projects and the people behind them:

- **Sandboxes:** [smolvm](https://github.com/smol-machines/smolvm), [gVisor](https://gvisor.dev), the [Dev Container CLI](https://github.com/devcontainers/cli), [Docker](https://www.docker.com) and [Podman](https://podman.io).
- **Coding agents:** [Claude Code](https://www.anthropic.com/claude-code), [Antigravity's agy](https://antigravity.google), [Codex CLI](https://github.com/openai/codex), [GitHub Copilot CLI](https://github.com/github/copilot-cli), [OpenCode](https://opencode.ai) and [pi](https://github.com/earendil-works/pi).
- **Terminals:** [Rex](https://superlogical.com) by Superlogical and [Ghostty](https://ghostty.org) with libghostty.
- **The app:** [MyGo](https://github.com/egoist/mygo), [Excalidraw](https://excalidraw.com) for the canvas, [CEF](https://github.com/chromiumembedded/cef) and [Chromium](https://www.chromium.org) for the browser, [uBlock Origin Lite](https://github.com/uBlockOrigin/uBOL-home) for its ads (downloaded if you turn it on, not part of agentyard), [Lucide](https://lucide.dev) icons and the [Geist](https://vercel.com/font) fonts.
- **Go libraries:** [a2a-go](https://github.com/a2aproject/a2a-go), the [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk), [golua](https://github.com/arnodel/golua), [modernc.org/sqlite](https://gitlab.com/cznic/sqlite), [go-containerregistry](https://github.com/google/go-containerregistry), [yamux](https://github.com/hashicorp/yamux), [coder/websocket](https://github.com/coder/websocket), [Lip Gloss](https://github.com/charmbracelet/lipgloss), [yaml](https://github.com/yaml/go-yaml), [TOML](https://github.com/BurntSushi/toml), [compress](https://github.com/klauspost/compress) and [xz](https://github.com/ulikunitz/xz).

## License

MIT: see [LICENSE](LICENSE).
