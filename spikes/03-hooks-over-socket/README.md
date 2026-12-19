# P3: Hooks over the socket (first half: transport)

## Question

Can hooks inside a smolvm VM reach a host process over a socket bridged in with `--mount-socket`, with the socket path as the agent's identity, quickly enough to drive delivery? (PLAN.md §10 P3.)

This half tests the transport with **simulated** hook events (sample hook JSON piped into the relay) in plain `alpine` VMs. The checks that need a real, logged-in Claude are marked **pending** below and are left for the second half.

## What's here

| Path | What |
|---|---|
| `cmd/hostd/` | Host listener (darwin). One Unix socket per agent name, NDJSON JSON-RPC 2.0, prints a timeline, derives a state per agent. |
| `cmd/hook-relay/` | Guest binary a Claude Code hook calls (static linux/arm64). Also has a `ping` benchmark. |
| `cmd/vsockprobe/` | Guest probe for the spoofing check: scans AF_VSOCK ports on the host CIDs and can send `whoami` to an open one. |
| `wire/` | Shared message types. |
| `samples/*.json` | Simulated hook stdin for SessionStart, UserPromptSubmit, PermissionRequest, Notification (permission_prompt, idle_prompt), Stop. |
| `samples/claude-hooks.settings.json` | Draft Claude Code hooks settings that wire the events to `hook-relay` (for the second half). |
| `cmd/screenwatch/`, `render-settings.sh`, `results/` | Added in part 2 (see "Part 2 (real Claude)" below). Part 2 also changed `hook-relay` (every hook is now an acked request, with a guest spool) and `hostd` (`hello`, final state mapping, `hostd replay`). |
| `bin/` | Built binaries: `bin/hostd` (darwin), `bin/linux-arm64/{hook-relay,vsockprobe}`, `bin/hook-relay-darwin` (for testing on the host). |

### hostd

```text
hostd [-dir ~/.agentyard-spike/agents] [-log events.jsonl] <agent>...   # listen
hostd stats events.jsonl                                               # p50/p95 of one-way latency per agent/method/event
```

- Listens on `<dir>/<agent>.sock` for each name (mode 0600). A stale socket file is replaced; one that a live listener answers on is refused (`... is in use by another listener`, exit 1). SIGINT/SIGTERM closes and removes its sockets.
- **The agent is whatever socket the connection came in on.** `params.agent_hint` is printed only when it disagrees (`(payload hint "x" ignored)`) and is never used.
- Methods: `hook` (notification, or a request for `SessionStart`, which gets `{"stdout":"<peer brief>"}`), `ping` (`{"agent","host_recv_ns"}`), `whoami` (`{"agent"}`). Unknown methods with an `id` get `-32601`.
- Timeline line: `time  agent  conn=N  method  event  lat=…  state prev->next`. `lat` is host receive time minus the guest's `sent_ns`, so it includes guest–host clock offset (see Results; use `ping` for true numbers). Set `HOSTD_PRINT_PINGS=1` to print pings too.
- State rule (a guess for now, confirmed in the second half): `SessionStart`/`Stop` → idle, `UserPromptSubmit`/`PreToolUse`/`PostToolUse` → working, `PermissionRequest` or `Notification{notification_type: permission_prompt|elicitation_dialog}` → blocked, `Notification{idle_prompt}` → idle, `SessionEnd` → stopped.

### hook-relay

```text
hook-relay <Event>        < hook-stdin.json    # one "hook" notification, exit 0
hook-relay SessionStart   < hook-stdin.json    # request; prints the host's reply text to stdout
hook-relay ping [N]       # N round trips on fresh connections, N on one connection, clock offset
env: AGENTYARD_SOCK (default /run/agentyard.sock), AGENTYARD_AGENT (hint only), AGENTYARD_DEBUG=1 (errors to stderr)
```

- Always exits 0, never prints anything except the SessionStart brief. Event name is `argv[1]`, falling back to the input's `hook_event_name`.
- Bounded: stdin read 1 s max (skipped if stdin is a tty), dial 250 ms, whole notification 500 ms from process start, SessionStart 2 s. Missing socket → silent exit 0.
- Wire line: `{"jsonrpc":"2.0","method":"hook","params":{"agent_hint":"sm-p3-a","event":"Stop","sent_ns":…,"input":<hook stdin JSON>}}` (plus `"id":1` for SessionStart). Non-JSON stdin is sent as a JSON string.

## Setup (exact repro)

```sh
cd spikes/03-hooks-over-socket
go build -o bin/hostd ./cmd/hostd
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o bin/linux-arm64/hook-relay ./cmd/hook-relay
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o bin/linux-arm64/vsockprobe ./cmd/vsockprobe

mkdir -p ~/.agentyard-spike/agents ~/.agentyard-spike/p3
./bin/hostd -log ~/.agentyard-spike/p3/events.jsonl sm-p3-a sm-p3-b &    # timeline on stdout

for n in sm-p3-a sm-p3-b; do
  smolvm machine create --name $n --image alpine \
    --mount-socket ~/.agentyard-spike/agents/$n.sock:/run/agentyard.sock \
    -v $PWD/bin/linux-arm64:/opt/agentyard:ro -v $PWD/samples:/samples:ro \
    -e AGENTYARD_AGENT=$n
  smolvm machine start --name $n
done

# simulated events
smolvm machine exec --name sm-p3-a -- sh -c '
  R=/opt/agentyard/hook-relay; S=/samples
  $R SessionStart < $S/SessionStart.json            # prints the brief
  $R UserPromptSubmit < $S/UserPromptSubmit.json
  $R PermissionRequest < $S/PermissionRequest.json
  $R Notification < $S/Notification-permission.json
  $R Stop < $S/Stop.json
  $R Notification < $S/Notification-idle.json'

# latency
smolvm machine exec --name sm-p3-a -- /opt/agentyard/hook-relay ping 200
smolvm machine exec --name sm-p3-a -- sh -c 'i=0; while [ $i -lt 200 ]; do
  /opt/agentyard/hook-relay UserPromptSubmit < /samples/UserPromptSubmit.json; i=$((i+1)); done'
./bin/hostd stats ~/.agentyard-spike/p3/events.jsonl      # subtract the ping clock offset
smolvm machine exec --name sm-p3-a -- sh -c 'time sh -c "i=0; while [ \$i -lt 1000 ]; do
  AGENTYARD_SOCK=/run/nope.sock /opt/agentyard/hook-relay Stop < /samples/Stop.json; i=\$((i+1)); done"'

# spoofing
smolvm machine exec --name sm-p3-a -- /opt/agentyard/vsockprobe whoami 2 6100
smolvm machine exec --name sm-p3-a -- /opt/agentyard/vsockprobe scan 1-65535 2      # ~2 min
smolvm machine exec --name sm-p3-a -- /opt/agentyard/vsockprobe scan 1-2048 1 3 4

# cleanup
kill %1; for n in sm-p3-a sm-p3-b; do smolvm machine stop --name $n; smolvm machine delete --name $n; done
```

Lifetime checks: `kill` hostd and fire events; restart hostd and fire again; `machine stop`/`start` and fire again; create and start `sm-p3-c` with `--mount-socket` pointing at a socket that does not exist yet, fire, then start a hostd for `sm-p3-c` and fire again without touching the VM.

## Results

Environment: macOS arm64, smolvm 1.41.4, Go 1.27.5, guest kernel 6.18.67 aarch64, `alpine` image, 4 vCPU. All sm-p3-* VMs were deleted afterwards.

### What the guest sees

```text
srwxrwxrwx    1 root     root             0 Dec 17 11:26 /run/agentyard.sock
overlay on /run/agentyard.sock type overlay (rw,...)            # bind of the next line into the container
/proc/net/unix:  ... /run/smolvm/published-sockets/6100.sock   # the guest-side listener smolvm creates
```

The workload runs in a container inside the VM (`PID 1 = /run/smolvm/init container-init`). smolvm listens on a guest Unix socket, bind-mounts it at GUEST_PATH, and forwards each guest connection over vsock (host CID 2, port 6100 for the first `--mount-socket`) to a **new connection to HOST_PATH on the host**. The socket is mode 0777, so any user in the guest can use it.

### Attribution, two VMs at once (events fired concurrently in both)

```text
17:07:02.151522  sm-p3-a  conn=1305 hook    SessionStart      lat=   1.68ms
17:07:02.151649  sm-p3-b  conn=1306 hook    SessionStart      lat=   1.63ms
17:07:02.359072  sm-p3-a  conn=1307 hook    UserPromptSubmit  lat=   2.26ms  state idle->working
17:07:02.359417  sm-p3-b  conn=1308 hook    UserPromptSubmit  lat=   2.21ms  state idle->working
17:07:02.565230  sm-p3-b  conn=1309 hook    PermissionRequest lat=   2.05ms  state working->blocked
17:07:02.565662  sm-p3-a  conn=1310 hook    PermissionRequest lat=   2.36ms  state working->blocked
17:07:02.770242  sm-p3-b  conn=1311 hook    PostToolUse       lat=   2.13ms  state blocked->working
17:07:02.771998  sm-p3-a  conn=1312 hook    PostToolUse       lat=   1.95ms  state blocked->working
17:07:02.975191  sm-p3-b  conn=1313 hook    Stop              lat=   2.23ms  state working->idle
17:07:02.976736  sm-p3-a  conn=1314 hook    Stop              lat=   1.95ms  state working->idle
```

(`lat` here includes a ~1.15 ms guest clock offset.) All 5,071 logged messages (hooks and pings) were attributed to the VM they came from. In every record the payload hint, which the guest sets to its own name, matched the socket. The SessionStart round trip printed in the guest:

```text
You are `sm-p3-b` in a agentyard mesh. Peers: `sm-p3-a` (idle). Use a2a_send_task to ask a peer for changes in its project; don't edit other projects yourself.
```

### Latency

Round trip, measured inside the guest with `hook-relay ping 200` (both VMs alike):

| | min | p50 | p95 | max |
|---|---|---|---|---|
| dial + ping + close (fresh connection each time) | 124 µs | 174–187 µs | 210–233 µs | 390 µs |
| ping on one persistent connection | 46 µs | 69–116 µs | 131–135 µs | 196 µs |
| for comparison, the same on the host (no VM) | 41 µs | 59 µs | 113 µs | 485 µs |

One-way relay latency (relay `main()` start → host receive), 200 UserPromptSubmit + 200 Stop per VM, sequential. Raw `hostd stats`, then corrected by the ping clock offset (1.15–1.18 ms, stable within ±0.05 ms during the run):

```text
group (one-way, guest send -> host recv)     n      min      p50      p95      max
sm-p3-a hook Stop                          200    1.26ms    1.30ms    1.35ms    1.39ms
sm-p3-a hook UserPromptSubmit              200    1.26ms    1.30ms    1.35ms    1.46ms
sm-p3-b hook Stop                          200    1.27ms    1.32ms    1.37ms    1.41ms
sm-p3-b hook UserPromptSubmit              200    1.28ms    1.32ms    1.38ms    1.40ms
```

→ corrected **p50 ≈ 0.15 ms, p95 ≈ 0.20 ms**. An earlier run of 1,000 Notifications on sm-p3-b gave the same (raw p50 −313.37 ms against a −313.65 ms offset → 0.28 ms).

Whole relay process, wall time per run, from `time` over 1,000 runs in a busybox `sh` loop:

| case | per run |
|---|---|
| socket present, notification | 0.36 ms (0.55 ms in a 200-run loop) |
| SessionStart request + reply | 0.50 ms |
| **socket absent** (`AGENTYARD_SOCK=/run/nope.sock`) | **0.30 ms**, exit 0, no output |
| path is a plain file (connect refused) | 0.32 ms, exit 0 |
| `/bin/true` baseline | 0.06 ms |

Under load: 50 relays started at once in one VM all arrived, with one-way latency of 1.7–31 ms (CPU contention among 50 Go processes on 4 vCPUs). A 700 KB hook input crossed in one line in 20 ms.

**Guest clocks are off, and they step.** Offset host − guest just after boot was +197 ms (a), −313 ms (b) and −417 ms (a after a restart). Some time later (within minutes) it was stepped to about 0.3–1.2 ms. `sent_ns` therefore can't order events across VMs. The broker should timestamp on receive.

### Socket lifetime

| Situation | Result |
|---|---|
| hostd killed (host socket file removed), VM running | Guest `/run/agentyard.sock` still exists. **connect() succeeds and the write succeeds**, then the connection is reset: `read unix @->/run/smolvm/published-sockets/6100.sock: read: connection reset by peer`. A notification is **lost silently** (relay sees no error). A request (SessionStart, ping) fails fast (<10 ms). Relay exits 0 either way. |
| hostd restarted (new socket file, new inode), VM untouched | Works at once: `host says agent="sm-p3-a"`, events attributed correctly. No VM action needed. |
| `machine stop` + `machine start` | Works: guest path recreated, SessionStart brief returned, ping fine. |
| Host socket missing at `machine create` and at `machine start` (sm-p3-c) | Create and start both succeed with no warning. Guest path exists (`srwxrwxrwx`); connections reset as above. Starting a hostd for `sm-p3-c` later made it work with **no VM restart**. |
| Second hostd on a name that's already served | Refused: `... is in use by another listener`, exit 1. |
| `machine update --mount-socket` | `error: unexpected argument '--mount-socket' found`. **Create-only.** `machine update` has no socket option, and `machine mount add` covers directories only. |

### Spoofing (can sm-p3-a reach sm-p3-b's socket?)

- The guest sees one Unix socket (`/proc/net/unix`: its own `published-sockets/6100.sock`). Host paths are never visible in the guest.
- AF_VSOCK works from the container (no `/dev/vsock` node, but `socket(AF_VSOCK)` and `connect` work). Full scan from sm-p3-a:

  ```text
  cid=2 ports 1..65535: open=[5001 6100] in 2m13.346s; errors: map[connection reset by peer:3 connection timed out:65477 interrupted system call:53]
  cid=1 ports 1..2048: open=[] ...   cid=3 ports 1..2048: open=[] ...   cid=4 ports 1..2048: open=[] ...
  ```
- `vsockprobe whoami 2 6100` from sm-p3-a returns `{"agent":"sm-p3-a"}`. From sm-p3-b, the same CID and port return `{"agent":"sm-p3-b"}`. The mapping belongs to each VM's own process, so the same port leads to that VM's own socket.
- Port 5001 accepts connections but doesn't answer JSON. It looks like smolvm's own guest↔host channel and is the same in every VM. It isn't ours, and it gave no route to another agent's socket.
- **Result: no way found from sm-p3-a to sm-p3-b's socket.** The payload `agent_hint` is ignored by design. I checked a forged hint only in the host smoke test: `AGENTYARD_AGENT=sm-p3-y` sent on `sm-p3-x.sock` was logged as `sm-p3-x  ... (payload hint "sm-p3-y" ignored)`. I didn't repeat it inside a VM, but the code path is the same.

## Answers (PLAN.md §10 P3 checks)

| Check | Answer |
|---|---|
| Hook latency | **Fine for delivery.** Relay runs in ~0.4 ms wall time, one-way delivery ≈ 0.15 ms p50 / 0.20 ms p95, request round trip ≈ 0.18 ms p50 / 0.23 ms p95. Hook cost is tiny next to Claude's own hook overhead. |
| Which hook marks `blocked` vs `idle` | **Pending (needs real Claude).** From the docs: `PermissionRequest` fires as soon as a permission dialog would show. `Notification` with `permission_prompt` fires about 6 s later, and each keystroke defers it. `idle_prompt` fires about 60 s after the turn ends. `Stop` marks the end of a turn but does **not** fire on a user interrupt (that's the `Interrupt` event). hostd's state rule above follows this, so the second half should confirm it. |
| SessionStart output reaches context | **Transport works** (request → host brief → relay stdout). **Pending:** that Claude really adds it. The docs say plain stdout on exit 0 is added for SessionStart, as long as it doesn't look like a JSON object. The alternative is `hookSpecificOutput.additionalContext`. |
| Socket survives VM restart | **Yes.** It also survives broker restarts, and the host socket may appear after the VM is up. |
| Two VMs on two sockets, host tells them apart | **Yes**, by socket alone, including concurrent sends. |
| Done-when: live `starting → idle → working → blocked → idle` for two VMs | Shown with simulated events (above). **Pending** with real Claude. |

## Proposed plan changes

1. **§4.1 / §5 identity argument holds.** `--mount-socket` works as hoped. No fallback (vsock with our own ports, or a forwarded port plus token) is needed.
2. **Hooks should be acknowledged requests, not bare notifications.** When the broker is down, the guest's connect *and* write succeed and the line is dropped, so a notification can't tell it was lost. One round trip is ~0.2 ms, so: relay sends every hook as a request, waits ≤ 500 ms for the ack, and on failure appends the line to a guest spool file (e.g. `/run/agentyard-spool.jsonl`) that the next successful relay run flushes first. Either way, the broker should treat an agent's state as `unknown` after its own restart until the next hook or a Rex capture. Update the spikes/README wire note (`hook` as request; SessionStart reply `{"stdout":…}`).
3. **The broker timestamps on receive.** Guest clocks start hundreds of ms off and get stepped later. Keep `sent_ns` for diagnostics only.
4. **§3 "Where state comes from": add hooks.** `PermissionRequest` (immediate `blocked`), `PostToolUse` (back to `working` after an approval), `Interrupt` (`idle` after Esc, since Stop doesn't fire then), `StopFailure` (`error`), `SessionEnd` (`stopped`). Keep `Notification` for `idle_prompt`/`elicitation_dialog`. This is still to be confirmed by the second half.
5. **§2.1 / smolvm driver: `--mount-socket` is fixed at `machine create`.** The socket path has to be decided when the instance is created, which is fine because it's derived from the name. It can't be added to a running or stopped machine. The broker may create or recreate the host socket at any time, before or after the VM starts.
6. **§4.1 "opens no network path" needs a caveat.** It's true for our socket, but guest root can open AF_VSOCK to the host (smolvm's own port 5001, plus one port per mounted socket). Nothing here reached another agent.

## Open questions

- What is smolvm's vsock port 5001 on CID 2, and is it safe against a hostile guest? (A smolvm question. Nothing here depends on it.)
- Does `--mount-socket` carry over to machines made with `--from` a checkpoint, or with `branch` (P5 templates)? If the checkpoint keeps the template's socket path, every instance would get the same identity. P5 must check this.
- A long-lived guest connection (the P4 MCP shim) dies when hostd restarts. P4 should check that the shim reconnects per call, or retries, without Claude seeing an error.
- When exactly is the guest clock stepped? Doesn't matter if the broker timestamps on receive.
- Hooks settings location in the VM: `~/.claude/settings.json` in the template, or managed settings (`/etc/claude-code/managed-settings.json`) so a project's `.claude/settings.json` can't turn them off. Second half to choose.

## Draft hooks settings (for the second half)

`samples/claude-hooks.settings.json`. Every event calls the relay synchronously (it returns in under 1 ms). The timeout is in seconds.

```json
{
  "hooks": {
    "SessionStart":      [ { "hooks": [ { "type": "command", "command": "/opt/agentyard/hook-relay SessionStart", "timeout": 5 } ] } ],
    "UserPromptSubmit":  [ { "hooks": [ { "type": "command", "command": "/opt/agentyard/hook-relay UserPromptSubmit", "timeout": 5 } ] } ],
    "Stop":              [ { "hooks": [ { "type": "command", "command": "/opt/agentyard/hook-relay Stop", "timeout": 5 } ] } ],
    "Notification":      [ { "matcher": "", "hooks": [ { "type": "command", "command": "/opt/agentyard/hook-relay Notification", "timeout": 5 } ] } ],
    "PermissionRequest": [ { "matcher": "", "hooks": [ { "type": "command", "command": "/opt/agentyard/hook-relay PermissionRequest", "timeout": 5 } ] } ],
    "PostToolUse":       [ { "matcher": "", "hooks": [ { "type": "command", "command": "/opt/agentyard/hook-relay PostToolUse", "timeout": 5 } ] } ],
    "SessionEnd":        [ { "hooks": [ { "type": "command", "command": "/opt/agentyard/hook-relay SessionEnd", "timeout": 5 } ] } ]
  }
}
```

The first four are the PLAN.md §3 set. `PermissionRequest`, `PostToolUse` and `SessionEnd` are the proposed additions. Consider `Interrupt` and `StopFailure` too, once the second half confirms they exist in the installed Claude version. Hook field facts come from https://code.claude.com/docs/en/hooks.md and are not yet verified against a live Claude.

Second half, in short: mount `bin/linux-arm64` at `/opt/agentyard:ro` in the Claude template VM, install this settings file, run hostd, drive a real session through prompt → tool permission → approve → stop → idle, and read the timeline. Then ask Claude "what is your agentyard name?" to confirm SessionStart context.

---

# Part 2 (real Claude)

## Question

With a real, logged-in Claude Code 2.1.351 inside smolvm VMs, which hooks fire in which order for each thing a session can do? What is the definitive event → state mapping (`starting / idle / working / blocked / error / stopped`)? How fast is each hook compared with the screen? Does the SessionStart brief reach Claude's context? What can the hooks not see? Side item: what is host vsock port 5001?

## Setup (exact commands)

Environment: macOS arm64, smolvm 1.41.4, Rex (default server, shared), Go 1.27.5, template `05-templates-state/out/agent-base.smolmachine` (Debian trixie, `claude --version` = `2.1.351 (Claude Code)`), `--model haiku` (Haiku 5.5), auth = projected access token (`WITH_CLAUDE_TOKEN=1`).

```sh
cd spikes/03-hooks-over-socket
go build -o bin/hostd ./cmd/hostd
go build -o bin/screenwatch ./cmd/screenwatch
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o bin/linux-arm64/hook-relay ./cmd/hook-relay
cp -R ../_fixtures/backend ws-backend
mkdir -p ~/.agentyard-spike/p3/run2; R=~/.agentyard-spike/p3/run2

# 1. broker first (the socket must exist for mkagent.sh)
./bin/hostd -log $R/events.jsonl \
  -peers "frontend=the React web app in ../frontend that consumes this backend's HTTP API" \
  sm-p3-a sm-p3-b > $R/hostd.out &

# 2. render hooks from the HOST into $STATE/claude/settings.json (+ seed .claude.json, see Results)
./render-settings.sh sm-p3-a

# 3. logged-in VM
WITH_CLAUDE_TOKEN=1 ../05-templates-state/mkagent.sh sm-p3-a $PWD/ws-backend \
  --allow-host api.anthropic.com --allow-host claude.ai --allow-host platform.claude.com --allow-host claude.com \
  -v $PWD/bin/linux-arm64:/opt/agentyard:ro -e AGENTYARD_AGENT=sm-p3-a

# 4. Rex window, Claude interactive, screen logger with host timestamps
rex new sm-p3 --window agent --json              # -> block id $B
rex block call -b $B resize '{"columns":120,"rows":40}'
./bin/screenwatch -b $B -every 40ms -log $R/screen.jsonl &   # rex capture every 40 ms, logs each change
rex send -b $B 'smolvm machine exec -it --name sm-p3-a -- claude --model haiku'; rex send-key -b $B enter
# then each scenario: rex send -b $B '<prompt>'; rex send-key -b $B enter | escape | ctrl+c | down …; rex capture -b $B --trim

# second VM (pre-seeded, two agents at once)
./render-settings.sh sm-p3-b
WITH_CLAUDE_TOKEN=1 ../05-templates-state/mkagent.sh sm-p3-b $PWD/ws-backend-b … -e AGENTYARD_AGENT=sm-p3-b
rex window new -s sm-p3 agent-b --json -- smolvm machine exec -it --name sm-p3-b -- claude --model haiku

# API error: live egress change on the running machine
smolvm machine update --name sm-p3-a --remove-allow-host api.anthropic.com   # "running; applies now"
smolvm machine update --name sm-p3-a --allow-host api.anthropic.com

# analysis
./bin/hostd replay $R/events.jsonl            # re-runs the log through the final state mapping
python3 results/tl.py                         # hooks + screen classes + scenario marks, merged by host time
python3 results/lat.py                        # per hook: when the matching screen change happened

# cleanup (done): /exit both, machine stop+delete sm-p3-a sm-p3-b, rex kill sm-p3, kill hostd/screenwatch
```

New/changed code:

| Path | What |
|---|---|
| `cmd/hook-relay` | Every hook is now a **request**. Per run: dial (150 ms) → `hello` (acked) → replay the spool → `hook` (acked). The whole run has a **400 ms** budget (SessionStart: 2 s, to wait for the brief). If hello or the hook ack fails, the hook's params are appended (flagged `"replayed":true`, original `sent_ns`) to `AGENTYARD_SPOOL`, default `/state/agentyard-spool.jsonl`, under `flock`, capped at 8 MiB. The next run that gets a hello ack sends the spool **before** its own hook, so the host sees events in order. Always exits 0, prints only the brief. |
| `cmd/hostd` | `hello` → `{"agent","proto":1}`. Hook ack `{}`, SessionStart ack `{"stdout": brief}`. Logs full hook input. Timeline prints the fields that matter (`source/reason/trigger/notification_type/tool_name/error…`). Final state mapping (below). `hostd replay <log>`. `-peers name=desc;…` for the brief, which carries a counter and the `source` so we can see which brief Claude has. |
| `cmd/screenwatch` | Polls `rex capture --trim` every 40 ms (a capture takes 23 ms p50, 41 ms max), logs every screen change with a host timestamp and a rough class. |
| `render-settings.sh` | Host-side render of `samples/claude-hooks.settings.json` into `$STATE/claude/settings.json` (keeps other keys). Seeds `$STATE/claude/.claude.json` if it doesn't exist. |
| `samples/claude-hooks.settings.json` | Final settings, 21 events, all `"/opt/agentyard/hook-relay <Event>"`, `timeout: 5`, synchronous, no matcher (= all). |
| `results/` | `part2-events.jsonl` (every hook with its full input and host receive time), `part2-timeline.txt` (`hostd replay`), `part2-merged.txt`, `part2-hook-vs-screen.txt`, `part2-marks.jsonl` (when each scenario action was sent), `tl.py`, `lat.py`. |

### Which hook events exist

The hooks docs (https://code.claude.com/docs/en/hooks, fetched 2026-12-17) list 35 events. I wired every one that can say something about state: `SessionStart, UserPromptSubmit, UserPromptExpansion, PreToolUse, PermissionRequest, PermissionDenied, PostToolUse, PostToolUseFailure, PostToolBatch, Notification, SubagentStart, SubagentStop, Stop, StopFailure, Interrupt, PreCompact, PostCompact, Elicitation, ElicitationResult, TeammateIdle, SessionEnd`. Not wired: `Setup, InstructionsLoaded, PreSkillShellCommand, TaskCreated/Completed, ConfigChange, CwdChanged, DirectoryAdded, FileChanged, Worktree*, Pre/PostModelSwitch` (no state meaning), and `MessageDisplay` (fires per streamed line and can rewrite the display; a possible "streaming" signal, not needed). `claude --help` adds one fact: **`--bare` skips all hooks**, so agentyard must never launch with it. `Interrupt` exists (docs say since v2.1.335) and is the key addition.

## Results

All times are host receive times. Hook-to-hook gaps are exact. "Screen" times have about ±30 ms resolution (40 ms poll plus a 23 ms capture). Guest clocks were off by −210 ms, −161 ms and +112 ms in three runs, which again shows that the host must timestamp.

### First run (no hooks at all until the trust dialog is answered)

A fresh `CLAUDE_CONFIG_DIR` shows three screens before any hook fires: a theme picker, "Security notes · Press Enter to continue", then:

```text
 Accessing workspace:
 /workspace
 Quick safety check: Is this a project you created or one you trust? …
 ❯ No, exit
   Yes, I trust this folder
 enter to confirm · esc to cancel
```

**The default is "No, exit".** SessionStart arrived 0.46 s after "Yes" (`17:44:15.922 mark → 17:44:16.384 SessionStart source=startup`), 26 s after launch. For sm-p3-b the host wrote `{"hasCompletedOnboarding":true,"theme":"dark","projects":{"/workspace":{"hasTrustDialogAccepted":true}}}` to `$STATE/claude/.claude.json` first. Claude went straight to the prompt, and SessionStart arrived ~5 s after `rex window new`. The banner also says **"Auto mode is now Claude Code's default permission mode"** (footer `⏵⏵ auto mode on`). For the permission scenarios I switched to `⏸ manual mode` with shift+tab (cycle: auto → manual → accept edits → plan).

### Event sequences (real, from `results/part2-timeline.txt`)

The time in brackets is the scenario action from `results/part2-marks.jsonl`. "screen" is when screenwatch saw the matching change.

**Plain prompt → answer**
```text
[17:44:28.663 prompt sent]
17:44:28.720  UserPromptSubmit   idle->working       screen "esc to interrupt" +37ms
17:44:30.614  Stop               working->idle       last_assistant_message="I am `sm-p3-a` in the agentyard mesh, …"
```

**Tool needing permission → approve** (manual mode, `date > /workspace/stamp.txt && cat …`)
```text
17:44:59.910  UserPromptSubmit   idle->working
17:45:01.709  PreToolUse         tool_name=Bash
17:45:01.719  PermissionRequest  working->blocked    screen "Do you want to proceed?" +22ms
17:45:07.722  Notification       notification_type=permission_prompt "Claude needs your permission"   (+6.003 s)
[17:45:13.047 Enter on "1. Yes"]
17:45:13.102  PostToolUse        blocked->working    screen +18ms
17:45:13.106  PostToolBatch
17:45:14.958  Stop               working->idle
```

**Approve a slow tool** (`sleep 10 && touch …`): the gap between approval and PostToolUse
```text
17:45:53.575  PermissionRequest  working->blocked    (dialog on screen 5 ms earlier)
[17:45:56.847 approve]                              screen back to "esc to interrupt" at 17:45:56.883
17:46:06.897  PostToolUse        blocked->working    ← 10 s after the approval: no hook fires on approval itself
17:46:08.125  Stop               working->idle
```
(`sleep 10 && echo …` alone needed no permission: read-only commands are allowed outright.)

**Deny** (select "4. No"), and **Esc at the permission dialog**: both give the same events
```text
17:46:23.588  PermissionRequest  working->blocked
[17:46:27.922 Enter on "4. No"]
17:46:27.955  Interrupt          blocked->idle       source=user reason=permission_denied via=terminal   (no Stop)
screen: "⎿  Interrupted · What should Claude do instead?"
[17:46:43.068 Esc at dialog] → 17:46:43.103 Interrupt source=user reason=permission_denied via=terminal
```

**AskUserQuestion** (manual mode, and again in auto mode on sm-p3-b: same events)
```text
17:46:55.231  PreToolUse         tool_name=AskUserQuestion
17:46:55.243  PermissionRequest  working->blocked    tool_name=AskUserQuestion   screen "↑/↓ to navigate · enter to select · esc to cancel" +53ms
17:47:01.242  Notification       notification_type=permission_prompt   (not elicitation_dialog; +6.0 s)
[17:47:10.906 answer "SQLite"]
17:47:10.943  PostToolUse        blocked->working    tool_name=AskUserQuestion
17:47:12.070  Stop               working->idle       last_assistant_message=SQLite
```

**Esc mid-answer**, **Ctrl-C mid-answer**, **Esc during a running tool**: Interrupt only, never Stop
```text
[17:47:25.727 Esc]     17:47:25.764 Interrupt source=user reason=stop via=terminal   working->idle
[17:47:40.796 Ctrl-C]  17:47:40.829 Interrupt source=user reason=stop via=terminal   working->idle
[17:57:22.727 Esc while `sleep 30` ran]  17:57:22.780 Interrupt reason=stop  (no PostToolUse/PostToolUseFailure for the cancelled tool)
```

**Ctrl-C ×2 at idle** (two presses <~1 s apart; one press only shows `ctrl+c again to exit`), and **`/exit`**
```text
17:49:03.111  SessionEnd  reason=prompt_input_exit      pane: "Resume this session with: claude --model haiku --resume cccb779c-…"
17:52:08.558  SessionEnd  reason=prompt_input_exit      (/exit)
```

**`claude --continue`** and **`claude --resume <id>`**: `SessionStart source=resume` (17:49:11.577, 0.2 s after launch, and 17:57:46.685).

**`/compact`**
```text
17:49:36.770  PreCompact    idle->working   trigger=manual
17:49:47.859  SubagentStop  agent_type=""   (the summariser runs as a subagent)
17:49:47.866  SessionStart  source=compact  ← re-fires, and the brief is re-injected
17:49:47.868  PostCompact   working->idle   trigger=manual
screen: "PreCompact [/opt/agentyard/hook-relay PreCompact] completed successfully" (and PostCompact): the only place our hooks are visible to the user
```

**`/clear`**: `SessionEnd reason=clear` then 12 ms later `SessionStart source=clear`. **The session id changes** (`cccb779c-…` → `15a7b40d-…`).

**API error** (`--remove-allow-host api.anthropic.com` on the running VM says "running; applies now")
- Claude's open connection kept working: two more prompts got answers. DNS for new connections failed at once (`curl: (6) Could not resolve host`), and `egress-events` recorded nothing.
- After `/exit` and `--continue`:
```text
17:52:24.847  UserPromptSubmit  idle->working
   … 2 min 56 s of: "✻ Can't reach the API server — check your internet or DNS (ENOTFOUND) · retrying in 20s · attempt 6/10"   ← no hook during retries
17:55:21.358  StopFailure       working->error  error=server_error  last_assistant_message="API Error: Can't reach the API server — …"
screen: "∷ API Error: …" then the prompt placeholder "Resend your message to try again"
[17:55:40 --allow-host api.anthropic.com again; resend]
17:55:41.582  UserPromptSubmit  error->working  …  17:55:43.304 Stop working->idle
17:56:43.325  Notification      notification_type=idle_prompt "Claude is waiting for your input"   (Stop + 60.02 s)
```

**VM stopped under a live session** (`smolvm machine stop` 3 s into an essay)
```text
17:57:33.295  UserPromptSubmit  idle->working
[17:57:36.309 machine stop, took 0.05 s]
   no hook at all: no Stop, Interrupt, StopFailure or SessionEnd. The hook state stays "working".
pane: "Error: io operation failed: connection closed to interrupt", then the host shell prompt with exit status [1]
17:57:46.685  SessionStart source=resume  working->idle   (after machine start + claude --resume 15a7b40d-…)
```

**Background subagent** (sm-p3-b, "use your Agent tool…")
```text
17:59:04.056  PreToolUse    tool_name=Agent
17:59:04.451  SubagentStart agent_id=a16e98… agent_type=general-purpose
17:59:05.547  Stop          working->idle   background_tasks=[{"type":"subagent","status":"running",…}]   ← idle, but not for long
17:59:05.932  PreToolUse    tool_name=SubagentHandback  agent_id=a16e98…   (the subagent's own hooks carry agent_id)
17:59:06.214  UserPromptSubmit idle->working  prompt="<agent-message from=\"a16e98…\">[Subagent hand-back] …"   ← Claude starts its own turn
17:59:06.224  SubagentStop  agent_id=a16e98…
17:59:07.592  Stop          working->idle   background_tasks=[]
```

**Two VMs at once** (done-when): one prompt to each at the same moment. Every event was attributed to the right VM, by socket.
```text
17:58:28.834  sm-p3-b  SessionStart       stopped->idle  source=startup
17:58:44.802  sm-p3-a  UserPromptSubmit   ->working
17:58:44.825  sm-p3-b  UserPromptSubmit   idle->working
17:58:45.900  sm-p3-a  Stop               working->idle
17:58:46.268  sm-p3-b  PreToolUse         tool_name=AskUserQuestion
17:58:46.276  sm-p3-b  PermissionRequest  working->blocked
17:58:51.854  sm-p3-b  PostToolUse        blocked->working
17:58:52.803  sm-p3-b  Stop               working->idle
```

### Latency: hook vs screen

From `results/part2-hook-vs-screen.txt` (the screen time minus the hook time, for the screen change each hook stands for):

| Hook | Screen change | screen − hook, observed | Keypress/send → hook |
|---|---|---|---|
| UserPromptSubmit | spinner / "esc to interrupt" | −7 … +56 ms (n=22) | 50–60 ms after `rex send`+`send-key` started |
| PermissionRequest | "Do you want to proceed?" / question menu | −6 … +53 ms (n=5) | n/a (Claude-initiated, ~1.3–1.7 s after the prompt) |
| PostToolUse (after approval) | dialog closed, spinner | +18, +23 ms for quick tools. **For a slow tool, PostToolUse comes when the tool finishes** (10 s late in the test) | 37–55 ms after the key, quick tools only |
| Interrupt | "Interrupted · What should Claude do instead?" | −6 … +39 ms (n=6) | 33–53 ms after Esc / Ctrl-C / "No" |
| Stop | "✻ … for Ns · done" line | −1 … +63 ms (n=10) | n/a |
| StopFailure | "API Error: …" | −29 ms | n/a |
| SessionEnd | "Resume this session with:" | +23, +36 ms | ~80 ms after Enter on `/exit`, ~50 ms after the 2nd Ctrl-C |
| Notification permission_prompt | (none; the dialog is already up) | **+6.00 s** after PermissionRequest (3 of 3) | n/a |
| Notification idle_prompt | (none) | **+60.0 s** after Stop (2 of 2) | n/a |

Every hook lands within the screen's sampling error of the change it stands for: hooks are as fast as reading the screen. The relay itself costs (in-guest, 200 runs, busybox loop):

| Relay case | Per run |
|---|---|
| broker up (dial + hello + hook, both acked) | 0.76 ms |
| broker down (guest connect succeeds, then reset) → spooled | 0.54 ms |
| broker hung (accepts, never answers) → spooled at the budget | 402 ms |
| no socket mounted | ~0.3 ms (part 1), not spooled |

### Spool and ack (real Claude)

hostd was killed while sm-p3-a was live, and one prompt was answered meanwhile. Claude was unaffected. The guest spool (`~/.agentyard-spike/state/sm-p3-a/agentyard-spool.jsonl` on the host, 1019 bytes, owned by the host user through the idmap) held:
```text
{"event":"UserPromptSubmit","replayed":true,"sent_ns":1797509872755071106}
{"event":"Stop","replayed":true,"sent_ns":1797509874158996690}
```
After hostd restarted, the next hook's relay replayed them first, in order, on the same connection, and the spool was truncated to 0:
```text
17:48:05.834814  sm-p3-a  conn=1  hook  UserPromptSubmit  lat=13079.74ms  state stopped->working  REPLAYED
17:48:05.834989  sm-p3-a  conn=1  hook  Stop              lat=11675.99ms  state working->idle    REPLAYED
17:48:05.835289  sm-p3-a  conn=1  hook  UserPromptSubmit  lat=    2.84ms  state idle->working
17:48:06.818077  sm-p3-a  conn=2  hook  Stop              lat=    1.97ms  state working->idle
```
A replayed event's receive time is not when it happened. Use its `sent_ns` (guest clock, ±0.5 s) for display only. A broker that restarts starts every agent as `unknown`. hostd showed a stale `stopped` until the next hook, e.g. the `SessionEnd` at 17:49:03 produced no transition.

### SessionStart brief

hostd replied: ``You are `sm-p3-a` in a agentyard mesh. Your peers: `frontend`, the React web app in ../frontend that consumes this backend's HTTP API (stopped). Use a2a_send_task … (agentyard brief #N, source=<source>)``. The relay printed it as plain stdout, which works:

| When | SessionStart `source` | What Claude said it sees (asked "without tools") |
|---|---|---|
| startup | `startup` | "I am sm-p3-a in the agentyard mesh, my peer is frontend (the React app in ../frontend, currently stopped), and I received agentyard brief #1 from the startup source." |
| `--continue` (after Ctrl-C exit) | `resume` | "Brief #1, source=startup; brief #1, source=resume." (the counter restarted with hostd), so **both** briefs are in context |
| `/compact` | `compact` | "Brief #2, source=compact; brief #1, source=startup; brief #1, source=resume." (the summary keeps the old ones) |
| `/clear` | `clear` | "agentyard brief #3 (source=clear) … It is the only one in my context." |
| `--resume <id>` (after VM stop) | `resume` | (not asked, same event as `--continue`) |

### Port 5001 (side item)

Port 5001 is **smolvm's workload-log sink**, `WORKLOAD_LOGS = 5001` in `crates/smolvm-protocol/src/lib.rs`. It is registered in `src/agent/vsock_service.rs` with `listen:false`, so the guest connects out. libkrun bridges it to a host Unix socket `~/Library/Caches/smolvm/vms/<id>/agent.logs`, served by that VM's own `smolvm-bin _boot-vm-owned` process (`src/internal_boot.rs`). `src/workload_log.rs` copies the raw bytes into that VM's `workload.log` (rotated at 10 MiB × 3, at most 8 connections, `nofollow`) and never writes back. I checked this live on sm-p3-a: `lsof` on its boot PID showed `4u unix …/<id>/agent.logs` and `6w …/<id>/workload.log`. Then `vsockprobe whoami 2 5001` from the guest, and `smolvm machine logs --name sm-p3-a` printed `{"jsonrpc":"2.0","id":1,"method":"whoami"}`. **It gives a guest no authority beyond its own machine.** It has no commands, no exec, no file read, no network, and no path to another VM. The guest can only forge its own `machine logs` output, including terminal escape sequences that reach whoever runs `smolvm machine logs`. Port 5000 (`WORKLOAD_CONTROL`) is declared but nothing binds it. smolvm's `SECURITY.md`/`docs/security-model.md` don't name the port. They cover it generically: guest root is untrusted, and every vsock bridge is "a deliberate opening". (Research by a subagent reading smolvm `main`@4091cce, plus the live check above.)

## Answers

| Check | Answer |
|---|---|
| Hook latency | Hooks arrive within ±60 ms of the screen change they stand for, which is the screen's sampling error, and 35–55 ms after a key press. The relay costs 0.76 ms with acks. |
| What marks `blocked`, and how fast | **`PermissionRequest`**, which arrives with the dialog in the same frame (−6…+53 ms). It fires for tool permissions *and* for AskUserQuestion, in manual and auto mode. `Notification permission_prompt` is exactly 6 s late (and typing defers it), so it is only a backup. No `elicitation_dialog` was seen (no MCP elicitation tested). |
| Does `Stop` fire on Esc? | **No.** Esc, Ctrl-C, Esc-at-dialog and "No" all fire `Interrupt` (`source=user`, `reason=stop` or `permission_denied`) and never `Stop`. |
| What marks the return to `working` after approval | **Nothing at approval time.** The next hook is `PostToolUse` when the tool *finishes* (+18 ms for a quick tool, +10 s for `sleep 10`). For delivery this is harmless: `blocked` and `working` both mean queue. For display, `rex capture` (dialog gone) or "blocked ⇒ working after the first screen change" closes the gap. |
| SessionStart output reaches context | **Yes**, plain stdout. It also fires on `--continue`/`--resume` (`source=resume`), `/clear` (`clear`) and `/compact` (`compact`). Briefs pile up on resume/compact (2–3 copies, including stale peer state). Only `/clear` leaves just one. |
| Socket survives VM restart | Yes again with Claude (stop under a live session → start → `--resume` → hooks flow, brief returned). |
| Two VMs, host tells them apart | Yes, with real Claude (sequence above). |
| Done-when: live `starting → idle → working → blocked → idle` for two VMs | **Met**, with the caveat that `starting` has no hook: it is "spawned, no SessionStart yet". |
| States hooks can't see (what `rex capture` must supplement) | (1) First-run theme/security/**trust** screens, before SessionStart (fixed by seeding `.claude.json`; keep a capture check for "SessionStart didn't arrive in N s"). (2) **API retries**: ~3 min of "retrying … attempt N/10" while hooks say `working`. (3) Between approving a tool and its PostToolUse. (4) **The VM or `exec` dying**: no hook at all, the pane shows `Error: io operation failed: connection closed`. agentyardd needs the Rex block's process exit (`child_exited`/`process_changed`) or `smolvm machine status`. (5) The input box (typing, "human active", from P2). (6) Other dialogs that aren't tool permissions (`/model`, `/config`, the ctrl+c-again-to-exit hint) weren't tested and probably fire nothing. |

## Event → state (definitive for 2.1.351; implemented in `hostd` `transition`)

Rule 0: a hook whose input has `agent_id` comes from a subagent and doesn't change the main state (SubagentStart/Stop are informational).

| Event (condition) | → state | Notes |
|---|---|---|
| *(spawned, no SessionStart yet)* | `starting` | Set by the broker itself. If SessionStart doesn't arrive in ~10 s, `rex capture` (trust/login/onboarding screen) → `error` |
| `SessionStart` (`startup`, `resume`, `clear`) | `idle` | reply = brief. Record `session_id` (it changes on `/clear`) |
| `SessionStart` (`compact`) | no change | Can come mid-turn with auto-compaction. Still reply with the brief |
| `UserPromptSubmit` | `working` | Also fires for turns Claude starts itself (a background agent's hand-back) |
| `PreToolUse`, `PostToolUse`, `PostToolUseFailure`, `PostToolBatch`, `PermissionDenied`, `ElicitationResult` | `working` | PostToolUse after a dialog = answered, and the tool has finished |
| `PermissionRequest`, `Elicitation` | `blocked` | Immediate. Covers AskUserQuestion |
| `Notification` `permission_prompt` / `elicitation_dialog` / `elicitation_url_dialog` / `agent_needs_input` | `blocked` | 6 s late, backup only |
| `Notification` `idle_prompt` | `idle` | 60 s after Stop, confirms a stable idle |
| `Stop` | `idle` | If `background_tasks` (or `session_crons`) isn't empty: `idle`, but Claude will start its own turn; treat as not a stable idle for delivery |
| `Interrupt` | `idle` | Esc, Ctrl-C, deny, Esc at a dialog |
| `StopFailure` | `error` | `error` = `server_error`, `rate_limit`, `authentication_failed`, … The next UserPromptSubmit clears it |
| `PreCompact` `manual` / `PostCompact` `manual` | `working` / `idle` | `auto` → no change |
| `SessionEnd` (`prompt_input_exit`, `logout`, `other`) | `stopped` | `clear` and `resume` are followed by a SessionStart at once (12 ms): ignore them |
| *(exec/VM gone: Rex child_exited, machine not running)* | `stopped` | No hook fires |
| *(broker restarted)* | `unknown` | Until the next hook, or a `rex capture` classification |

## Proposed plan changes

1. **§3 "Where state comes from":** replace "SessionStart, UserPromptSubmit, Stop, Notification" with the table above. `PermissionRequest` is the `blocked` signal, `Interrupt` is needed because Stop doesn't fire on Esc/Ctrl-C/deny, `StopFailure` gives `error`, and `SessionEnd` gives `stopped`. Rex/exec process exit gives `stopped` when the VM dies. `Notification` is a backup only. Ship the 21-event `samples/claude-hooks.settings.json`, and never launch with `--bare`.
2. **§3 delivery guards:** "stable idle" also needs `Stop.background_tasks == []` (and no `session_crons`). Otherwise Claude starts its own turn about 0.7 s later and races the paste. A send-confirm of `UserPromptSubmit` within ~100 ms is realistic (observed 50–60 ms).
3. **§3 `blocked`:** a question (AskUserQuestion) arrives as a `PermissionRequest` with `tool_name=AskUserQuestion`. Use it in the badge text ("backend asks: …", from `tool_input`). Note that the hooks can't tell when an approval *starts* a slow tool. That doesn't matter for delivery.
4. **§2.1 step 4 (render config):** also render `$STATE/claude/.claude.json` with `hasCompletedOnboarding`, `theme` and `projects["/workspace"].hasTrustDialogAccepted`, only if it's missing. Otherwise a new agent sits on three first-run screens with no hook, and the trust dialog defaults to **"No, exit"**. Also set `permissions.defaultMode` explicitly: 2.1.351 defaults to **auto mode**, which changes how often `blocked` happens.
5. **§4.1 brief:** the brief re-fires on resume, compact and clear, so copies pile up. Word it to replace earlier ones ("This replaces any earlier agentyard brief"). Leave out volatile peer state, or date it "as of", and point at `a2a_list_peers` for fresh state.
6. **Wire (spikes/README):** hooks are acked requests with a `hello` first, done and measured. Add the `replayed:true` flag and the spool path `/state/agentyard-spool.jsonl` (written by the agent user, so readable afterwards). The relay budget is 400 ms (SessionStart 2 s).
7. **Broker:** track `session_id` per agent from SessionStart. It changes on `/clear`, and `--resume <id>` needs the latest one (`--continue` also worked here).
8. **§9 Safety / §4.1 caveat:** host vsock 5001 is smolvm's per-VM log sink, harmless. But agentyard must never treat `smolvm machine logs` output as trusted, or print it raw to a terminal, because a guest can write anything into it.
9. **smolvm driver:** `machine update --remove-allow-host` works on a running machine but only blocks *new* connections (DNS). Open connections continue. Revoking egress live is therefore not instant.

## Open questions

- Can a project's own `.claude/settings.json` (or `disableAllHooks`) switch off our user-level hooks? If so, move them to managed settings (`/etc/claude-code/managed-settings.json` in the template, or mounted read-only, with `allowManagedHooksOnly`). Not tested.
- Other dialogs: `/model`, `/config`, MCP auth, Esc-Esc rewind, login expiry (`authentication_failed` StopFailure, or a login screen?). Likely no hooks, so `rex capture` patterns are needed. The access token expires about 8 h after the host refresh, so test what an expired token looks like (P6).
- Auto-compaction mid-turn: confirm SessionStart `compact` arrives mid-turn and the turn continues (the mapping assumes so).
- Auto mode: does `PermissionDenied` (classifier deny) end the turn or continue it? Not triggered here.
- `MessageDisplay` as a "streaming" heartbeat, to tell "retrying the API" from "working" without the screen: worth a look, but it runs once per displayed line.
- Should the relay drop `PostToolUse` `tool_response` from spooled lines to keep the spool small? (Not an issue at this scale.)
