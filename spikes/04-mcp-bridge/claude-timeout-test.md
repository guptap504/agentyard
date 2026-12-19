# P4, part 2: the real Claude Code MCP timeout test

This is not run yet, because it needs a logged-in Claude. Run it by hand, interactively, with your own account. Use `--model haiku`: every test is one tool call, so it costs very little.

Claude Code version on this host when this was written: `2.1.351`.

## What the docs predict (to confirm or refute)

Sources: https://code.claude.com/docs/en/mcp ("Tool call timeouts", "automatic backgrounding") and https://code.claude.com/docs/en/env-vars (fetched 2026-12-17).

| # | Case | Docs predict |
|---|---|---|
| T1 | `a2a_wait` 600 s, no progress, stdio | **succeeds**. Stdio servers "have no per-request timer". The idle limit for stdio is 30 min, and the overall `MCP_TOOL_TIMEOUT` default is about 28 h |
| T2 | `a2a_wait` 2400 s (40 min), no progress | **fails at about 30 min** (`CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT` default 1800000 for stdio) |
| T3 | `a2a_wait` 2400 s, progress every 10 s | **succeeds**. The idle check counts "no response and no progress notification", **but only if Claude sends a `progressToken`**. Without a token the shim can't relay progress, so T3 then behaves like T2 |
| T4 | per-server `"timeout": 300000`, `a2a_wait` 420 s with progress | **fails at 5 min**. It "caps the whole call, even while the server reports progress" |
| T5 | interactive, main conversation, any call over 2 min | the call **moves to a background task** after 2 min (`CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS`, default 120000). Claude keeps working and gets the result when the call ends. Not in `-p` mode |
| T6 | `Esc` during a call | the call ends. Unverified: whether Claude sends `notifications/cancelled` for a plain (non-task) tool call |

The shim reports what it saw in every result: `"progress_token_present": true|false`, plus `shim_elapsed_ms`. The broker log shows `cancel id=N` if the client cancelled. So each run answers the open questions directly. Read the answers from the tool result and from `logs/claude-*-shim.log` and the broker output.

## Setup (host variant: host Claude, darwin shim, brokerstub). Do this first

```sh
cd spikes/04-mcp-bridge
./build.sh
./bin/brokerstub sm-p4-host            # terminal 1. Progress every 10 s (the default -every)
```

The MCP config is `claude-test/mcp-host.json`. It starts `bin/shim-darwin` with `AGENTYARD_SOCK=~/.agentyard-spike/agents/sm-p4-host.sock` and logs to `logs/claude-host-shim.log`. Pass it with `--strict-mcp-config`, so no `.mcp.json` approval prompt appears and none of your other MCP servers load. Nothing is written to `~/.claude`.

Run it from a scratch directory, not from a real repo:

```sh
mkdir -p ~/.agentyard-spike/p4-claude && cd ~/.agentyard-spike/p4-claude
P4=/Users/prashantgupta/Documents/Coding/probe/agentyard/spikes/04-mcp-bridge
```

### T1 to T3, non-interactive (no auto-background, the cleanest timing)

```sh
time claude -p --model haiku --strict-mcp-config --mcp-config $P4/claude-test/mcp-host.json \
  --allowedTools mcp__agentyard__a2a_wait --debug-file $P4/logs/claude-T1.debug \
  "Call the agentyard a2a_wait tool exactly once with seconds=600 and progress=false. Do not call any other tool. When it returns, print the raw tool result verbatim, or the exact error text if it failed."
```

- T2: the same with `seconds=2400 and progress=false`. Expect an error at about 1800 s. Note the exact error text and the elapsed time.
- T3: the same with `seconds=2400 and progress=true`. Check `progress_token_present` in the result. If it's `false`, then Claude sends no progress token, so progress can't reset the idle timer. In that case rerun T3 with `CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT=0` to show that the idle timer is the only limit.
- T4: `--mcp-config $P4/claude-test/mcp-host-timeout5m.json` with `seconds=420 and progress=true`. Expect an error at 300 s even with progress.

Grep the debug file for `progress`, `timeout` and `cancel` afterwards (`grep -iE 'progress|timeout|idle|cancel' $P4/logs/claude-T*.debug`).

### T5 and T6, interactive

```sh
claude --model haiku --strict-mcp-config --mcp-config $P4/claude-test/mcp-host.json
```

1. Prompt: *"Call agentyard a2a_wait with seconds=300 and progress=true, then tell me the result."* Watch what the UI shows from 0 to 2 min (are progress messages shown?) and after 2 min (does it move to a background task? does `/tasks` list it?). Note when and how the result reaches Claude after 300 s.
2. Repeat it with `CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS=0 claude ...`. The call should then block the turn for the whole 300 s. That is the `wait=true` behaviour PLAN.md §4.2 assumes.
3. Esc: *"Call agentyard a2a_wait with seconds=120."* Press `Esc` after about 10 s. Then check the brokerstub output for `cancel id=N` and `a2a_wait aborted`. If you see `conn=… closed (EOF)` instead, Claude restarted the server rather than cancelling the call. If neither appears, the broker never learns about it. Then send *"Call agentyard a2a_ping"* to confirm that the session is still usable.
4. Broker restart during a call: start a 120 s wait, then Ctrl-C brokerstub and restart it. Claude should get a tool error: *"lost the agentyard broker connection mid-call …"*. A following `a2a_ping` should succeed without restarting Claude.

## Variant: host Claude, shim inside the VM over `machine exec`

This is the actual production path minus the VM login. It needs VM `sm-p4-a` from the README setup (alpine, `--mount-socket ~/.agentyard-spike/agents/sm-p4-a.sock:/run/agentyard.sock`, `-v guestbin:/opt/agentyard:ro`) and `./bin/brokerstub sm-p4-a` running. Use `claude-test/mcp-vmexec.json`, whose command is `vm-shim.sh sm-p4-a`, that is `smolvm machine exec -i --name sm-p4-a -- /opt/agentyard/shim`. Rerun T1 and T3. The shim log is at `/tmp/shim.log` inside the VM (`smolvm machine exec --name sm-p4-a -- cat /tmp/shim.log`).

## Variant: Claude inside the VM (once P5/P6 give a VM with claude and a token)

Copy `claude-test/mcp-guest.json` into the VM and run the same `claude -p` commands with `--mcp-config /path/mcp-guest.json`, with auth via `--secret-keychain CLAUDE_CODE_OAUTH_TOKEN=agentyard-spike-claude` as in spikes/README.md. The broker is `./bin/brokerstub <vm-name>`, and the VM's `--mount-socket` points at `~/.agentyard-spike/agents/<vm-name>.sock`.

## Record

For each of T1 to T6, record the elapsed time, whether it succeeded, the exact error text, `progress_token_present`, and what the UI showed. Add the results to README.md under "Answers", replacing the "pending" entries.
