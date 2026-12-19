# P4: MCP bridge, part 1 (no Claude yet)

## Question

Can a stateless stdio MCP shim in the VM forward tool calls to a host process over the bridged agent socket? How long can one call block? What happens when either side dies? (PLAN.md §4.1, §4.2, §10 P4.)

Part 1 answers everything that doesn't need a logged-in Claude. The real Claude Code timeout runs are prepared in [`claude-timeout-test.md`](claude-timeout-test.md) for part 2.

## What was built

Go 1.27, one module, official MCP Go SDK **`github.com/modelcontextprotocol/go-sdk v1.9.1`** (latest on 2026-12-17; the API was looked up with Context7 `/modelcontextprotocol/go-sdk` and checked against the module source).

| Path | What |
|---|---|
| `cmd/shim` → `bin/shim-darwin`, `bin/shim-linux-arm64` (static, 7.5 MB stripped) | stdio MCP server with tools `a2a_ping()` and `a2a_wait(seconds, progress?)`. Every call becomes one JSON-RPC request on `AGENTYARD_SOCK` (default `/run/agentyard.sock`). It holds no state: there is one lazily dialled connection, which is dropped on any error and redialled on the next call. Broker `progress` notifications are relayed as MCP `notifications/progress` only if the client sent a `progressToken`. When the MCP client cancels a call, a `cancel` notification goes to the broker. `AGENTYARD_DIAL=per-call` dials once per call instead. `AGENTYARD_SHIM_LOG` sets a log file |
| `cmd/brokerstub` → `bin/brokerstub` | host stub. `brokerstub [-every 10s] name...` listens on `~/.agentyard-spike/agents/<name>.sock`, so the socket is the identity. `hello` returns the agent name. `a2a_ping` returns a pong with the server time and a per-agent `calls_total`. `a2a_wait` sleeps, sending progress every `-every` if asked. `cancel` aborts an in-flight request |
| `cmd/mcpclient` → `bin/mcpclient` | scripted MCP client (same SDK). It launches any command as the stdio transport and runs ops: `list, ping, ping:N` (latency stats), `wait:S, waitp:S` (with progress token), `waitnt:S` (broker progress, no token), `cancel:S` (client cancels after 2 s), `par:N` (N concurrent waits), `sleep:S`, `restart` |
| `internal/wire` | newline-delimited JSON-RPC 2.0 framing (spikes/README.md wire format) |
| `vm-shim.sh [vm] [exec-args]` | `smolvm machine exec -i --name <vm> -- /opt/agentyard/shim`: the stdio transport into the VM |
| `claude-test/*.json`, `claude-timeout-test.md` | part 2: MCP configs and the exact runs for a real Claude |

Wire format between shim and broker (one JSON object per line):

```text
shim→broker  {"jsonrpc":"2.0","id":1,"method":"hello","params":{"shim":"p4"}}           first message on every new connection
broker→shim  {"jsonrpc":"2.0","id":1,"result":{"agent":"sm-p4-a","server_time":"…"}}
shim→broker  {"jsonrpc":"2.0","id":7,"method":"a2a_wait","params":{"seconds":600,"progress":true}}
broker→shim  {"jsonrpc":"2.0","method":"progress","params":{"id":7,"progress":10,"total":600,"message":"waited 10s of 600s"}}
broker→shim  {"jsonrpc":"2.0","id":7,"result":{…}}                                      or "error":{"code":-32000,"message":"…"}
shim→broker  {"jsonrpc":"2.0","method":"cancel","params":{"id":7}}                       when the MCP client cancels
```

## Setup (exact repro)

```sh
cd spikes/04-mcp-bridge && ./build.sh
mkdir -p guestbin && cp bin/shim-linux-arm64 guestbin/shim

# host-only path
./bin/brokerstub -every 2s sm-p4-host &
export AGENTYARD_SOCK=~/.agentyard-spike/agents/sm-p4-host.sock
./bin/mcpclient -ops list,ping,ping:1000,waitp:7,waitnt:5,wait:3,cancel:30,par:8,restart,ping -- ./bin/shim-darwin

# VM path
./bin/brokerstub sm-p4-a &          # start before the VM (not required, see results)
smolvm machine create --name sm-p4-a -I alpine \
  --mount-socket ~/.agentyard-spike/agents/sm-p4-a.sock:/run/agentyard.sock \
  -v $PWD/guestbin:/opt/agentyard:ro
smolvm machine start --name sm-p4-a
./bin/mcpclient -ops list,ping,ping:1000,waitp:12,cancel:30,restart,ping -- ./vm-shim.sh sm-p4-a
# the 10-minute runs, side by side
./bin/mcpclient -ops ping,wait:600,ping  -- ./vm-shim.sh > logs/vm-wait600-noprogress.log &
./bin/mcpclient -ops ping,waitp:600,ping -- ./vm-shim.sh > logs/vm-wait600-progress.log &

# failure modes (on a second VM sm-p4-b + its own broker, so the long runs aren't disturbed)
pkill -9 -f 'bin/brokerstub sm-p4-b'      # while a wait:20 is in flight, then restart it
smolvm machine exec --name sm-p4-b -- pkill -9 shim
kill -9 <pid of smolvm-bin machine exec>  # the host end of the stdio transport
```

Raw output is in `logs/`.

## Results

Measured on macOS arm64 with smolvm 1.41.4 and an alpine guest, on 2026-12-17.

### Call overhead (1000 sequential `a2a_ping`, MCP client → shim → socket → broker → back)

| Path | p50 | p95 | p99 | max |
|---|---|---|---|---|
| host: `shim-darwin`, persistent connection | 84 µs | 148–215 µs | 228–320 µs | 0.4–1.9 ms |
| host: `AGENTYARD_DIAL=per-call` (dial + hello for each call) | 121 µs | 211 µs | 304 µs | 32 ms (one outlier) |
| **VM: `machine exec -i` stdio, guest shim, `--mount-socket`, persistent** | **243–266 µs** | 295–323 µs | 348–417 µs | 0.5–0.8 ms |
| VM: per-call dial + hello | 450 µs | 553 µs | 616 µs | 0.9 ms |

- Starting a shim and running MCP `initialize`: 4–13 ms on the host. Through `machine exec` it's **21–22 ms** steady and 29–48 ms when other things are running. The first launch of a freshly built binary took 320–380 ms, on both host and VM. The cause is probably first-exec checks, but that's unverified.
- Overhead is negligible next to an LLM turn. Keep the persistent connection; dialling per call costs about 200 µs more in the VM.
- `par:8`, eight concurrent 3 s waits on one session, finished in 3.003 s on both host and VM. The SDK runs tool calls concurrently, and the shim multiplexes them over one socket by id.

### 10-minute `a2a_wait` over `machine exec` (two clients side by side, started 16:58:58)

```text
logs/vm-wait600-noprogress.log
[ 600.033s] a2a_wait map[seconds:600] -> ok after 10m0.004s: {"broker":{…,"progress_sent":0,"waited_s":600.0013…},"progress_token_present":false,…}
[ 600.035s] a2a_ping map[] -> ok after 1ms
logs/vm-wait600-progress.log
[  10.034s]   progress token=tok-1 10.0/600 "waited 10s of 600s"
  … one every 10 s …
[ 590.032s]   progress token=tok-1 590.0/600 "waited 590s of 600s"
[ 600.033s] a2a_wait map[progress:true seconds:600] -> ok after 10m0.003s: {"broker":{…,"progress_sent":59,…},"progress_token_present":true,…}
```

- Both runs succeeded. All 59 progress notifications were relayed broker → shim → MCP `notifications/progress` → client. The session stayed usable afterwards.
- **Host sleep happened during the run.** The Mac idle-slept from 17:01:13 to 17:04:20 (`pmset -g log`, "Entering Sleep state due to 'Idle Sleep' … 187 secs"). Both stdio-over-exec sessions and the socket bridge survived it. The calls finished at 17:12:03, 13 min 05 s of wall time for 600 s of `time.Sleep`: Go's monotonic timers, and those of the client, broker and guest, don't advance while macOS sleeps. Later runs used `caffeinate -i -w <pid>`.
- The SDK client has no default per-call timeout, so these numbers say nothing about Claude's limits. See the Claude Code section below.

### Failure modes

| Case | What happened |
|---|---|
| Broker down, **host** shim | Tool error in about 1 ms: `agentyard broker unreachable (…sm-p4-host.sock: connect: connection refused). The host side is down or restarting; nothing was sent. Retry in a few seconds` (`no such file or directory` after a clean broker exit removes the socket) |
| Broker down, **VM** shim | **The guest `connect()` succeeds anyway.** smolvm's guest-side proxy accepts the connection, and then the first write or read fails (`write: broken pipe` / `read: connection reset by peer`, on `@->/run/smolvm/published-sockets/6100.sock`). Without a handshake this looked exactly like "lost mid-call, outcome unknown". **Fix: the shim sends `hello` on every new connection and only counts it as up after a reply.** After that: `agentyard broker unreachable (/run/agentyard.sock: no broker behind the socket (read …: connection reset by peer))…` |
| VM created and started **before the host socket existed** | Fine. Calls fail as above until `brokerstub` starts, and then succeed with no VM restart |
| Broker `kill -9` mid-call (host and VM) | `a2a_wait 20` returned a tool error at the instant of the kill: `lost the agentyard broker connection mid-call after 3s (broker closed the connection). The host may have restarted; this call's outcome is unknown. Retry (the next call reconnects)`. Calls made while the broker was down failed fast. **The first call after the restart succeeded on the same shim and the same MCP session.** The restarted broker removes and recreates the socket file, and smolvm's proxy reaches the new listener (it evidently dials the host path for each guest connection) |
| Shim `kill -9` inside the VM mid-call | MCP client: `connection closed: calling "tools/call": EOF`. Broker: `conn=3 closed (EOF); abandoning 1 in-flight request(s)` within 1 ms, and it aborts the wait. A new shim worked at once. `calls_total` carried on from the broker (5 → 7), so the state lived in the broker and the shim restart lost nothing |
| Host end of the transport (`smolvm-bin machine exec`) `kill -9` mid-call | The guest shim dies with it, with no orphan left in `ps`. The broker sees EOF, and the client sees EOF. The real process is `…/libexec/smolvm-bin machine exec …`, because the Homebrew `smolvm` wrapper execs it. A `pkill -f 'smolvm machine exec'` matches nothing: watch for this when supervising |
| Client closes stdin (normal MCP shutdown) | The shim logs `stdin closed, exiting` and exits in 1–6 ms. The broker closes the connection |
| Client cancels (Go SDK `ctx` deadline → `notifications/cancelled`) | The shim's handler context was cancelled. It sent `cancel`, and the broker logged `cancel id=1` and `a2a_wait aborted after 2.002s`. The next call on the same session was OK. **End-to-end cancellation works**, if the MCP client sends `notifications/cancelled` (unverified for Claude, see T6) |
| Progress requested but **no progress token** from the client (`waitnt`) | The broker sent progress and the shim dropped it, as the MCP spec requires. The call succeeded. The result reports `"progress_token_present": false` |
| Broker restart | Loses the stub's in-memory state (`calls_total` went back to 1). This is expected: the real broker must persist tasks (SQLite, §5) |

## What Claude Code does with long MCP calls (docs; not yet observed)

These sources were fetched on 2026-12-17. The host has Claude Code `2.1.351`.

- **There is no per-request timer for stdio servers.** env-vars, `MCP_TOOL_TIMEOUT`: "Timeout in milliseconds for MCP tool execution (default: 100000000, about 28 hours). For an HTTP, SSE, or claude.ai connector server, each request also times out after 60 seconds by default … Stdio and WebSocket servers have no per-request timer." (https://code.claude.com/docs/en/env-vars)
- **There is an idle timeout, which progress resets.** `CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT`: "When a stdio … MCP server sends no response and no progress notification for this long, the tool call aborts with an error … Overrides the per-transport defaults of 300000 (5 minutes) for network servers and 1800000 (30 minutes) for stdio servers. Set to `0` to disable … Requires Claude Code v2.1.187 or later. Before v2.1.203, stdio servers were exempt from the idle timeout." (env-vars) mcp page: "By default, a call with no response or progress fails after 30 minutes on stdio servers." (https://code.claude.com/docs/en/mcp)
- **The per-server cap ignores progress.** mcp page: per-server `timeout` "caps the whole call, even while the server reports progress, and overrides `MCP_TOOL_TIMEOUT`". It also raises that server's idle window to at least `timeout`.
- **Long calls move to the background after 2 minutes.** mcp page: "An MCP tool call in the main conversation that runs past two minutes moves to a background task. Claude keeps working and gets the result when the call ends." Set `CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS` (default 120000, `0` = off, v2.1.212+). This doesn't apply to subagent calls or to non-interactive (`-p`) runs unless `CLAUDE_AUTO_BACKGROUND_TASKS=1`. Stopping the task in `/tasks` means "Claude doesn't get the result, and the server may still finish the work."
- **Claude Code supports the MCP tasks extension.** These are server-run long jobs: `tools/call` returns once the server accepts the job, Claude follows the job in `/tasks`, and stopping it sends `tasks/cancel`. The mcp page says "Outside cloud sessions … a task in the background has no Claude Code time limit by default." The Go SDK v1.9.1 has **no** tasks API: ROADMAP.md lists "SEP-1686 (experimental): Implement Tasks" (go-sdk issue #626).
- `MCP_TIMEOUT`: server startup, default 30 s. That is no issue: shim startup over `machine exec` is about 22 ms. `MAX_MCP_OUTPUT_TOKENS`: default 25000. `BASH_DEFAULT_TIMEOUT_MS` (2 min) is unrelated.
- **Unverified (part 2 answers these):** whether Claude sends a `progressToken` on `tools/call`, since without one progress can't reset the idle timer; whether the UI shows progress; whether `Esc` on a plain (non-task) call sends `notifications/cancelled`; and how Node's timers behave across host sleep.

## Answers (PLAN.md §10 P4 checks)

| Check | Answer |
|---|---|
| Claude Code's MCP tool timeout, and whether it's configurable | **Pending part 2** (`claude-timeout-test.md` T1, T2, T4). Per the docs, stdio has no per-request limit, a **30 min idle** limit (`CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT`) and a **28 h** total (`MCP_TOOL_TIMEOUT` or per-server `timeout`), all configurable. Also, interactive calls **auto-background after 2 min** (`CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS`) |
| Whether progress notifications keep a long call alive | **Transport side: yes, proven.** Broker → shim → MCP progress works over `machine exec` for 10 min (59 of 59 delivered). **Claude side: pending** (T3). The docs say progress resets the idle timer but not the total cap, and it only works if Claude sends a progress token |
| Behaviour when the host side is down or restarts mid-call | **Answered.** Down: an immediate, clear tool error (needs the `hello` handshake in the VM, because the guest dial always succeeds). Restart mid-call: the in-flight call gets a tool error saying the outcome is unknown. The next call reconnects transparently, with no shim, MCP session or VM restart |
| A shim restart loses nothing | **Answered: yes for state.** The broker keeps everything and a new shim works at once. An *in-flight* call dies with its shim (the broker sees EOF in under 1 ms), so long-running work must be owned by the broker, not by the waiting connection |
| Done when: a 10-minute `a2a_wait` succeeds | **Transport: done**, with and without progress, over `machine exec` (`ok after 10m0.004s` / `10m0.003s`). **Claude: pending** (T1) |
| Decides: whether `wait=true` can be the default | **Provisional: yes, but its meaning changes.** In an interactive main conversation Claude moves the call to the background at 2 min and keeps working, and the result arrives when the call ends. That isn't "pauses the turn". Final call after T3 and T5 |

## Proposed plan changes

1. **§4.2 Synchronous:** replace "limited by the harness's MCP tool timeout … agentyard switches to async if the wait runs too long" with the real limits. Stdio has no per-request limit, a 30 min *idle* limit reset by progress (if Claude sends a token, still pending), and a 28 h cap. And: "In an interactive session Claude Code backgrounds any MCP call still running after 2 min (`CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS`). Claude keeps working and gets the reply when the call returns." Decide whether agentyard sets `CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS=0` in agent VMs to get true blocking, or leans on backgrounding. Backgrounding looks better: it's async without needing P2 typing for the reply.
2. **§4.2:** the broker sends progress at most every 60 s on every waiting `a2a_send_task` (10 s in the spike). It's cheap and guards the idle timer. The broker should also cap `wait` below the idle limit and return `{status: working, task_id}` instead of letting Claude abort the call.
3. **§4.2 / §11:** consider the **MCP tasks extension** for `a2a_send_task`. Claude Code already handles tasks: `/tasks`, `tasks/cancel`, no time limit. It maps onto A2A `SendMessage`/`GetTask`/`CancelTask`, but Go SDK v1.9.1 doesn't implement it yet (roadmap SEP-1686).
4. **Wire format (spikes/README.md, §5):** add a `hello` request as the first message on every connection. The broker replies with the agent name (from the socket path). It's needed because **inside a smolvm guest, `connect()` on a `--mount-socket` path succeeds even when the host isn't listening**. Add `progress` (broker → shim, `{id, progress, total, message}`) and `cancel` (shim → broker, `{id}`) notifications as used here.
5. **§2.1/§5 broker semantics:** a delegated task must not be tied to the caller's connection. The stub aborts on EOF, but the real broker must keep the task running and only drop the *waiter*, so that a shim, `exec` or Claude restart leaves work and the reply intact. The reply then goes out by `a2a_get_task` or by async delivery.
6. **Ops note (§5 supervisor):** the long-lived process is `…/libexec/smolvm-bin machine exec`, not `smolvm`. Host sleep pauses every Go monotonic timer, so a 10 min wait took 13 min of wall time. Broker deadlines that should follow wall time need explicit wall-clock checks.

## Open questions

- Part 2 (needs a login): T1 to T6 in `claude-timeout-test.md`. The biggest question is whether Claude sends `progressToken`.
- Does `Esc` or `/tasks` stop on a plain MCP call send `notifications/cancelled`, or does it only stop waiting? This decides whether the broker can rely on `cancel`.
- Under auto-backgrounding, does a backgrounded MCP result reach Claude while it's idle at the prompt (does it start a new turn?) or only at its next turn?
- After a VM stop and start, does the guest `/run/agentyard.sock` keep working? P3 covers this, and it wasn't retested here.

---

# Part 2 (real Claude)

Claude Code `2.1.351`, logged in inside the VM (projected access token, `--model haiku`), run interactively in Rex. Measured 2026-12-17, 17:40–18:15 IST. Only the in-VM variants were run: host `claude` was never started.

## Setup

```sh
cd spikes/04-mcp-bridge
# guestbin/ (mounted at /opt/agentyard): shim, mcp-tee.sh, mcp-<tag>.json (tags a1..a5, b1)
#   mcp-tee.sh <tag> runs the shim with AGENTYARD_SHIM_LOG=/state/shim-<tag>.log and copies the raw
#   MCP stdio to /state/mcp-<tag>.in.log (Claude → shim) and /state/mcp-<tag>.out.log (shim → Claude)
#   mcp-<tag>.json: {"mcpServers":{"agentyard":{"command":"/opt/agentyard/mcp-tee.sh","args":["<tag>"]}}}
cp -R ../_fixtures/frontend/. part2/ws-a/; cp -R ../_fixtures/frontend/. part2/ws-b/
caffeinate -i -t 14400 &                                   # part 1: host sleep stalls every timer
./bin/brokerstub -every 10s sm-p4-a > logs/part2/broker-a.log 2>&1 &
./bin/brokerstub -every 10s sm-p4-b > logs/part2/broker-b.log 2>&1 &   # second VM, for broker kills
for v in a b; do
  WITH_CLAUDE_TOKEN=1 ../05-templates-state/mkagent.sh sm-p4-$v part2/ws-$v \
    --allow-host api.anthropic.com --allow-host claude.ai --allow-host platform.claude.com --allow-host claude.com \
    -v $PWD/guestbin:/opt/agentyard:ro
done
rex new sm-p4 --window shell
# part2/launch.sh <tag> <vm> [ENV=VAL…] opens a Rex window running:
#   smolvm machine exec -it --name <vm> [-e ENV=VAL…] -- claude --model haiku --strict-mcp-config \
#     --mcp-config /opt/agentyard/mcp-<tag>.json --allowedTools mcp__agentyard__a2a_wait,mcp__agentyard__a2a_ping \
#     --debug-file /state/debug-<tag>.log
./part2/launch.sh a1 sm-p4-a                                                   # defaults
./part2/launch.sh a2 sm-p4-a CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS=0              # held
./part2/launch.sh a3 sm-p4-a CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS=0 CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT=60000
./part2/launch.sh a4 sm-p4-a CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS=0              # default 30 min idle
./part2/launch.sh a5 sm-p4-a CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT=150000           # idle while backgrounded
./part2/launch.sh b1 sm-p4-b                                                   # Esc, Ctrl-C, broker kills
rex block call -s sm-p4 -b <tag> resize '{"columns":110,"rows":45}'
# first launch per state dir: theme (enter), security notes (enter), trust /workspace (down, enter;
# the default selection is "No, exit")
rex send -s sm-p4 -b a1 'Call the agentyard a2a_wait tool once with seconds=180 and progress=true. When it returns, print the raw tool result verbatim.'
rex send-key -s sm-p4 -b a1 enter
rex capture -s sm-p4 -b a1 --trim
```

Every prompt had the same shape: "Call the agentyard a2a_wait tool once with seconds=N and progress=P. Print the raw tool result verbatim, or the exact error text if it failed. Do not retry." Esc and Ctrl-C were sent with `rex send-key … escape` / `ctrl+c`. The broker was killed with `kill -9 $(pgrep -f 'bin/brokerstub -every 10s sm-p4-b')` and restarted with the same command. Raw logs: `logs/part2/` (broker logs, timeline, MCP stdio copies, shim logs, the `agentyard` lines of each Claude debug log).

## Results

### What Claude sends (raw stdio, `mcp-a1.in.log`)

Claude speaks the **2026-07-28 protocol** ("protocolEra":"modern"). There is no `initialize`: it sends `server/discover` and `subscriptions/listen`, then `tools/list` and `tools/call`. Go SDK v1.9.1 answers all of them (it lists `supportedVersions` 2026-07-28 … 2024-11-05). Every request carries the client capabilities in `_meta`, including the tasks extension:

```text
{"jsonrpc":"2.0","id":"server-discover-probe-1","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",…,"io.modelcontextprotocol/clientCapabilities":{"roots":{"listChanged":true},"elicitation":{"form":{},"url":{}},"extensions":{"io.modelcontextprotocol/tasks":{}}}}}}
← {"jsonrpc":"2.0","id":"server-discover-probe-1","result":{…,"supportedVersions":["2026-07-28","2025-11-25","2025-06-18","2025-03-26","2024-11-05"],"capabilities":{"logging":{},"tools":{"listChanged":true}}}}
{"method":"tools/call","params":{"name":"a2a_wait","arguments":{"seconds":180,"progress":true},"_meta":{…,"claudecode/toolUseId":"toolu_01Uj8ECTmKPdLfxrywbAshbY","progressToken":2}},"jsonrpc":"2.0","id":2}
← {"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":2,"message":"waited 10s of 180s","progress":10.001268916,"total":180}}
```

Across all six sessions: 12 `server/discover`, 6 `subscriptions/listen`, 6 `tools/list`, 18 `tools/call`, 3 `notifications/cancelled` from Claude, and 177 `notifications/progress` back. No `tasks/*` method and no `task` field in any `tools/call`. **Every `tools/call` had a `progressToken`** (the shim reported `"progress_token_present":true` in all 18 results, even with `progress=false`).

### Runs

| Run | Settings | What happened | Evidence |
|---|---|---|---|
| a1: wait 180 s, progress | defaults | 0–120 s: tool row `● Calling agentyard · 48s… ⎿ waited 40s of 180s (22%)`. **At 120 s it moved to the background** and the turn ended: Claude said "moved to the background as task kstrsmzou … I'll print the raw result verbatim when the completion notification arrives". Status line `1 MCP task · ↓ to manage`. **At 180 s Claude started a new turn by itself**: `● MCP task kstrsmzou (agentyard/a2a_wait) completed.` then printed the result | tool_result at 120 s (transcript): `MCP tool "agentyard/a2a_wait" is still running after 120s. It was moved to the background as task kstrsmzou and keeps running; you'll receive a notification with the result when it completes. You can keep working in the meantime. To stop it, use TaskStop with task_id "kstrsmzou". Note: it does not survive exiting this session.` At 180 s a `<task-notification><task-id>kstrsmzou</task-id><status>completed</status>…<result>{…}` was enqueued, and the next API request carries `cc_turn_origin=task_notification` |
| a2: wait 180 s, progress | `AUTO_BACKGROUND_MS=0` | **Held the turn for the whole call**: `✻ Churned for 3m 4s`, result printed in the same turn, no background task | debug: `still running (150s elapsed)` … `completed successfully in 3m 0s` |
| a3: wait 120 s, **no** progress | `IDLE_TIMEOUT=60000`, `AUTO_BG=0` | **Failed at 60 s** with a tool error | debug `12:12:15.826 Tool 'a2a_wait' aborting: no response or progress notification for 60s (idle timeout 60s)`; tool error: `MCP server "agentyard" tool "a2a_wait" sent no response or progress for 60s; aborting. If this server is configured in your MCP settings, set a per-server "timeout" (ms) to allow longer silent runs for just this server; otherwise set CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT (ms) globally (0 disables).` **No `notifications/cancelled` was sent**: the broker ran on and finished the wait at 120 s (`conn=2 id=2 a2a_wait done after 2m0.001s`), and the shim wrote the result to a request Claude had dropped |
| a3: wait 120 s, progress every 10 s | same | **Survived**: `{"broker":{…,"progress_sent":11,…,"waited_s":120.001…},"progress_token_present":true,"shim_elapsed_ms":120001}` | progress resets the idle timer |
| a5: wait 300 s, no progress | `IDLE_TIMEOUT=150000`, auto-background on | Backgrounded at 120 s, then **the idle timer still fired at 150 s, in the background**: new turn `● MCP task k0oo14zgo (agentyard/a2a_wait) failed.` `Task failed: MCP server "agentyard" tool "a2a_wait" sent no response or progress for 150s; aborting. …` Again no cancel: broker `done after 5m0.002s` | idle timeout applies to background tasks too |
| a4: wait 1900 s, no progress | `AUTO_BG=0`, **default idle** | **Failed at exactly 1800 s** (30 min): `MCP server "agentyard" tool "a2a_wait" sent no response or progress for 1800s; aborting. …` | debug `12:45:12.406Z Tool 'a2a_wait' aborting: no response or progress notification for 1800s (idle timeout 1800s)`. No cancel reached the broker (conn=4 has no cancel or abort line) |
| b1: wait 120 s, **Esc** at 11 s | defaults | UI: `No result recorded for 1 call` / `Interrupted · What should Claude do instead?`. **Claude sent `notifications/cancelled`**, the shim sent `cancel`, the broker aborted | in: `{"method":"notifications/cancelled","params":{"requestId":2,"reason":"AbortError: user-cancel",…}}`; shim `id=2 a2a_wait cancelled by MCP client after 11.137s`; broker `cancel id=2` / `a2a_wait aborted after 11.135s (context canceled)` (0.2 ms apart). The next `a2a_ping` used the same connection (conn=1). Haiku later described the call as "rejected", not cancelled |
| b1: **Ctrl-C** at 12 s | defaults | Same as Esc: `notifications/cancelled` `reason":"AbortError: user-cancel"`, broker `cancel id=4` / `aborted after 12.371s` | |
| a5: wait 400 s, progress; after backgrounding, "Stop that task with TaskStop" | defaults | `● Stop Task ⎿ agentyard/a2a_wait · stopped`. **TaskStop also sends `notifications/cancelled`** (`"reason":"AbortError: The operation was aborted."`), broker `cancel id=3` / `aborted after 2m14.694s`. Claude: "The stop is fire-and-forget, so the MCP server hasn't confirmed it" | |
| b1: wait 120 s, broker `kill -9` at 28 s | defaults | Tool error in-turn: `lost the agentyard broker connection mid-call after 28s (broker closed the connection). The host may have restarted; this call's outcome is unknown. Retry (the next call reconnects)`. Claude didn't retry (as told) and said the outcome is unknown. `a2a_ping` while down: `agentyard broker unreachable (/run/agentyard.sock: no broker behind the socket (read unix @->/run/smolvm/published-sockets/6100.sock: read: connection reset by peer)). The host side is down or restarting; nothing was sent. Retry in a few seconds`. **After the restart, the next `a2a_ping` succeeded** on the same shim and Claude session (`calls_total":1`, the stub lost its state as expected) | broker-b.log |
| b1: wait 300 s, progress, broker `kill -9` at 153 s (backgrounded) | defaults | New turn by itself: `● MCP task kviz9gndt (agentyard/a2a_wait) failed.` `Task failed: lost the agentyard broker connection mid-call after 2m33s (broker closed the connection). …` After restarting the broker, `a2a_ping` succeeded | |
| a1: wait 400 s, progress; after backgrounding, `/exit` | defaults | Claude asked first: `Background work is running · The following will stop when you exit: MCP task · agentyard/a2a_wait` with `1. Exit and stop tasks / 2. Move to background and exit / 3. Stay`. With 1, Claude closed the shim's stdin. No `notifications/cancelled` was written, but the SDK cancelled the handler on stdin close, so the broker still got `cancel id=5` / `aborted after 2m21.086s`, then `closed (EOF)` | shim: `cancelled by MCP client after 2m21.086s`, `stdin closed, exiting` |
| a1: wait 600 s, progress | defaults | Backgrounded at 120 s (task kzolkgkll). At 3 min a new prompt "read README.md and tell me its first line, then call a2a_ping" ran normally **while the wait was in flight** (concurrent call on the same shim). The task panel (`↓`, `enter`) showed `agentyard/a2a_wait · MCP task · Status: working · 60% · waited 360s of 600s · Runtime: 4m 9s · x to stop`. At 600 s: `● MCP task kzolkgkll (agentyard/a2a_wait) completed.` and the result `{"broker":{…,"progress_sent":59,…,"waited_s":600.002…},"progress_token_present":true,"shim_elapsed_ms":600005}` in a new turn | broker `conn=1 id=3 a2a_wait done after 10m0.001s, 59 progress sent` |
| a2: wait 600 s, progress | `AUTO_BG=0` | Held one turn for the whole call: `✻ Sautéed for 10m 3s`, result `{…"progress_sent":59,…"waited_s":600.001177},"progress_token_present":true,"shim_elapsed_ms":600002}`. The UI showed `waited Ns of 600s (P%)` under the tool row throughout | broker `conn=3 id=3 … done after 10m0.001s, 59 progress sent`; debug `completed successfully in 10m 0s` |

Claude's debug log prints `Tool 'a2a_wait' still running (Ns elapsed)` every 30 s. It logs nothing explicit at the backgrounding moment. The idle abort is logged as above.

## Answers

1. **Progress token: yes, always.** Every `tools/call` from interactive Claude carries `_meta.progressToken` (also `_meta["claudecode/toolUseId"]`). **The UI shows progress**: the tool row shows the progress `message` and `progress/total` as a percentage (`⎿ waited 40s of 180s (22%)`), and the background-task panel shows `Status: working · 60% · waited 360s of 600s`. Progress does reset the idle timer (a3).
2. **Auto-background: yes, at 120 s exactly.** Claude gets a synthetic tool result ("still running after 120s … moved to the background as task <id> … you'll receive a notification …") and carries on. With nothing else to do it ends the turn; given a new prompt it works normally (file reads and other calls to the same server run while the wait is in flight). **The result comes back by itself**: when the call returns, a `<task-notification>` is queued and Claude starts a new turn (`cc_turn_origin=task_notification`) with the result, with no typing into the pane. Failures come back the same way (`MCP task … failed.` + `Task failed: <error>`). The task dies with the Claude session ("does not survive exiting this session"). **With `CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS=0` the call holds the turn** until it returns: 3 min 4 s and 10 min 3 s turns.
3. **Idle timeout: as documented, and it also applies after backgrounding.** `IDLE_TIMEOUT=60000`: a silent 120 s wait failed at 60.0 s. With progress every 10 s it survived. A silent backgrounded call failed at the idle limit too (150 s). **The idle abort sends no `notifications/cancelled`**: the broker keeps waiting and later delivers a result nobody reads. **The default is confirmed: a silent call fails at exactly 1800 s** (a4, held mode).
4. **Esc, Ctrl-C and TaskStop all send `notifications/cancelled`** (`AbortError: user-cancel` for Esc and Ctrl-C, `AbortError: The operation was aborted.` for TaskStop). The shim turned each into a broker `cancel` within 0.2 ms, and the broker aborted. `/exit` while a task runs asks first. "Exit and stop tasks" sends no `notifications/cancelled` but closes the shim's stdin, and the shim turns that into a `cancel` too. The session and the shim connection stay usable after Esc, Ctrl-C and TaskStop. **Only the idle-timeout abort is silent.**
5. **10-minute wait, end to end through Claude: done, both ways.** Backgrounded (default): reply delivered in a new turn at 600 s, 59/59 progress relayed, the agent usable meanwhile. Held (`AUTO_BACKGROUND_MS=0`): one 10 min 3 s turn with live progress in the tool row.
6. **Tasks extension: Claude offers it, the server doesn't, and Claude falls back cleanly.** Claude advertises `clientCapabilities.extensions["io.modelcontextprotocol/tasks"]`. The Go SDK v1.9.1 server declares only `logging` and `tools`, so Claude sends plain `tools/call` (no `task` field, no `tasks/*` calls) and does its own client-side backgrounding. The "MCP task" ids (`kstrsmzou`…) are Claude's, not the server's. No errors or warnings.
7. **Broker restart mid-wait:** the call ends at once with the shim's error ("lost the agentyard broker connection mid-call after 28s … outcome is unknown. Retry (the next call reconnects)"), in-turn if held, or as a `Task failed:` notification in a new turn if backgrounded. Claude follows the text: it reports the outcome as unknown and only retries if allowed. While the broker is down, calls fail in milliseconds with "unreachable … nothing was sent". **The first call after the restart succeeds** on the same shim and Claude session, with no restart of anything.

## Proposed plan changes

**§4.2, replace the "Synchronous" paragraph with:**

> **`wait=true` (the default for scenario 1): wait in the call, hand off to the background at 2 min.** Interactive Claude always sends a progress token and moves any MCP call still running after 120 s to a background task. So a delegation that finishes within 2 min returns inside frontend's turn, like a subagent call. A longer one becomes a Claude background task: frontend stays usable, and when backend replies, the result arrives as a task notification that starts a new frontend turn by itself (P4). That is async delivery without typing into the pane, so it needs none of the §3 guards.
>
> - agentyard leaves `CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS` at its default (120000). Setting it to `0` holds the turn for the whole delegation (verified for 10 min), which locks the pane, and Esc then cancels the wait. Leave `CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT` unset (30 min on stdio) and set no per-server `timeout` (it caps the whole call even with progress).
> - While a call waits, the broker sends a `progress` notification **every 30 s** (P4 used 10 s, and survived a 60 s idle limit). The message is the peer's live state (`backend: working · turn 3 · 4m12s`). Send `total` only when it's meaningful, because the UI shows `progress/total` as a percentage.
> - **The wait is capped at `timeout` (default 30 min, at most 60 min).** At the cap the broker returns a normal result `{status: "working", task_id, note: "still running; the reply will be delivered to you"}`, never an error. The reply then goes out by §3.
> - **The waiter is not the task.** The broker owns the task. The call is only one way to deliver the reply. When the waiter is gone, the reply goes out by §3 (async delivery) instead. Gone means: a `cancel` (Esc, Ctrl-C and TaskStop all send `notifications/cancelled`, and `/exit` → "Exit and stop tasks" closes stdin, which the shim turns into `cancel`), the connection closing (shim or exec died; background tasks don't survive a Claude exit), or a broker restart. A `cancel` stops the waiting only; it does **not** `CancelTask` the peer. Cancelling backend's work takes an explicit `a2a_cancel_task(task_id)`.
> - **The task id goes out first.** The broker sends the `task_id` in the first `progress` notification at once. The shim then puts it into any error ("lost the broker connection; task t-81 is still owned by the broker; call `a2a_get_task("t-81")`"), so Claude can recover after a broker restart instead of guessing.
> - Non-interactive runs (`-p`) and subagents don't auto-background: the call holds the turn until the reply or the cap, kept alive by the 30 s progress.

**§4.2 Asynchronous:** add "Also used for the reply to a `wait=true` call whose waiter has gone (see above)."

**§11 / later:** the MCP tasks extension. Claude already advertises `io.modelcontextprotocol/tasks`. Once the Go SDK implements it (SEP-1686), `a2a_send_task` could return a server-side task instead of relying on client-side backgrounding, which might survive a Claude restart. That's not needed for scenario 1.

**Guest MCP server (Phase 2):** Claude 2.1.351 uses MCP protocol **2026-07-28** (`server/discover`, `subscriptions/listen`, no `initialize`). The guest server must support it. Go SDK v1.9.1 does. Log `_meta["claudecode/toolUseId"]` with each call in the audit trail; it ties the broker task to Claude's transcript.

**Broker (§5):** the idle-timeout abort sends no `notifications/cancelled`. With 30 s progress it shouldn't happen, but a result written to a request that Claude dropped is lost silently. Mark a reply as delivered only after the turn shows it (P3 hooks), or always also record it for `a2a_check_inbox`.

**spikes/README.md status line for P4:** "Done. A 10-minute `a2a_wait` passes end to end through interactive Claude in a VM, both backgrounded and held. Claude always sends a progress token; Esc, Ctrl-C and TaskStop send `cancel`; the idle abort doesn't."

## Open questions

- **A task notification while a human is typing in the pane.** It is queued (`queue-operation enqueue`) and starts a turn when Claude is idle. Whether it waits for a half-typed prompt, or what happens if the human submits first, wasn't tested. P2/§3 should check it: it's the one way this path can still interrupt a human.
- **"Move to background and exit"** (the `/exit` dialog's option 2 while an MCP task runs) wasn't tried. Inside `machine exec -it` it's unclear what keeps running, or where. agentyard shouldn't depend on it.
- Does `claude --continue` after a restart know about a task that was in the background? Probably not. The §3 fallback covers it either way.
- The `MCP_TOOL_TIMEOUT` 28 h cap wasn't tested, and doesn't matter with a 30–60 min broker cap.
- `progress` without `total`: how the UI shows it wasn't checked (the stub always sends `total`).
