# Phase 1: walking skeleton (scenario 1, end to end)

Throwaway, like the spikes. Its scripts use files from the spikes, which are no longer in the tree: run
`git checkout 7742a4c -- spikes` first to use them. It joins P2 (guarded typing), P3 (hooks → state), P4 (MCP shim + long waits),
P5 (template), and P6 (hybrid credential) into one working mesh of two agents. The goal is to find what breaks only
when the pieces meet. Tested 2026-12-17, 18:25–18:57 IST: smolvm 1.41.4, Rex 1.0.1, Claude Code 2.1.351
(`--model haiku`), Go 1.27.5.

**Result: done-when met.** Five runs in a row passed, with backend's pane never touched. Three runs went through
the >2-minute background-task path, two runs were human-active, and both branch modes were run (decision 3). The
main output is the [integration surprises](#integration-surprises-the-main-output) list at the end.

## What's here

| Path | What |
|---|---|
| `cmd/broker/main.go` | **The single-file host broker.** It hard-codes `frontend` and `backend` (peers both ways). Each agent has one socket, `~/.agentyard-spike/agents/sk-<agent>.sock`, and the socket is the identity. The broker runs P3's hook→state map, plus `idle-bg` (Stop with `background_tasks`). It reads Rex `rex events -s` for Claude's OSC 7501 root record and for `child_exited`. Tasks and inboxes are in memory, and the broker owns them independently of the waiting call. `a2a_send_task` (default `wait=true`) sends progress every 30 s with the peer's live state (hook state + OSC `msg`), and `task_id` rides on the first progress. Also: `a2a_reply`, `a2a_get_task`, `a2a_check_inbox`, `a2a_list_peers`. SessionStart replies with the brief. Each agent has a delivery queue that calls `scripts/deliver.sh` (inbound `auto`). There's a control socket for `broker list [--json]` and `broker tasks`. Flags: `-run`, `-branch-mode current\|task`, `-max-wait` (caps waits, to force the typed-reply path), `-progress` |
| `cmd/shim/main.go` | Guest stdio MCP server: P4's connection handling (hello, redial, progress relay, cancel), with the five a2a tools. If the connection is lost after the first progress, the error names the task id |
| `cmd/hook-relay/main.go` | P3's relay, unchanged except for the import path: acked hooks and a guest spool |
| `wire/` | P4 framing plus P3 hook types; `Progress.task_id` added |
| `guest/` | `shim` and `hook-relay` (linux/arm64), mounted read-only at `/opt/agentyard` |
| `scripts/deliver.sh`, `claude-box.py` | P2's script, copied; changes are marked `SKEL`. `-k` sets the header kind (`a2a` / `a2a reply`), `SM_AGENT` is used for confirm matching, and the badge is raised in `auto` too (once per delivery) |
| `scripts/render.sh` | Host-side render, run before Claude starts: `settings.json` (P3's 21 hooks, `permissions.defaultMode`, `disableAutoMode`) and `.claude.json` (onboarding done, `/workspace` trusted, the `agentyard` MCP server at user scope) |
| `scripts/up.sh` | Creates the VM from the P5 template with the P6 hybrid credential (placeholder in `.credentials.json`, token bound with `--credential`). Egress is `api.anthropic.com` only. Mounts and socket are set up, then a Rex session `sk-<agent>` with an `agent` window running `smolvm machine exec -it … -- claude --model haiku --permission-mode bypassPermissions` |
| `scripts/run.sh`, `reset.sh`, `collect.sh`, `down.sh`, `broker.sh`, `human.sh`, `tl.py` | Run orchestration: collect the previous run, archive and reset the fixtures, restart broker and agents. `human.sh` types into a pane as a person would. `tl.py` gives a transcript timeline |
| `projects/backend`, `projects/frontend` | Fixtures. Each is its own git repo with tags `base` and `base-slow`, and every run's result is kept on `archive/runN/*` branches |
| `logs/runN/` | Per run: `broker.out` (timeline), `events.jsonl` (every hook and OSC record), `tasks.jsonl`, both Claude transcripts, shim logs, final pane captures, git state and diffs vs `base`, `egress-*.json` (all empty), plus `box-timeline.txt` for runs 4 and 5 |

Fixtures: `backend` is a Go stdlib HTTP API with `GET /users` (11 fixed users), `openapi.yaml`, a passing test, and a
`CLAUDE.md`. `frontend` is a Go CLI that calls `GET /users` and prints names, tested against an httptest stub.
`base-slow` adds backend `check.sh`, which runs vet, the tests, and a **100 s soak test**. Backend's `CLAUDE.md` says to
run it before every commit, which stands in for a slow pre-commit check so that delegations take more than 2 minutes.

### Choices made

- **Permission mode: `bypassPermissions` for both agents, plus `disableAutoMode: "disable"`** (see surprise 1).
  Backend must work unattended, and the rule was "type into frontend once". Bypass is safe enough only inside the VM:
  egress is `api.anthropic.com`, there are no secrets in the guest, the peer mount is read-only, and the Rex socket
  isn't mounted. This matches the spec's `permissions: skip (inside the VM)`.
- **Model: haiku throughout.** Haiku did the whole task every time, so sonnet was never needed.
- **Go in the VM:** `GOTOOLCHAIN=local GOPROXY=off`. The fixtures have no dependencies, so the only egress needed is
  `api.anthropic.com` (`egress-events` was empty in every run).
- **Git identity per agent** via `GIT_{AUTHOR,COMMITTER}_{NAME,EMAIL}` at create (`backend-agent@agentyard.invalid`), so
  agent commits are attributable. The template has no git identity.
- **Fresh agents per run.** The VMs and state dirs are recreated, so each run has a fresh Claude session.

## How to run

```sh
cd skeleton
go build -o bin/broker ./cmd/broker
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o guest/shim ./cmd/shim
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o guest/hook-relay ./cmd/hook-relay

# one run: collect the previous run → reset fixtures → broker → both agents (≈10 s)
BASE=base-slow scripts/run.sh run2 -branch-mode task        # BASE=base for the fast backend; -max-wait 75s forces a typed reply
bin/broker list                                              # TSV; --json for JSON Lines
scripts/human.sh frontend "$(cat logs/run2/human-prompt.txt)" # the one human prompt, typed into frontend's pane
tail -f logs/run2/broker.out                                 # watch
scripts/human.sh frontend "quick question: how is the backend part going?" noenter   # human-active test (no Enter)

# end
scripts/collect.sh run2; kill $(cat ~/.agentyard-spike/sk/broker.pid); scripts/down.sh; scripts/reset.sh run2
```

Prompts: run 1 used "…Make the frontend show users page by page: add a `--page-size` flag (default 5), fetch one page
at a time from the API instead of downloading the whole list, and print a "Page N" header before each page. The backend
GET /users has no pagination yet." Runs 2–5 added: "get that done in the backend first, then build the frontend on top
of what the backend actually ships." (`logs/runN/human-prompt.txt`.)

## Runs

All times are IST, from `logs/runN/broker.out` and the transcripts. "t-1 created" is when frontend's `a2a_send_task`
reached the broker. Backend's pane was never touched in any run.

| Run | Setup | wait | Delegation → reply | Reply path | Background task | Human-active | Result |
|---|---|---|---|---|---|---|---|
| 1 | base, current branch | **false** (haiku's choice) | 47 s | typed into frontend (P2 guards) | no | no | pass |
| 2 | base-slow, `agentyard/t-1` branch | true | 2 m 38 s | tool result → `<task-notification>` turn | **yes** | no | pass |
| 3 | base-slow, current | true | 2 m 26 s | tool result → task-notification turn | **yes** | (missed the window) | pass |
| 4 | base-slow, current | true | 2 m 22 s | tool result → task-notification turn | **yes** | **yes**: unsent text in the box when the reply landed | pass |
| 5 | base-slow, current, `-max-wait 75s` | true (capped) | 2 m 38 s | **typed**, held while human-active | no (cap at 75 s) | **yes** | pass |

**Run 1** (fast backend, current branch)
```text
18:35:38  human prompt typed into frontend
18:35:40–45  frontend reads its code and /peers/backend/openapi.yaml; says "the API change belongs to the backend peer"; ToolSearch for the a2a tools
18:35:48.9  a2a_send_task(backend, wait=false) → {"status":"submitted","task_id":"t-1"}; frontend proposed the contract in the message
18:35:50.0  deliver.sh → backend: delivered+confirmed (1141 B, collapsed to a paste chip; UserPromptSubmit carries the header) 1.1 s after create
18:35:53–36:16  frontend builds its side against its own proposed contract, tests, commits 3e6de2d, ends its turn (idle)
18:36:36.3  backend a2a_reply (commit 066398c on main, files, tests) → waiter gone (wait=false) → reply queued for typing
18:36:38.0  deliver.sh → frontend: "[a2a reply · from backend · task t-1] …" delivered+confirmed
18:36:39–46  frontend checks the commit, copies /peers/backend/*.go to /tmp, builds and runs the real backend, runs its CLI against it: 5/5/1 pages; done
```

**Run 2** (slow backend, task branch)
```text
18:39:05  prompt;  18:39:16.0  a2a_send_task(wait=true) t-1;  18:39:17.0 delivered+confirmed into backend
          (progress every 30 s; not logged by this broker build)
18:41:16  Claude: "still running after 120s … moved to the background as task kejm2wm8x"
18:41:19.5  frontend Stop with background_tasks=1 → broker state idle-bg ("I haven't touched the frontend yet")
18:41:54.5  backend a2a_reply (5ef9f32 on agentyard/t-1, check.sh ok, TestSoak 100 s) → returned as the tool result
18:41:54.5  frontend UserPromptSubmit "<task-notification>… completed" (new turn, nothing typed)
18:41:56–42:30  frontend reads the exact commit (git show 5ef9f32:openapi.yaml, git archive 5ef9f32 | tar -x), builds the real backend, writes and tests its side, commits 566ef5a
```

**Run 3** (slow backend, current)
```text
18:43:28 prompt; 18:43:44.6 t-1 created (after a2a_list_peers); 18:43:45.8 delivered
progress: "backend: working · Editing main.go · 30s" · "backend: working · Running pre-commit check script including soak test · 1m0s" … 2m0s
18:45:44  backgrounded; frontend did NOT end its turn: it kept working on its side against its proposed contract
18:46:06  a2a_get_task("kim2r6ypk") → error "no task visible to you" (Claude's background task id, not ours); then a2a_get_task("t-1")
18:46:10.5  backend reply (4c91d87 on main) → tool result;  18:46:11.06 frontend Stop (background_tasks=[]!);  18:46:11.09 task-notification turn
18:46:13–21  frontend verifies against the real backend and commits 44fdb28
```

**Run 4** (human-active, background path)
```text
18:47:52  t-1 created;  18:49:52  backgrounded;  18:49:55.7  frontend Stop idle-bg
18:49:55  human types "quick question: how is the backend part going?" with no Enter
18:50:13.9  backend reply → tool result → Claude starts the task-notification turn while the text is in the box
box timeline (logs/run4/box-timeline.txt): 18:50:02 text/idle-bg → 18:50:15 text/working → 18:50:47 text/done
→ the human's text was never submitted, merged or cleared; UserPromptSubmit carried only the notification; frontend committed f834434
```

**Run 5** (human-active, typed path)
```text
18:52:18  t-1 created (timeout capped to 75 s by -max-wait)
18:53:33  cap → result {"status":"working","task_id":"t-1","note":"…will be delivered to you as a message… Don't poll."}; 18:53:35 frontend idle
18:53:53  human types the same question, no Enter
18:54:56.7  backend reply (4647321 on main) → waiter gone → queued for typing
18:54:57.9  HELD: "unsent input in input box: 'quick question: …'"; broker raised the agentyard badge (child record blocked; Claude's root record stayed done)
18:55:10  human presses Enter → frontend calls a2a_get_task("t-1"), gets the completed reply, builds, tests, commits 63aea59 (35 s turn)
18:55:11–46  held: "state=working", then "idle for <2s"
18:55:48.8  typed reply delivered+confirmed (52 s queued, 32 attempts) → frontend: "This is the same backend reply I already read through a2a_get_task"
```

## Done-when

**Met: five consecutive passes** (runs 1–5; three were required), each with the fixtures reset by git in between. In
every run backend made the change (code, `openapi.yaml` and tests), ran its checks, committed, and called `a2a_reply`
once with the commit. Frontend then finished its side (code, tests and commit) and verified it against the real backend
built from `/peers/backend`. Nobody touched backend's pane. Frontend's pane got the one prompt, plus, in runs 4 and 5
only, the human-active text (and the Enter in run 5).

- **Background-task path** (delegation >2 min): runs 2, 3 and 4. The hand-off came at exactly 120 s, and the reply
  started a new turn by itself each time.
- **Human-active when the reply arrives**:
  - Run 4 (background path): Claude started the turn under the unsent text, and the text survived untouched.
  - Run 5 (typed path): the guard held the reply, with a badge, until the human was done. It was not typed over the
    text.

## Decision 3 evidence: where backend's changes land

| | Current branch (runs 1, 3, 4, 5) | `agentyard/<task>` branch (run 2) |
|---|---|---|
| What backend did | committed on `main` | `git switch -c agentyard/t-1`, committed, **left it checked out**, named the branch and SHA in its reply |
| How frontend read it | the working tree: `cat`/`Read /peers/backend/*`, `cp /peers/backend/*.go /tmp`, `go build` in `/peers/backend` | **pinned to the SHA**: `git show 5ef9f32:openapi.yaml`, `git archive 5ef9f32 \| tar -x` |
| Worked for frontend | 4/4 | 1/1 |
| Side effects | the change is on the user's own branch at once, with no review step, mixed with whatever the human has there | backend's `main` is untouched; frontend noted "the frontend isn't verified against a main-branch backend, because the paginated change is on agentyard/t-1 and hasn't been merged". The backend checkout (what the human's editor and `/peers/backend` show) is now on the task branch, so a second task would stack on it |

**Read:** both worked equally well for frontend. Because the branch stayed checked out, `/peers/backend` showed the new
code either way. The branch made frontend *more careful*, since it pinned everything to the SHA, which is what you
want. Branch mode is better for the human: nothing lands on their branch unreviewed. Its real cost is that the
working tree switches under the human, and §9 rules out worktrees in VMs. This is one run against four, so it isn't
strong evidence. **Proposed decision:** land on `agentyard/<task>` from the current HEAD, leave it checked out, and have
the reply carry `{branch, commit}`. The sender reads by SHA and the human merges (later via `agentyard accept`/merge).
Add a per-project `land: current` override for solo setups, backed by the §4.2 checkpoint ref.

## Integration surprises (the main output)

Each item is something that broke, or needed a change, only once the pieces met, followed by a proposed PLAN.md
change. PLAN.md was not edited.

1. **`bypassPermissions` opens a first-run dialog that no hook reports.** On the first start, Claude 2.1.351 showed
   *"Make auto mode your default permission mode? ❯ Yes, set auto mode as my default permission mode / No, keep bypass
   permissions"* in both panes, after `SessionStart`. Hooks said `idle` and the input box was gone. A delivery would
   have been held forever (claude-box `none`), and a human pressing Enter would have switched the agent to auto mode.
   The fix was to render `permissions.disableAutoMode: "disable"` (also set top-level) in `settings.json`; seeding
   `bypassPermissionsModeAccepted` and `skipDangerousModePermissionPrompt` was not enough by itself. I set both keys
   and didn't isolate which one did it.
   **Plan §2.1 step 4:** with `permissions: skip`, render `disableAutoMode: "disable"`. Add a start check: after
   `SessionStart`, the input box must parse `empty` within ~5 s, or the agent is `blocked (startup dialog)` with a
   badge. "No first-run screens" can't be proven by seeding alone, because every Claude release can add a new one.

2. **`rex events -s <label>` goes silently blind when a session is recreated.** The subscription binds to the
   session ID that the label named at start. After `rex kill` it keeps running and never exits, so a new session with
   the same label gets no OSC or `child_exited` events. The skeleton restarts the subscription when the agent's block
   ID changes.
   **Plan §5 Rex driver:** subscribe by session ID and also follow server-level events (`rex events --json` without
   `-s`) for session created and removed. Resubscribe on recreate, and treat a subscription with no events while the
   agent is working as suspect.

3. **The model never sees MCP progress, so "the first progress carries `task_id`" doesn't help Claude.** Progress
   reaches only the UI. After the 2-minute hand-off, Claude's synthetic result names *its* task id
   (`kim2r6ypk`), and in run 3 haiku called `a2a_get_task("kim2r6ypk")` and failed before guessing `t-1`.
   **Plan §4.2:**
   - `a2a_get_task` with no id, and `a2a_check_inbox`, list the caller's open tasks.
   - An unknown id returns "no task X; your open tasks: t-1 (backend, working)".
   - The tool description says agentyard task ids look like `t-N`.
   - Keep `task_id` in the first progress for the shim's error text only, since that is the one model-visible use.

4. **`wait=true` is the default, but the model chooses `wait=false` when it has parallel work.** In run 1, haiku
   passed `wait:false`, built its side against the contract it had proposed, and took the reply by typed delivery. With
   "backend first, then frontend" it used `wait=true` 4/4. In run 3, even with `wait=true`, it kept working after the
   hand-off instead of ending its turn.
   **Plan §4.2:** the typed-reply path (§3) is a main path, not a fallback, and it worked cleanly. Keep `wait=true` as
   the default, but don't design as if the waiter is usually there.

5. **A reply the sender already pulled is still typed in (a wasted turn).** In run 5, the human's question led
   frontend to `a2a_get_task("t-1")`, which returned the completed reply. Frontend built and committed. The typed reply
   that was still queued arrived 38 s later, and frontend said "This is the same backend reply I already read".
   **Plan §3/§4.2:** when the sender reads a completed task via `a2a_get_task` or `a2a_check_inbox`, mark the reply
   `seen` and drop its queued typed delivery, or shrink it to a one-line notice. The same goes for a reply returned as
   a tool result, which today needs no typing.

6. **Background replies start a turn under a human who is typing, but never type over them.** This answers P4's open
   question. In run 4 the `<task-notification>` started a frontend turn while "quick question: …" sat unsent in the
   box. The text stayed in the box through the turn and after it. It was never submitted, merged or cleared, and
   `UserPromptSubmit` carried only the notification.
   **Plan §3/§4.2:** note that the `wait=true` path is safe for an attended pane. The `inbound` policy can't apply to it,
   because nothing is typed. If `ask`/`queue` must also cover replies, the broker can hold its response to the waiting
   call while the sender pane is human-active, because it owns the timing. Proposed default: let it through.

7. **The typed path holds correctly, but the policy's "ask" has nothing to accept it.** In run 5, `deliver.sh` held
   the reply ("unsent input in input box"), raised a `agentyard` child badge (Claude's root record was untouched), and
   delivered 3 s after the human’s own turn ended (52 s queued, 32 polls). With no app client focused, this counted as
   "unsent input", not "human typing". Both hold, which is right.
   **Plan §3:** "ask" needs a real hand-over (`agentyard accept` / a key), or the queue simply waits for "box empty and
   stable idle", which is what happened here and felt right. Suggest making that the `auto` behaviour while
   human-active, and keeping `accept` for `ask`.

8. **`Stop` with `background_tasks == []` can be followed by a self-started turn 26 ms later.** In run 3, the MCP task
   completed 0.5 s before frontend's `Stop`. The Stop listed no background tasks, but the `<task-notification>` turn
   began 26 ms after it. A typed delivery in that window would race it. Only the 2 s stable-idle guard protects it.
   **Plan §3 guard 2:** the 2 s stable idle is required, not tunable to 0. Name this case: a background result that
   completes just before Stop.

9. **The PLAN's state set lacks "idle, but background tasks running".** The broker needed an `idle-bg` state (from
   Stop with non-empty `background_tasks`). It is common: in runs 2 and 4 frontend sat in it for the whole wait.
   **Plan §3 / §8.1:** add a `waiting` state ("idle; waiting on N background tasks"). Its delivery action is already in
   the §3 table (queue), and it belongs in `agentyard list`, where `idle` would be wrong.

10. **Hooks and OSC disagree for 5–20 ms at every turn boundary.** OSC `working` arrives about 5 ms *before*
    `UserPromptSubmit`, and `Stop` arrives about 10 ms *before* OSC `done`. The combined state reads
    `disagree(hook=idle,osc=working)` at every start and end of a turn, in every run. That's harmless for delivery,
    since disagreement means hold, but noisy for `list`, progress and badges.
    **Plan §3 combine rules:** add a settle window (~250 ms). Signals that agree within it count as agreeing, and
    display uses the newer one. Only a disagreement that lasts past the window is `disagree`.

11. **MCP tools are deferred behind ToolSearch.** In Claude 2.1.351 the `mcp__agentyard__*` tools aren't loaded up
    front. Every agent's first a2a use cost a `ToolSearch` call (a model round trip of about 2–4 s), every session. The
    model found the tools only because the brief names them.
    **Plan §4.1:** the brief must name the tools exactly. Check whether Claude can mark one server's tools always
    loaded, and if it can, do that for `agentyard`.

12. **Every typed delivery collapsed into a paste chip.** Task bodies were 1.1–1.9 KB and multi-line, so backend's pane
    showed `[Pasted text #N +k lines]`. The model got the full text inside `<pasted_content>`. A human watching
    backend's pane can't see who sent what.
    **Plan §3:** while a delivered task is open, show a `agentyard` child badge on the target ("frontend → t-1: add
    pagination to GET /users"). Keep the envelope's first line as a one-line summary for the transcript.

13. **The peer took liberties with the contract, and only the reply revealed it.** In run 5, backend changed
    `GET /users` to return an envelope (`{users, page, page_size, total}`) instead of the array frontend had asked
    for: a breaking change for array clients. Frontend adapted only because it read the reply carefully. In runs 1 and
    3, frontend built against its *proposed* contract before the reply arrived.
    **Plan §4.2:** `a2a_reply` artifacts add `deviations` (from what was asked) and `breaking: bool`. The task envelope
    tells the peer to report both. The sender's tool result shows them first.

14. **Reads mounts are enough to *run* the peer, not just read it.** Frontend built and ran the real backend from the
    read-only `/peers/backend` every time: `go build` in place, `cp` to `/tmp`, or `git archive <sha>`. That's an
    end-to-end check with no messaging, no write access and no extra egress. It isn't a problem, but it strengthens
    `reads:`.
    **Plan §4.2 read-only peeks:** say this explicitly, and recommend `reads: [peer]` alongside `peers: [peer]`.

15. **Small template gaps.** There's no `python3`: backend reached for a Python edit script, it failed, and backend
    rewrote the file, costing one turn. There's no git identity: set per agent at create, or agents' commits fail or
    get misattributed.
    **Plan §2.1:** the template includes `python3`. The runtime flags always set the `GIT_{AUTHOR,COMMITTER}_*`
    identity `<project>-agent`.

What matched the plan, measured here:
- Delivery latency was 0.7–2.1 s from task creation to the target's `UserPromptSubmit`, mostly the skeleton's 1.5 s
  queue poll; `deliver.sh` itself takes about 0.26 s.
- Every typed delivery was confirmed by the `UserPromptSubmit` header on the first attempt, with no retries and no
  duplicates.
- The 120 s hand-off is exact, and the 30 s progress showed the peer's live OSC `msg` (e.g. "Running pre-commit check
  script including soak test").
- `egress-events` were empty in every run, with the P6 hybrid credential, `api.anthropic.com` only, and Go offline.
- No refresh token and no real token was ever in a VM.

## Usage

Haiku only. Five scenario runs plus a ~6 s smoke task (`logs/smoke`). Per run, from the transcripts:

| Run | frontend API calls | backend API calls | output tokens (both) | cache-read tokens (both) |
|---|---|---|---|---|
| 1 | 11 | 14 | 14.4 k | 0.65 M |
| 2 | 11 | 13 | 20.6 k | 0.67 M |
| 3 | 13 | 12 | 17.2 k | 0.67 M |
| 4 | 12 | 13 | 15.4 k | 0.68 M |
| 5 | 14 | 19 | 18.7 k | 0.95 M |

That is about 25 model calls and 17 k output tokens per scenario. Total: about 132 calls, 86 k output tokens and
3.6 M cache-read tokens. Wall time per run: 70 s (fast backend) to 3.5 min (slow backend).

## Clean-up state

The VMs `sk-*-agent`, the Rex sessions `sk-frontend`/`sk-backend`, the broker, the `rex events` watchers and caffeinate
are all gone. The agent state dirs are deleted (they held only the placeholder credential; the transcripts are in
`logs/`). The fixtures are at `base`, with each run's results on `archive/runN/*` branches. `~/.agentyard-spike/sk/`
still holds small scratch files: stale block ids, state files and `last-run`.
