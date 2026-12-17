# smolmesh

smolmesh links project agents into a mesh. Each agent is a coding harness (Claude Code first) running in its own **smolvm** microVM, bound to one project folder, in that project's **Rex** session. The agents can hand work to each other safely, on one machine and later across machines over SSH. smolmesh is the identity, delivery and policy layer between them. Rex is the terminal multiplexer and smolvm is the sandbox.

The design, and the findings of every spike behind it, are in [PLAN.md](PLAN.md).

## Status

Phase 2 is complete: scenario 1 runs end to end through the real `smolmesh` binary (see [End to end](#end-to-end)). The daemon drives real smolvm VMs, a real Rex server and Claude Code, reusing the host's Claude login.

| Works now | Not built yet |
|---|---|
| `mesh.yaml` and `.smolmesh.yaml` parsing and validation, with `file:line:col` errors; spec resolution with the source of every value; template hash and the exact spawn plan (`smolmesh spec`) | `defer`, `pause`, `resume`, `kill` |
| the daemon (`smolmesh daemon`, started on demand by the commands that need it): one per home (pid lock), the agent sockets, the control socket, the real smolvm/Rex/template/Claude drivers, and the host login's token file kept fresh (it asks you to run `claude` on the host when nothing has refreshed it; it never refreshes the login itself) | multi-host delivery and `link` (Phase 4) |
| the broker: a2a tools, the §3 delivery state machine and guards, spawn and recovery (exec or VM death, Rex restart), stops by `smolmesh stop`, a closed window or `/exit`, checkpoints, traces and guardrails, approvals, badges on the agent's own pty | other harnesses (Phase 3) |
| persistence: tasks, traces, id counters and agent blocks live in the audit SQLite database, so a daemon restart loses no task; audit writes go through a queue | noticing repo spec changes between spawns (a file watcher) |
| `add` (with toolchain detection), `remove`, `peer`, `unpeer`, `detect`, `list` (live, `--watch --json`), `spec`, `status`, `up`, `down`, `open` (shows the session in Rex.app), `stop`, `restart`, `accept`, `approve`, `deny`, `log`, `rollback`, `build`, `reset`, `events` | |
| step-by-step progress for every start (spec, template cached or built, credentials, VM, config, Rex, harness, ready), shown by `up`, `open`, `restart`, `build` and `events`, and written to the daemon log (JSON Lines in `smolmeshd.log`) | |

**smolmesh never stops an agent on its own.** Stopping the daemon (Ctrl-C, SIGTERM) leaves every agent running; the next daemon adopts them (`unknown` until their next hook). Only `smolmesh stop <project>`, `smolmesh down`, closing the agent's window or `/exit` in it stops one.

## Build and test

Requires Go 1.27.

```sh
make                                # bin/smolmesh (host) and bin/linux-arm64/smolmesh (guest, mounted into every VM)
go vet ./... && go test -race ./...
go test ./internal/cli -update      # rewrite the golden files after an intended output change
SMOLMESH_IT=1 SMOLMESH_CLAUDE_TOKEN_FILE=… go test -count=1 -run IT ./...   # real smolvm, throwaway Rex servers, real Claude
```

The integration tests never touch your default Rex server or `~/.claude`, and never read the Keychain: they need `SMOLMESH_CLAUDE_TOKEN_FILE`, a host-only file holding an access token.

## Using it

`SMOLMESH_HOME` replaces `~/.smolmesh` (where `mesh.yaml`, templates, state, sockets, the daemon's log and `audit.db` live), so you can try it without touching your real config. `-S <server>` (or `SMOLMESH_REX_SERVER`) picks the Rex server; the default is your default server.

```sh
export SMOLMESH_HOME=$(mktemp -d)
bin/smolmesh                        # grouped help; with no mesh.yaml yet it starts with these three steps:
bin/smolmesh add ~/code/backend     # register a folder; detects its toolchain and writes it to its mesh.yaml entry
bin/smolmesh add ~/code/frontend --peer backend   # --peer (repeatable) connects it both ways
bin/smolmesh open frontend          # its Rex session, the agent started if stopped, shown in Rex.app
```

Then:

```sh
bin/smolmesh peer frontend backend  # let them message each other (--one-way: only frontend → backend); unpeer takes it back
bin/smolmesh detect backend         # re-run toolchain detection and show the diff; --apply writes it
bin/smolmesh spec backend           # the resolved spec, template hash and spawn plan
bin/smolmesh build                  # optional: build the templates now (about a minute each)
bin/smolmesh up                     # start the resident agents (starts the daemon if needed), step by step
bin/smolmesh events --json          # live progress from the daemon (spawns started by messages too), until Ctrl-C
bin/smolmesh list                   # a table on a terminal, TSV in a pipe, --json for JSON Lines; --watch streams
bin/smolmesh status                 # the daemon (or "not running"), the login's expiry, agents, tasks, active traces
bin/smolmesh log -f --trace tr-1    # the audit trail: sentences on a terminal, columns in a pipe, --json
bin/smolmesh rollback backend t-1   # put backend's folder back to before task t-1 (the replaced state is kept at refs/smolmesh/rollbacks/t-1)
bin/smolmesh stop backend           # its in-flight tasks fail back to their senders as "stopped by user"
bin/smolmesh down                   # stop every agent, then the daemon
```

**Toolchain detection.** `add` looks at the folder's top level and proposes what its template needs, for the default `debian:trixie-slim` image:

| Files | Template gets | Agent egress (run time) |
|---|---|---|
| `go.mod` | Go from the go.dev arm64 tarball, at the `toolchain` line's version, else the newest patch of the `go` line's minor | `proxy.golang.org`, `sum.golang.org` |
| `package.json` (+ `.nvmrc`, `.node-version`, `engines`, `packageManager`) | Node from the nodejs.org tarball (exact pin, else the newest release of the requested major, else the current LTS); pnpm, yarn (classic or berry) or bun from the lockfile | `registry.npmjs.org` (yarn: `registry.yarnpkg.com`) |
| `pyproject.toml`, `requirements.txt`, `uv.lock` | Debian's python3 (3.13) with venv and pip; uv (pinned) when there's a `uv.lock`, plus `uv python install` for a `.python-version` Debian lacks | `pypi.org`, `files.pythonhosted.org` |
| `Cargo.toml` (+ `rust-toolchain.toml`) | rustup, minimal profile with rustfmt and clippy, pinned stable or the file's channel; build-essential | `index.crates.io`, `static.crates.io`, `crates.io` |
| `Gemfile`, `pom.xml`, `build.gradle`, `CMakeLists.txt`, `Makefile` | Debian's ruby-full, default-jdk-headless (+ maven), cmake, make | `rubygems.org`; Maven Central; Gradle's hosts |

It writes the `init` lines and the egress hosts into the project's entry in `mesh.yaml` (never into the repo's `.smolmesh.yaml`), with a comment saying where they came from, and says what it costs: the template builds once at the next start (about a minute plus the downloads). The template build itself has open network; only agents get an allowlist. Nothing is written if the repo spec sets its own `toolchain`, if your other `init` lines already install that toolchain, or if the image isn't Debian trixie (`detect --apply` writes it anyway). `--no-detect` skips it.

**`open` and Rex.app.** After the daemon has the session, `open` asks Rex.app to show it (`rex -C <app> do session.select`). If the app isn't running and the server is your default one, it starts it (`open -a Rex`) and waits up to 5 s for it to connect. If the app refuses, turn on Rex.app › Settings › General › Remote Control (or press ⌘K S and pick the session). `--no-focus` skips all this; `--json` carries the session id and whether it worked.

`up`, `open`, `restart`, `build` and `events` print each step as it happens: coloured on a terminal (`--color auto|always|never`, `NO_COLOR`), plain in a pipe, `--json` for JSON Lines (one event per line: `time`, `agent`, `op`, `step`, `status`, `msg`, `detail`, `elapsed_ms`; fields are only ever added). `-q` prints only each agent's final line, `-v` adds the template build's output. A failed step carries the error and the next command to run (`detail.hint`).

With no daemon running, `list` and `status` still work (§8.1: the registry is config, and live state is layered on top). One `smolvm machine ls` tells them which agents have a running VM: an agent with no VM or a stopped one is `stopped`, one whose VM runs is `unknown` (`state_reason: daemon_down`) until the daemon is back. `list` appends a `PEERS` column (and `peers` in `--json`); an empty `list` on a terminal says how to add an agent.

## End to end

`e2e/` runs scenario 1 (frontend asks backend for an API change, backend makes it and replies, frontend carries on) through the real binary, the way the skeleton did, but with nothing hand-made: `smolmesh up` starts backend (resident), `smolmesh open frontend` starts frontend, and a script types the one human prompt into frontend's pane. Everything is throwaway: `SMOLMESH_HOME=/tmp/e2e-sm`, fixture copies in `/tmp/e2e-sm-projects` (cloned from `skeleton/projects`, reset to the `base` or `base-slow` tag before each run), and a Rex server of its own on `/tmp/e2e-rex/rx.sock`. The default Rex server is never touched.

```sh
make
export SMOLMESH_CLAUDE_TOKEN_FILE=~/path/to/host-only-access-token   # never the Keychain in tests
e2e/setup.sh                        # Rex server, home, mesh.yaml (e2e/mesh.yaml), fixtures
SMOLMESH_HOME=/tmp/e2e-sm bin/smolmesh build
e2e/series.sh run 3                 # three runs in a row: down, reset, up, open, the prompt, watch until it passes
e2e/run.sh slow1 base-slow          # backend's pre-commit check takes 100 s: the >2 min background hand-off
e2e/run.sh kill1 base --action kill-exec --after 15        # kill backend's exec mid-task: recovery re-delivers
e2e/run.sh close1 base --action close-window --after 15    # close backend's window mid-task: fails back as stopped, no respawn
e2e/run.sh restart1 base-slow --action restart-daemon --after 15  # restart the daemon mid-task: the task survives
e2e/down.sh                         # stop agents and daemon, delete the e2e VMs, stop the Rex server
```

`e2e/watch.py` watches through `smolmesh status --json`, `list` and `log`, writes `e2e/logs/<run>/timeline.txt`, and decides pass or fail; `e2e/collect.sh` keeps the evidence (daemon log, audit, status, panes, git state and diffs, both transcripts, egress denials) in `e2e/logs/<run>/`.

Results (2026-12-17, smolvm 1.41.4, Rex 1.0.1, Claude Code 2.1.351, haiku; IST). "Delegation" is from `a2a_send_task` reaching the broker to backend's `a2a_reply`. Backend's pane was never touched, and frontend's got only the one prompt.

| Run | Fixtures | What | Delegation | Reply path | Result |
|---|---|---|---|---|---|
| run1, run2, run3 (in a row) | base | scenario 1 | 43 s, 42 s, 30 s | tool result | pass ×3 |
| slow1 | base-slow | the >2 min delegation | 142 s | Claude moved the call to a background task at 2 min (frontend `waiting`); the reply came back as its result and started a turn by itself | pass |
| kill2 | base | backend's `smolvm machine exec` killed 15 s into the task | 43 s | `child_exited` → relaunched with `--continue` and the task as first prompt in 0.2 s, delivered, replied | pass |
| close1 | base | backend's agent window closed 15 s into the task | — | `block_closed` with no `child_exited` → stop: t-1 failed back as "stopped by user" (tool result), backend's VM stopped, nothing respawned; frontend asked whether to re-send | pass |
| restart1 | base-slow | the daemon killed (SIGTERM) 15 s into the task and started again by `smolmesh up` | 137 s | t-1 reloaded from SQLite; both agents adopted (`unknown` until their next hook); frontend's waiting call ended, so the reply was typed into its pane | pass |

Two more runs passed but don't count as checks: smoke2 (the first pass) and kill1-nokill (the kill matched no process, so it was a plain run).

## Layout

| Path | What |
|---|---|
| `cmd/smolmesh` | The one binary: CLI, daemon and `guest` subcommands. `main` only gathers the environment (TTY, width, home, time zone) and calls `internal/cli` |
| `internal/cli` | Commands. `Run(ctx, args, Env)` takes everything from `Env`, including a `Dial` for the daemon, so tests need no terminal, home or daemon. Golden files are in `testdata/` |
| `internal/config` | The two config files: parsing over `yaml.v3` nodes (positioned errors, unknown keys rejected, typo hints), validation of cross-references (hosts, peers, reads, coordinates, `name@host` addresses), `~` expansion, and comment-preserving `add`/`remove`/`peer`/`unpeer`/`detect --apply` edits with atomic writes (text edits in place where the file's shape allows, so the rest stays byte for byte) |
| `internal/detect` | Toolchain detection from a project's files: init commands for Debian trixie (pinned), the hosts the build fetches from, and the run-time egress the package managers need |
| `internal/spec` | The resolved spec of one agent, its template hash, the rendered Smolfile and `init.sh`, and the spawn plan (§2.1). The Claude adapter's render and launch rules live here for now |
| `internal/registry` | Agent cards (§4.1, §8.1) from specs plus live state; the `Source`/`Watcher` interfaces the daemon implements; filters; per-caller peer visibility |
| `internal/state` | The state model and a deterministic machine that combines hooks, Claude's OSC 7501 status, Rex `child_exited` and screen samples (§3). Tests replay excerpts of the recorded Phase 0/1 logs |
| `internal/broker` | The daemon core (§3, §4): tasks, inboxes, the a2a tools (`Call`), hooks (`Hook`), the delivery decision (`policy.go`: the §3 table, inbound policies and guards as one pure function) and its pump (`deliver.go`), spawn and recovery (`spawn.go`), stops (`lifecycle.go`), persistence (`persist.go`), agent sockets (`listen.go`). It implements `registry.Watcher`. Scenario tests drive it on a fake clock against fake drivers, replaying the skeleton's runs |
| `internal/driver` | Interfaces for smolvm (`VM`, `Templates`), the harness renderer and Rex (sessions, windows, writes, captures, focus, event streams, block close, server instance); `driver/smolvm` and `driver/rex` are the real ones (CLIs), `driver/fake` has scripted fakes. `internal/template` builds templates, `internal/harness/claude` renders Claude's config, `internal/creds` projects the host login |
| `e2e/` | The end-to-end harness (scripts, the e2e `mesh.yaml`) and the logs of every run |
| `internal/screen` | The input-box classifier, a port of spikes/02's `claude-box.py`, tested on real captures |
| `internal/progress` | Progress events (`Event`: time, agent, op, step, status, msg, detail, elapsed), the `Reporter` the spawn path and drivers report through, the daemon's `Hub` (fan-out to control-socket subscribers and the log), and the `Renderer` (colour on a terminal, plain in a pipe, JSON Lines) |
| `internal/logx` | The daemon's `log/slog` logger: JSON Lines in `smolmeshd.log`, readable coloured text when `smolmesh daemon` runs on a terminal; `SMOLMESH_LOG_LEVEL=debug` adds template build output |
| `internal/daemon` | `smolmesh daemon`: the pid lock, the real drivers wired into the broker, the agent and control sockets, the guest binary install, the login refresh loop, and `up`/`down`/`open`/`stop`/`restart` |
| `internal/control` | The host control socket (`smolmeshd.sock`): live state, watch, status, accept/approve/deny. Its `Client` is the CLI's `registry.Watcher` |
| `internal/audit` | The audit trail in SQLite (`modernc.org/sqlite`, pure Go), the broker's persisted state (a key-value table), and the write queue |
| `internal/checkpoint` | `refs/smolmesh/checkpoints/<task>`: a commit of the working tree (tracked, staged, untracked) that leaves HEAD, the index and the branch alone |
| `internal/clock` | Real and fake clocks; the fake runs timers inside `Advance` |
| `internal/wire` | Newline-delimited JSON-RPC 2.0 (hello, hook, ping, progress, cancel, tool calls) with a bounded line reader |
| `spikes/`, `skeleton/` | Phase 0 and 1, kept as evidence. Each has its own `go.mod`, so the root module never builds them. Nothing in `internal/` imports them |

Dependencies: `go.yaml.in/yaml/v3` (the maintained home of `gopkg.in/yaml.v3`) and `golang.org/x/term`.

## Config in brief

`~/.smolmesh/mesh.yaml` is personal. It says which projects exist, where they live, who may message whom (`peers`), what each may read (`reads`), and how each authenticates (`auth`). `<project>/.smolmesh.yaml` is checked in, and describes the agent: harness, model, permissions (default `skip`: the VM, egress allowlist and checkpoints are the boundary), MCP servers, toolchain (the template), resources (`cpus`/`memory`, create-time, not in the template hash), egress and windows. A mesh entry can override any spec key (`backend: { path: …, model: sonnet }`). `egress`, `ports`, `mcp` and `init` add up across mesh defaults, the repo spec and the mesh entry rather than replacing each other; a mesh entry can drop hosts with `egress_remove: [...]`, and `smolmesh spec` shows where every entry came from. `smolmesh add` prints the egress and MCP servers a repo asks for. A repo can never set `peers`, `auth`, `reads` or personal policy (`lifecycle`, `inbound`, `idle_timeout`, `approval_required`), so a cloned repo can't grant itself access. The full examples are in PLAN.md §8 and `internal/config/testdata/`.

`auth: {}`, the default, reuses the host's existing login: the VM gets a placeholder, and the host swaps in the real token on egress (§6). An explicit key is a reference such as `keychain:anthropic`, `env:VAR` or `file:~/path`, never the key itself.
