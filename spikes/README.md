# smolmesh spikes (Phase 0)

Throwaway proofs of concept, one per folder. See PLAN.md §10 for the questions, done-when and fallbacks.

| Folder | PoC |
|---|---|
| `01-agent-in-pane/` | P1: Claude in `smolvm machine exec -it`, inside Rex |
| `02-typing-into-agent/` | P2: safe delivery with `rex send --submit` |
| `03-hooks-over-socket/` | P3: VM hooks → host over `--mount-socket` |
| `04-mcp-bridge/` | P4: stdio MCP shim in the VM → host broker |
| `05-templates-state/` | P5: template → instance → state, spawn timing |
| `06-auth-egress/` | P6: auth modes and real egress hosts |
| `07-ssh-link/` | P7: daemon ↔ daemon link over `ssh … link --stdio` (protocol half, private local sshd) |
| `08-rex-in-vm/` | P8: a Rex server inside the VM, so every tab is Linux |
| `09-agy/` | P9: Antigravity CLI (`agy`) as a smolmesh agent |
| `_fixtures/` | Tiny fake projects to mount as `/workspace`. Never mount a real repo |

## Conventions

- **Each spike's `README.md`** has: Question · Setup (exact commands to reproduce) · Results (what was observed, with real output) · Answers (one per check in PLAN.md §10) · Proposed plan changes · Open questions. Findings are proposed there; PLAN.md is updated once, at the review gate.
- **Names:** VMs and Rex sessions are prefixed `sm-pN-` (e.g. `sm-p3-a`), so spikes running in parallel never collide. Delete your VMs when done unless the README says to keep one.
- **Sockets & scratch state:** under `~/.smolmesh-spike/` (never `~/.smolmesh/`, which belongs to the real tool).
- **Wire format** (P3, P4, later the broker): newline-delimited JSON-RPC 2.0 over a Unix stream socket. Host socket `~/.smolmesh-spike/agents/<name>.sock`, guest path `/run/smolmesh.sock`. Hooks send a **request** (with an `id`, acked by the host) `{"jsonrpc":"2.0","id":…,"method":"hook","params":{"agent_hint":…,"event":…,"input":<hook stdin JSON>}}`, not a bare notification: P3 found a notification sent while the broker is down is lost silently. Tool calls are requests too. The host timestamps on receipt (guest clocks drift after boot). Hook relays open a connection per call. The MCP shim keeps one connection and redials after any failure (P4: ~200 µs cheaper per call). Every new connection starts with a `hello` request, because inside the VM `connect()` succeeds even when no broker is listening. Long calls use `progress` notifications (host → guest) and `cancel` (guest → host). The broker owns a delegated task independently of the connection waiting on it: a dropped connection must not abort the task.
- **Go:** one module per spike folder (`go 1.27`); guest binaries are `CGO_ENABLED=0 GOOS=linux GOARCH=arm64`.
- **Never:** run `rex skill setup` in a VM, mount the Rex socket into a VM, touch `~/.claude` on the host, install host software globally, or put secrets on a command line.
- **Claude auth in VMs:** reuse the host login, access token only (PLAN.md §6 projection (a)). The token is projected once into `~/.smolmesh-spike/secrets/claude-access-token` (0600; expiry in `.expiresAt`, about 8 h after the host last refreshed). Pass it with `WITH_CLAUDE_TOKEN=1 mkagent.sh …`, which adds `--secret-file CLAUDE_CODE_OAUTH_TOKEN=…`. **Never give a VM the refresh token, and never read the Keychain from a spike**: a VM that refreshes could log out the host Claude, including the session running these spikes. Use `--model haiku` for scripted tests to spare the subscription. Never print, log or commit the token.

## Status (2026-12-17)

**Wave A** (no Claude login) and **wave B** (real Claude) are done. P7's protocol half is done (2026-12-18); its Linux checks wait for Phase 4. Details are in each folder's README.

| PoC | State | Headline |
|---|---|---|
| P1 | Done | Real Claude in a Rex pane works with no wrapper (pass `COLORTERM`, `TZ`, `--permission-mode`; seed `.claude.json`). `claude "<p>"`, `--resume` and `--continue` are interactive. After a Rex restart, `--continue` is back in about 0.3 s. A stopped VM fires no hook, so watch `child_exited` |
| P2 | Done | One bracketed-paste+Enter write submits as exactly one message up to 100 KB, so `--submit` is not needed. Confirm via the `UserPromptSubmit` hook, never the screen. State = hooks + Claude's own OSC 7501 + input-box parse (`claude-box.py`). Stress: 41 delivered, 59 held, 0 corrupted, 0 into a dialog, 0 duplicates |
| P3 | Done | Real hook→state map in `03-hooks-over-socket` (21 events). `PermissionRequest` marks blocked in the same frame (covers AskUserQuestion too). Esc fires `Interrupt`, not `Stop`. Stable idle needs `background_tasks == []`. Acked hooks plus a guest spool survive broker restarts. The SessionStart brief reaches context and re-fires on resume, compact and clear. Port 5001 is smolvm's per-VM log sink: no extra authority |
| P4 | Done | Claude sends a progressToken on every call and shows progress. At 120 s a call moves to a background task, and the result **starts a new turn by itself**: async replies need no typing. Idle abort is at 30 min unless progress arrives, and it is silent (no cancel). Esc, Ctrl-C and TaskStop send cancel. Recommendation: keep `wait=true` with the default backgrounding; the broker owns the task and progresses every 30 s |
| P5 | Done | Template `05-templates-state/out/agent-base.smolmachine` (Debian, 303 MB, about 60 s to build). Cold spawn 0.5 s, warm 0.27 s. The pack forces network on, so egress must always be explicit. Login, `--continue` and `--resume` survive instance recreation |
| P6 | Claude done; other harnesses on paper | The token never enters the VM: `--credential` substitution plus a placeholder in `.credentials.json` with no refresh token (`06-auth-egress/mkclaude-hybrid.sh`). smolvm re-reads the host token file per request, so it refreshes with no restart. Egress: `api.anthropic.com` only, with 4 env vars. Gap: nothing refreshes the Keychain if the host Claude is unused for 8 h or more |
| P7 | Protocol done over a private local sshd; Linux/KVM and `rex -S` wait for a Linux host | 1000 tasks, 50 drops by six methods (cut, kill ssh, kill sshd-session, black hole both ways and one way): **0 lost, 0 duplicated** in 3/3 runs, and 0 lost across 5 remote daemon crashes. The design: `link --stdio` is a stateless pump into the host daemon; `task`, `cancel` and `reply` are acked requests with idempotency keys, sent from a journaled per-peer outbox that resends everything unacked on each hello, with dedupe at the receiver. App ping on both ends, judged on bytes received (2.7 s at 1 s×3); ssh `ServerAlive` misses a hung daemon. Loopback ssh: 63 µs RTT, 72 k msgs/s pipelined, 72 ms connect. Use `-T` (a pty echoes the stream), `BatchMode`, and no ControlMaster (a stuck master hangs redials). The sender must enforce the 16 MiB cap (the receiver can't answer an oversized line); send payloads over 1 MB by reference |
| P8 | CLI side done; Rex.app attach by hand | Rex 1.0.1 .deb in the template (+18 MB, same commit as the host). It runs as the VM's workload, and the host reaches it with `--expose-socket`: no pairing (the bridge is guest uid 0), +1.5 ms. Every tab with no command (new tab, split, `rex new`) is Linux, `agent`, `/workspace`. Events, write, capture and OSC 7501 match the host server, and Rex now sees guest processes. The session survives a VM stop/start (new `instance_id`, blocks back as shells). Run the server as guest root, with tabs dropped to `agent`, so the agent can't drive the attached Rex.app. A pack inherits the build VM's egress policy |
| P9 | Done except `reuse` auth (host login is in the Keychain, not read) | agy 1.5.32 from the cask's pinned GCS tarball (116 MB → one 334 MB binary, build egress `storage.googleapis.com`). `api_key` works via `--credential` (`x-goog-api-key`, host `generativelanguage.googleapis.com`; needs `modelProvider: "gemini"`). In a VM agy uses file token storage (`~/.gemini/antigravity-cli/antigravity-oauth-token`, no D-Bus), format still unknown; OAuth access tokens live 1 h and only a running host agy refreshes them. Seeding `settings.json` + `cache/onboarding.json` skips all first-run screens. Hooks: SessionStart (new conversations only), Pre/PostInvocation, Pre/PostToolUse, Stop (`fullyIdle`, `terminationReason`); no permission hook, but agy's own OSC 7501 gives `blocked` with a kind. MCP 2026-07-28 over the P4 shim with progress, but a **3-minute per-call limit** (`timeoutSeconds` raises it; no background hand-off). One bracketed-paste write = one prompt up to 50 KB. Driven with a scripted fake Gemini endpoint: zero real model calls |

**Wave B** uses the projected access token (no user setup).
