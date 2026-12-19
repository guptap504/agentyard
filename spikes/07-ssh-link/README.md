# P7: SSH link (protocol half)

macOS arm64 (Darwin 27.2), OpenSSH_10.5p1 / LibreSSL 3.3.6 on both ends, Go 1.27.5. 2026-12-18. Both "hosts" are this Mac. The "remote" is a private, user-level `sshd` on 127.0.0.1:2222. Its login shell is the user's `fish`.

**Verdict: yes. Framed JSON-RPC over `ssh <host> agentyard link --stdio` holds up as the daemon-to-daemon link, given the rules below.** The test sent 1000 tasks while the connection was dropped 50 times by six methods. Nothing was lost and nothing was duplicated, in 3 of 3 seeded runs. A fourth run added 5 `kill -9` crashes of the remote daemon. It also lost nothing, and the caller saw each reply once. That run re-executed tasks that were running at the moment of a crash, as expected.

Over loopback ssh:
- a message round trip takes 63 µs (p50);
- 1000 pipelined tasks are acked in 14 ms;
- a reconnect takes 72 ms (p50; up to about 120 ms in chaos).

The design that works:
- **`link --stdio` is a stateless byte pump** into the remote host's long-lived daemon. A dropped link kills only the pump, never a task.
- **Every durable message is a request with an idempotency key.** The response is the ack. Each side keeps a journaled outbox, resends whatever is unacked on every new session, and the receiver dedupes by key.
- **Liveness comes from an app-level ping on both sides**, based on *bytes* received, not whole messages. ssh `ServerAlive` is only a backstop.

What this spike can't answer (smolvm on Linux/KVM, remote Rex, real networks) is listed under "Open questions". Those checks need a Linux host.

## Question

Does framed JSON-RPC over `ssh <host> agentyard link --stdio` hold up as the daemon-to-daemon link for multi-host meshes (PLAN §7, §4.1 "Across hosts", §10 P7)? Done when: messages survive a dropped connection with nothing lost or duplicated.

## Setup

Nothing outside the scratch dirs is touched:
- Remote Login stays off.
- No change to `~/.ssh`, `/etc`, launchd or System Settings.
- The user's ssh-agent isn't used (`IdentityAgent=none`, `SSH_AUTH_SOCK=` for the child).
- No VMs.

Scratch is this folder plus `~/.agentyard-spike/p7/`.

| Path | What |
|---|---|
| `wire/` | Copy of `internal/wire` `frame.go` + `wire.go` (the real framing: one JSON-RPC 2.0 message per line, 16 MiB line cap) |
| `cmd/p7/main.go` | `p7 remoted` (the remote host's daemon: a stub) and `p7 link --stdio` (what sshd runs) |
| `cmd/p7/session.go` | One link connection: request/response matching, a single writer goroutine, byte-level keepalive |
| `cmd/p7/outbox.go` | Ordered at-least-once outbox with a window, resend-on-reconnect and an append-only journal |
| `cmd/p7/daemon.go` | The daemon, the same code on both ends: hello, supersede, cards, task/cancel/reply with dedupe, task runner |
| `cmd/p7/transport.go` | Dialing ssh (own pipes, SIGTERM→SIGKILL), backoff, the dial loop, and a chaos TCP proxy (cut, black hole, one-way black hole, reject, bandwidth cap) |
| `cmd/p7/test.go` | The scenarios: `latency throughput large chaos inflight deadlink backoff controlmaster edge` |
| `run-all.sh` | Builds, then runs every scenario into `results/` |
| `results/*.txt`, `results/*.jsonl` | Output of the run reported below |

The private sshd. sshd runs fine as a normal user with no root, PAM or Remote Login. The only noise is a harmless `BSM audit: setaudit_addr failed: Operation not permitted` per login:

```sh
P=~/.agentyard-spike/p7; mkdir -p $P; chmod 700 $P
ssh-keygen -q -t ed25519 -N '' -f $P/hostkey; ssh-keygen -q -t ed25519 -N '' -f $P/id
cp $P/id.pub $P/authorized_keys
cat > $P/sshd_config <<EOF
Port 2222
ListenAddress 127.0.0.1
HostKey $P/hostkey
PidFile $P/sshd.pid
AuthorizedKeysFile $P/authorized_keys
UsePAM no
PasswordAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes
StrictModes no
AllowUsers $USER
LogLevel VERBOSE
EOF
/usr/sbin/sshd -t -f $P/sshd_config
/usr/sbin/sshd -D -e -f $P/sshd_config -p 2222 >> $P/sshd.log 2>&1 &
# stop: kill $(cat $P/sshd.pid)
```

The client never reads `~/.ssh`:

```sh
ssh -F /dev/null -i $P/id -o IdentitiesOnly=yes -o IdentityAgent=none \
    -o UserKnownHostsFile=$P/known_hosts -o StrictHostKeyChecking=accept-new \
    -o BatchMode=yes -o ConnectTimeout=5 -T -e none -o ControlMaster=no -o ControlPath=none \
    -p 2222 127.0.0.1 "$PWD/bin/p7 link --stdio -sock $P/remote.sock"
```

Run: `./run-all.sh` (about 6 minutes), or one scenario, e.g. `./bin/p7 test chaos -n 1000 -drops 50 -seed 1`.

Every scenario starts its own `p7 remoted` on `~/.agentyard-spike/p7/remote.sock` (host id `devbox`, agents `trainer` and `builder`). The test process is the local daemon (host id `mac`, agent `frontend`). Faults go through an in-process TCP proxy that sits between `ssh` and sshd.

## Protocol (as built and validated)

The framing is `internal/wire`, unchanged. The link is **symmetric**: both daemons run the same code, and the only difference is who dials (the side whose mesh config says `host: devbox`). Every method below can flow either way.

| Method | Kind | Semantics |
|---|---|---|
| `hello` | request, dialer → dialee, first on every connection | `{proto, min_proto, host_id, incarnation, role}` → `{proto, host_id, incarnation, superseded}`. The dialer checks `host_id` against its config. `incarnation` is random per daemon start, so a change means the peer restarted. Anything else before hello gets `-32002 hello first` |
| `ping` | request, both ways | Keepalive. Any byte received counts as life |
| `cards` | request (acked), both ways, right after hello | Full snapshot of the cards this peer may see: `{incarnation, version, cards[]}`. Replaces the earlier set. Receiver stamps `address = name@host` |
| `card` | notification | One change, `{incarnation, version, card}`. Version +1 per change. `≤ current` is ignored; a gap or new incarnation triggers `cards.get` (snapshot) |
| `task` | request (acked), with an idempotency `key` (= task id, chosen by the sender) | `{key, task_id, from, to, text, payload, payload_sha256, trace[]}` → `{task_id, state, dup}`. The receiver journals the task, then acks. A duplicate key gets the stored ack with `dup: true` and never runs again |
| `progress` | notification, owner → caller | `{task_id, seq, pct}`. Best effort: sent to the *current* session, dropped while down (counted in the reply) |
| `cancel` | request (acked), key `cancel:<task_id>` | Idempotent. A lost cancel would let a task run on, so it is acked too (PLAN's guest-side `cancel` is a notification; on the link it must not be) |
| `reply` | request (acked), owner → caller, key `reply:<task_id>` | `{task_id, state: completed\|canceled\|failed, text, …}`. Queued in the owner's outbox when the task ends. The caller records it, then acks. A duplicate is acked and not delivered again |
| `link_error` | notification from `link --stdio` itself | "No daemon on this host". The dialer shows it instead of a hello timeout |

Delivery rules (each one was broken or tested on purpose):
1. **Outbox per peer.**
   - It is ordered and journaled, and an item leaves only on its ack.
   - On every new session, all unacked items are sent again in their original order, with up to 256 in flight.
   - A permanent error (invalid params, unknown agent, bad checksum) drops the item and reports a failure to the caller. `-32001 busy` and `-32002 hello first` are retried, never dropped.
2. **Receiver dedupe:** a `key → ack` table is journaled *before* the ack is sent. "Exactly once" for the agent comes from at-least-once delivery plus dedupe at both ends.
3. **The dialer marks hello done inside the read loop.** The peer's first requests (its resent replies) arrive right behind its hello result. The first chaos run checked hello on another goroutine. It answered 21 resent replies with "hello first", and the owner treated that as permanent, so 21 replies were lost. Both halves of that bug are fixed: the check is synchronous, and "hello first" is retryable.
4. **Newest hello from a host wins.** It closes any older session from the same host id (checked: the stale one closed at once, the new one stayed up). This covers a half-open old link that the remote hasn't noticed yet.
5. **One writer goroutine per session.** The read loop never blocks on a write, so bytes keep being read on a stalled link, and keepalive judges by bytes.
6. **The sender enforces the 16 MiB line cap.** The receiver can't name the id of a line it discards, so an oversized request is never answered (see Results).
7. **The daemon owns the task.** The runner never looks at the link that delivered it. Progress goes to whichever session is current, and the reply goes into the outbox.

## Results

### Steady state (`results/latency.txt`, `results/throughput.txt`)

Loopback. "pipe" runs the same `p7 link --stdio` with no ssh, to isolate ssh's cost.

| | pipe | ssh |
|---|---|---|
| Connect: spawn + key exchange + auth + remote shell + hello (n=10, p50 / max) | 2.7 / 3.4 ms | **72 / 77 ms** |
| `ping` round trip (n=1000, p50 / p95 / p99 / max) | 0.033 / 0.053 / 0.065 / 0.106 ms | **0.063 / 0.143 / 0.163 / 0.263 ms** |
| `task` → ack (n=1000, sequential) | 0.029 / 0.044 / 0.074 ms | 0.075 / 0.103 / 0.142 ms |
| `task` → `reply`, zero work (n=300) | 0.039 / 0.053 / 0.066 ms | 0.086 / 0.097 / 0.118 ms |
| 1000 tasks, 200 B, window 256: all acked / all replied | 14 / 14 ms (≈74 k/s) | **14 / 14 ms (≈72 k/s)** |
| 1000 tasks, 200 B, window 1 | 47 ms (21 k/s) | 98 ms (10 k/s) |
| 1000 tasks, 10 KB, window 256 | 53 ms (195 MB/s) | 75 ms (137 MB/s) |

ssh adds about 30–45 µs per round trip on loopback, and about 70 ms per connect. A real link adds the network RTT to both. Pipelining (window 256) hides the RTT; window 1 makes every message wait one RTT.

### Large payloads (`results/large.txt`)

| Payload | Ack | Ping RTT during it (worst) | Longest wait between whole messages at the receiver | Session |
|---|---|---|---|---|
| 1 MB | 29 ms | <1 ms | 24 ms | kept, SHA-256 matches |
| 4 MB | 52 ms | <1 ms | 36 ms | kept |
| 15 MB | 93 ms | 43 ms | 76 ms | kept |
| 1 MB at 1 MB/s (proxy cap) | 1.1 s | 1.1 s | 1.1 s | kept |
| **6 MB at 1 MB/s** | 6.8 s | **6.7 s** | **6.8 s** | **kept, keepalive 1 s×3** |
| 17 MB (over the 16 MiB cap) | **never** (8 s waited) | n/a | n/a | session fine, but the item stays in the outbox |

- **Head-of-line blocking is real.** One big line delays every message behind it in that direction, pings included. At 1 MB/s, a 6 MB task held the link for 6.7 s. With *message*-level liveness on a 3 s window, the receiver would have killed a healthy link. Byte-level liveness kept it up.
- **Over the cap:**
  - The receiver drops the line and can't answer, because it never parsed the id.
  - So the sender waits forever, and it would resend 17 MB on every reconnect.
  - The cap must be checked when the message is queued.
  - Big payloads should travel by reference (see plan changes).

### Drop the connection 50 times mid-stream (`results/chaos-seed*.txt`)

Setup:
- 1000 tasks, submitted over about 25 s with 0–40 ms gaps. Each task:
  - 0–400 ms of work;
  - a payload of 1 B–4 KB on half of them;
  - progress every 50 ms on a quarter;
  - a cancel right after sending on 1 in 20;
  - addressed to `trainer` or `builder`, so the cards flip between idle and working.
- 50 drops, 150–650 ms apart, each one 0–100 ms into whatever is in flight. The method is picked at random:
  - `proxy-cut`: both TCP sides closed;
  - `kill-ssh`: SIGKILL the ssh client;
  - `kill-sshd-session`: SIGKILL the remote per-connection sshd process;
  - `blackhole`: forward nothing and close nothing, until keepalive notices;
  - `blackhole-return-path`: requests arrive, acks don't;
  - `blackhole-forward-path`: the reverse.
- App keepalive is 0.5 s × 3 on both sides. ssh `ServerAlive` is off.

| Seed | Replies (unique / missing / bad SHA) | Remote: unique tasks / executed twice | Dups deduped (remote tasks / caller replies) | Resends (local / remote) | Cancels sent → canceled replies | Cards in sync at end | Reconnect p50 / max |
|---|---|---|---|---|---|---|---|
| 1 | 1000 / 0 / 0 | 1000 / 0 | 375 / 9 | 658 / 432 | 52 → 52 | yes (v42) | 107 / 119 ms |
| 2 | 1000 / 0 / 0 | 1000 / 0 | 75 / 19 | 673 / 177 | 61 → 61 | yes (v48) | 107 / 120 ms |
| 3 | 1000 / 0 / 0 | 1000 / 0 | 429 / 0 | 563 / 450 | 64 → 64 | yes (v32) | 104 / 122 ms |

**PASS × 3.** Every task ran exactly once on the remote, and every reply reached the caller exactly once. The dedupe columns show that the at-least-once path really fired: 75–429 duplicate tasks and 0–19 duplicate replies were absorbed. No `link --stdio` process was orphaned on the remote: 1, the live one, at the end of each run. Each run made 51 sessions with no failed dial.

How fast each drop was noticed (all seeds):
- `proxy-cut`, `kill-ssh`: 0–1 ms (EOF);
- `kill-sshd-session`: about 50–63 ms;
- the three black holes: 1.2–2.0 s, which is the 1.5 s keepalive window plus tick granularity.

**With remote daemon crashes** (`results/chaos-restart-seed4.txt`: 45 drops plus 5 `kill -9` of `p7 remoted` and a restart, journal on):
- 1000/1000 replies, 0 missing, 0 delivered twice. The caller deduped 19 resent replies.
- **21 tasks ran twice:** the ones running at a crash were re-run from the journal and flagged `resumed_after_restart`. That is expected for a stub whose "work" lives in the daemon. The real daemon must re-attach to the agent (in its VM, which outlives the daemon) instead of re-running.
- The journal wasn't fsynced. `kill -9` loses nothing that was written, but power loss could lose the tail. Fsync before acking `task` and `reply`.

**One gotcha found while building the drops:** killing sshd's per-connection `sshd-session [postauth]` (the privileged monitor, child of the listener) **does not drop the connection.** The unprivileged `sshd-session user@notty` child carries it and keeps going. The `ssh` client in a `sleep 30` session exited 0, untouched. The test kills the `@notty` process instead.

### A task in flight when the link drops (`results/inflight.txt`)

The task does 4 s of work with progress every 250 ms. The test kills the ssh client at t=1 s.

| Case | Link back | Reply | Progress |
|---|---|---|---|
| Reconnect held 5 s (task finished while down) | t=6.12 s | **t=6.12 s, in the same millisecond as the hello** | seq 3 before the drop; 12 progresses dropped while down, recorded in the reply |
| Reconnect after 0.8 s (task still running) | t=1.91 s | t=4.00 s, on time | resumed on the new session: seq 3 → 16; 3 dropped |

The remote kept owning the task both times (executed once). The reply waited in the remote outbox and went out right behind the new session's hello.

### Detecting a dead link (`results/deadlink.txt`)

| Fault | ssh `ServerAliveInterval=1`, `CountMax=3` | app ping 1 s × 3 (byte-level) | neither |
|---|---|---|---|
| Network black hole | 3.0 s (`read: EOF` once ssh gives up) | **2.7 s** | not detected in 12 s |
| Remote daemon hung (SIGSTOP `remoted`) | **not detected in 12 s**: sshd answers its keepalives | **2.7 s** | n/a |
| Remote `link --stdio` hung (SIGSTOP) | n/a | **2.7 s** | n/a |

What the remote side sees of a black hole that the local side already gave up on:
- with its own app ping 1 s × 3, the remote `link` process and session are gone at 2.7 s;
- with no remote keepalive, the remote link process is **still there 15 s later**, a half-open session that only "newest hello wins" or TCP eventually clears.

ssh keepalive only proves sshd is alive. The app ping proves the whole path (ssh, `link`, daemon) and is needed on **both** ends.

### Reconnect backoff (`results/backoff.txt`)

The far side refuses connections for 6 s. Base 100 ms, ×2, equal jitter, cap 2 s for the test:
- attempts at 0, 0.09, 0.22, 0.46, 1.17, 2.23, 3.48, 4.95, 6.67 s;
- back up at **6.74 s**, 0.74 s after the far side recovered;
- each refused attempt fails fast (`read: EOF`, ssh exit 255).

The attempt count resets after any successful hello. The first retry after a drop is immediate, which is why the chaos reconnect p50 is about 105 ms: one ssh connect plus the hello.

### ControlMaster (`results/controlmaster.txt`)

| | Connect + hello |
|---|---|
| No mux (`ControlMaster=no`, `ControlPath=none`) | 68 ms p50 |
| First connection with `ControlMaster=auto`, `ControlPersist=60` | 70 ms |
| Through the existing master | **30 ms** p50 |
| Redial through a master whose TCP connection is black-holed | **hangs**: hello gives up at 6 s, no error from ssh |
| Same moment, `ControlPath=none` | 73 ms, works |

A second gotcha: a mux client hands its stdin, stdout and stderr to the master (fd passing). After the client is killed, the master still holds them, so the dialer's pipes never see EOF. Go's `exec.Cmd.Wait` with a non-file `Stderr` hung forever until stderr got its own `os.Pipe`. For one long-lived link, the mux saves about 40 ms per reconnect and buys shared fate with a possibly stuck master.

### Edge cases (`results/edge.txt`)

| Case | Result |
|---|---|
| Login shell prints lines before `link` starts (`echo Welcome…`; `echo '{"not":"rpc"}'`) | hello OK; 2 bad lines skipped (`wire.LineError`, the reader keeps going) |
| Banner with no trailing newline | hello OK, because `link` writes a leading `\n` that ends the partial line. **Without that newline: hello times out** (the banner and the hello result merge into one bad line) |
| `-tt` (a pty) instead of `-T` | broken: the pty **echoes our own hello back**. The dialer answered itself and saw host `mac` instead of `devbox`. Never use a pty |
| `agentyard` not on the remote's non-interactive PATH | ssh exit **127** in 66 ms; stderr `fish: Unknown command: …`. The remote command runs through the user's login shell (`fish -c …` here), with that shell's PATH and rc files |
| Remote daemon not running, no autostart | `link` prints one `link_error` line and exits 3. The dialer reports `remote: no agentyard daemon on this host: …` in 69 ms instead of a hello timeout |
| `link -autostart` | starts `remoted` with `setsid`, hello in 128 ms, and the daemon **outlives the ssh session** |
| Wrong key + `BatchMode=yes` | exit 255 in 31 ms, `Permission denied (publickey).` No prompt, no hang |
| Same host dials twice | the first session closed right after the second hello (`superseded by a newer session from devbox`); the second stayed up |

## Answers (PLAN §10 P7)

| Check | Answer |
|---|---|
| Does framed JSON-RPC over `ssh … link --stdio` hold up? | **Yes.** It keeps the latency of the local socket (tens of µs on loopback) plus the network, pipelines at 70 k msgs/s, and carries 15 MB lines. The 16 MiB cap and head-of-line blocking are the limits; both have fixes below |
| Survives a dropped connection with nothing lost or duplicated? | **Yes, 3/3 runs:** 1000 tasks, 50 drops by six methods, 0 lost, 0 duplicated, 0 orphaned remote processes. Also 0 lost across 5 remote daemon crashes. The design: at-least-once (journaled outbox, the response is the ack, resend everything unacked on reconnect in order) plus dedupe by idempotency key at the receiver, on both ends |
| Reconnect and backoff | Immediate first retry, then 100 ms × 2ⁿ with equal jitter, capped, reset on hello. Reconnect costs one ssh connect: about 70 ms on loopback; a real link adds RTTs |
| Dead-link detection | App ping on both ends, dead after 3 intervals with **no bytes** received. ssh `ServerAlive` misses a hung daemon or relay, and message-level liveness kills healthy links that are carrying a big payload |
| 1 MB task | 29 ms on loopback; 1.1 s at 1 MB/s with the link held for that time. Fine. Above about 1 MB, send by reference |
| Task in flight when the link drops | The remote keeps it. Progress is dropped while down and resumes on the next session. The reply waits in the outbox and arrives right behind the next hello |
| smolvm on Linux/KVM, remote Rex (`rex -S`) | **Not testable here** (no Linux host). See "Open questions" for the exact checks |

## Proposed plan changes

**§7, the link bullet**, replacing "carries framed JSON-RPC and reconnects with a queue":
- The local daemon runs `ssh -T -o BatchMode=yes -o ControlMaster=no -o ControlPath=none -o ServerAliveInterval=15 -o ServerAliveCountMax=3 -o ConnectTimeout=10 -e none <host> <agentyard> link --stdio`.
  - `-T`: a pty echoes the stream back.
  - `BatchMode`: fail in milliseconds instead of waiting on a prompt nobody sees.
  - No mux: a stuck master hangs redials, and fd passing hides EOF.
  - `ServerAlive`: only a backstop.
  - The user's `~/.ssh/config` still applies (Host aliases, `ProxyJump`, `IdentityFile`), and command-line `-o` wins over it.
  - ssh's stderr is captured into the link log.
  - Exit 127 means "agentyard not installed on that host". Exit 255 means an ssh failure (auth, network). Show either with the stderr line.
- `<agentyard>` is an absolute path, `hosts.<name>.agentyard` (default `~/.local/bin/agentyard`). The remote command runs through the user's login shell, whose non-interactive PATH often lacks the install dir.
- `agentyard link --stdio` is a **stateless pump** into the host's daemon socket (`~/.agentyard/agentyardd.sock`). It writes a leading `\n`, and the reader skips non-JSON-RPC lines until hello, which absorbs shell rc output.
  - If the daemon isn't running, it prints a `link_error` line and exits 3.
  - On Linux the daemon is the systemd user unit. A `--autostart` (setsid) fallback works for hosts without one.
- Both daemons run the same code. Either one may send any method. Each enforces its own ACLs and checks `peers` on what it receives.

**§7, a new "Link protocol" subsection** (the table under "Protocol" above):
- `hello` first, from the dialer. It carries `host_id` and `incarnation`; the dialer verifies `host_id`, and the newest hello from a host supersedes older sessions.
- `cards` snapshot after every hello, then `card` deltas carrying a version (gap → `cards.get`).
- `task`, `cancel` and `reply` are acked requests with idempotency keys (`<task_id>`, `cancel:<task_id>`, `reply:<task_id>`). They go through a per-peer ordered outbox (window 256), journaled and fsynced before an ack is sent or a message counts as queued. All unacked items are resent on every new session. The receiver dedupes by key and returns the stored ack.
- `progress` and `card` are best effort.
- Error codes: `-32001 busy` and `-32002 hello first` are retryable and never drop a message. Other errors are permanent and fail the task back to the caller.
- The sender rejects any message over the line cap. Payloads over **1 MB** (a file, a diff, a tarball) go as a reference to a blob sent in ≤256 KB `blob` chunks (or by `scp`/`sftp` on the same host alias), so one big task can't block pings and acks for seconds.
- Keepalive: `ping` both ways every 15 s, dead after 45 s with no bytes received. 15 s stays under typical NAT and Wi-Fi idle timeouts.
- Reconnect: immediate first retry, then 1 s × 2ⁿ with jitter, capped at 30 s, reset on hello. "Retry now" on a network change, a Mac wake, or `agentyard hosts check`.
- The owning daemon owns a delegated task across link drops (the same rule as the guest socket, §4.1). After a daemon restart it re-attaches to running agents instead of re-running their tasks. Only a stub-like stateless task may be re-run, and it is flagged `resumed`.

**§4.1, "Across hosts"**: cards cross the link as a snapshot on every hello plus versioned deltas. The receiver adds `@host`. A new incarnation (the peer restarted) replaces the whole set.

**spikes/README.md, wire format**: on the link, `cancel` is an acked request, not a notification. The dialer must mark hello done inside the read loop, because the peer's first requests arrive right behind the hello result.

## Open questions (need a real Linux host)

**smolvm on Linux/KVM**
- Install and `/dev/kvm` access as a normal user (the `kvm` group). Does `machine create/start/exec` behave as on macOS? Re-run P5's cold and warm spawn timings.
- `--mount-socket` (the P3 agent socket) and `--expose-socket` (P8 in-VM Rex) on Linux. Is the guest → host round trip still in the sub-millisecond range? Re-run `03-hooks-over-socket` `hook-relay ping`.
- Can a `.smolmachine` packed on the Mac (arm64) run on an arm64 Linux host? x86_64 Linux hosts need their own template build. Which architecture is the devbox?
- Egress policy (`--allow-host`, the `--credential` substitution from P6) on Linux.
- virtiofs mount performance for `/workspace`.

**Rex on the remote**
- `rex server install` as a systemd user unit, plus `loginctl enable-linger`. Do sessions survive logout and reboot?
- `rex -S devbox` from the Mac: which transport does it use? Does it honour `~/.ssh/config`? How long do `send` and `capture` take, and do `events` and OSC 7501 status cross it intact?
- Do remote sessions show up in the Rex.app sidebar without extra steps?
- The remote daemon issues `rex send` locally on devbox, with no ssh hop. Confirm the P2 delivery rules hold there unchanged.
- P8's in-VM Rex server on Linux, reached via `--expose-socket`.

**sshd and accounts on a real Linux box**
- Shell rc noise for non-interactive ssh: Debian's bash sources `.bashrc` for sshd commands, and many `.bashrc` files print or run `exec` tricks. The pre-hello skip should cover it; check against real dotfiles.
- `systemd-logind` `KillUserProcesses=yes` (the default on some distros) kills `setsid` children when the ssh session ends. That breaks `--autostart`, so the systemd user unit with linger is the real answer. Test both.
- The daemon socket: `$XDG_RUNTIME_DIR` is removed on the last logout unless linger is on. Use `~/.agentyard/`, or require linger.
- sshd's `MaxSessions`/`MaxStartups`, and `ClientAliveInterval` defaults: they don't matter with app pings, but they're worth recording.

**Real networks and keys**
- WAN RTT and bandwidth: re-run `latency`, `throughput` and `large`, adding `--transport ssh` against the real host.
- NAT and Wi-Fi idle timeouts against the 15 s ping.
- Mac sleep and wake, a network change, Tailscale/WireGuard paths.
- Hardware and FIDO keys (a touch on every reconnect?) and passphrase keys under `BatchMode`. Does the daemon (a launchd agent on the Mac) see `SSH_AUTH_SOCK`?
- Clocks: the host stamps on receipt (as in P3); confirm devbox clock skew never matters.

## Left on disk

- `spikes/07-ssh-link/`: the source, `bin/p7` (5.4 MB), `results/`.
- `~/.agentyard-spike/p7/`:
  - scratch host key, client keys `id` and `id-wrong`, `authorized_keys`, `known_hosts`, `sshd_config`;
  - `sshd.log`, `remoted-*.log`, one test journal.
- sshd is stopped; no `p7` processes and no ssh masters are left.
