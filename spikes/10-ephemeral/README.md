# P10: `ephemeral` task workers (a fresh VM copy per task)

smolvm 1.41.4, macOS arm64, git 2.56.1, 2026-12-18. No Claude login: plain shells and fake workloads only.

## Question

PLAN.md §2 promises `lifecycle: ephemeral`: "a fresh VM copy per task, discarded afterwards. For parallel throwaway workers". §2.1 ends with "Later: start the template machine `--branchable` and `machine branch` copy-on-write children from it". Which copy mechanism should a worker use? How should its workspace, state, credentials, socket identity and Rex window work? How do results come back, and what does cleanup leave behind?

## Setup

All scratch is in `~/.agentyard-spike/p10/` (deleted by `cleanup.sh`). The template is an APFS clone (`cp -c`) of the e2e template `/tmp/e2e-sm/templates/5754b1d78f08.smolmachine`. It has the same content hash, so smolvm reuses that template's existing storage seed (`_pack-storage-seeds/v2-274492…`), and **no new seed was made**.

| File | What |
|---|---|
| `common.sh` | Paths, the `guard` that stops under 2.5 GB free, `ms`, `vmrec`, and `x` (exec) |
| `socklog.py` | Stands in for the broker. It listens on many Unix sockets and logs each line with the socket it arrived on (the socket is the identity) |
| `mkrepo.sh DIR TRACKED IGNORED` | A synthetic git project: committed files, ignored `node_modules/`, one uncommitted edit and one untracked file |
| `mkworker.sh NAME WS` | **Option (a)**: a cold instance from the template with PlanSpawn's flags. It has its own `/workspace`, `/state` and `--mount-socket`, plus a fake credential bound to `httpbin.org` |
| `probe.sh NAME` | What a VM sees: hostname and env, virtiofs mounts, `/workspace` marker, a socket write, egress, credential substitution, processes |
| `cold-parallel.sh N` | N cold workers created at the same time |
| `golden.sh` + `branch-worker.sh NAME` | **Option (b′)**: a golden with no project mounts, branched per task, with the workspace and state added by `machine mount add` |
| `ask-expose.py PATH` | Asks an exposed guest socket who answers |
| `restore-worker.sh NAME CKPT` | **Option (c)**: a worker created from a checkpoint (`machine create --from X.checkpoint`) |
| `ws-host.sh REPO N` | Host cost of each per-task workspace method |
| `ws-vm.sh` | Each workspace method end to end in a worker: status, edit and commit in the VM, then land the commit as `agentyard/<task>` |
| `cleanup.sh` | Deletes every `sm-p10-*` VM (`--cascade`), stops the logger and removes the scratch dir |

How the credential check works: smolvm scrubs echoed secrets back to the placeholder (P6), so an httpbin echo proves nothing. Instead, the host file holds `base64("p10:secret-<vm>")`, and the guest sends `Authorization: Basic $FAKE_TOKEN` to `httpbin.org/basic-auth/p10/secret-<vm>`. A **200** means the host swapped in that VM's own secret. A 401 would mean someone else's secret, or no swap.

## Results

### Q1: what smolvm 1.41.4 offers

| Mechanism | How | Notes (from the docs, the source and this run) |
|---|---|---|
| **Create from template** (today) | `machine create --from T.smolmachine` + `start` | Takes every runtime flag: mounts, sockets, secrets, credentials, egress, labels |
| **Branch** (alias `fork`) | `machine start --branchable` (a start flag, not a create flag), then `machine branch --from S --name C` | A **live fork**: copy-on-write RAM and disks, and the child resumes the source's running processes. The child record is `golden_rec.clone()` (`src/agent/fork.rs` `prepare_clone_from_snapshot`). Per-branch overrides: `-e`, `--secret-file/-env/-keychain`, `--label`, `-p`, `--branchable`. **Mounts, published sockets, credential bindings and egress are inherited unchanged.** There's also `--freeze-source` (park the source as a reusable base), `--count/--name-prefix` batches, and `--hold` pool slots with `branch-release` |
| **Held pool slot** | `branch --hold --count N` (needs the source parked in `smolvm-branch-ready`), then `branch-release --name C -e …` | `forkpoint_held` / `branchpoint_held` are **true on the slot** while it is parked, and false after release. They don't mean "the parent is held" |
| **Checkpoint → restore** | `machine checkpoint -o X.checkpoint`, then `machine create --from X.checkpoint` (there is no `machine restore`) | A portable file holding RAM and disks. Restoring resumes the captured processes |
| Live changes on a running machine | `machine mount add/remove`, `machine credentials add/remove/refresh`, `update --label` | `mount add` covers only paths the config doesn't already mount. **There is no way to add a socket live**: `--mount-socket` and `--expose-socket` are create-only |

### Q2: cost of each option (200-file workspace)

| | Time to a ready worker (exec answers) | Disk | Host memory, idle (`phys_footprint`) | Keeps the parent's processes? |
|---|---|---|---|---|
| **(a) cold from template** | **0.43 s** sequential (create 0.12 + start 0.21 + exec 0.10); the first in a session took 1.2 s. **3 in parallel: 0.58 s wall** | **0–2 MB** per instance (APFS clone of the storage seed) | **~330–386 MB** per VM (guest RAM is anonymous) | No (fresh boot) |
| (b) branch of a running, agent-like VM | **0.35–0.74 s** (`branch` returns with the child running; exec +42 ms) | **First branch ~320 MB**, the RAM snapshot (`s/<gen>/memory-0.bin`), kept by the source while it lives; later branches 6–10 MB | Child 64–145 MB private; the source drops to 14 MB because its RAM becomes file-backed and shared | **Yes, all of them**: the workload, a detached `nohup` loop, and the `exec -it` "harness" whose pty belongs to the source's pane (an orphan in the child). A counter in RAM continued from the source's value |
| (b′) branch of a **golden** with no project mounts + `mount add` | 0.52–0.80 s (branch 0.38–0.68 + 2× `mount add` 0.08 + exec 0.05). **Held slot → ready: 0.19 s** (release 36 ms + mounts 69 + `credentials add` 38 + exec 45) | ~285 MB snapshot per golden (2 held slots: 285 MB in total) | Golden 14 MB + ~360 MB file-backed; each child 64–145 MB | The golden's workload only |
| (c) checkpoint restore | Capture 1.8–3.2 s (source paused 0.7–0.85 s), 323 MB file. **Restore 5.0 s** (create 3.5 + start 1.4) | +323 MB file + **~500 MB** for the restored machine | (not measured) | Yes: the counter kept counting from the captured value |

What each copy inherits (`probe.sh`, `sock.log`):

| | (a) cold | (b) branch of an agent VM | (b′) golden branch | (c) restore |
|---|---|---|---|---|
| `/workspace`, `/state` | Its own | **The source's, read-write.** The child wrote `written-by-b1` into the source's workspace. `mount add … :/workspace` → `already mounted from the machine's configuration`; `mount remove -t /workspace` → `nothing is attached` (config mounts change only with `update` on a stopped machine); guest `umount` → `target is busy`. Even with a lazy umount, the virtiofs device stays attached, so guest root can mount it again | Its own (`mount add`, live until stop, uid-mapped to `agent`) | Only relocations of mounts captured with `--host-mounts`; a new guest path → `not a captured guest mount` |
| Agent socket (`--mount-socket`) | Its own path | **The source's host path**: `sm-p10-src.sock GET /from=sm-p10-src/host=sm-p10-b1`. The broker would attribute the child's calls to the parent | The golden's single shared path, so identity would have to be a per-branch token | **Refused**: `published sockets cannot be set when restoring`, and capture refuses a machine that has one |
| `--expose-socket` with an explicit host path (rex: vm's Rex socket) | n/a | **The child takes it over.** The host file got a new inode, and every connect then reached the child (`sm-p10-c1` ×3). Branching a `rex: vm` agent would steal its Rex server socket | Same (don't give the golden one) | Refused |
| Egress allow-list | Its own | Inherited (httpbin 200, example.com blocked) | Inherited | Inherited |
| Credential binding | Own placeholder, own secret: 200 | Same placeholder as the source. `--secret-file` at branch time **replaces the value per child** (b2: 200 with its own secret) | Same; also `credentials add` on a running child replaces the value live (200) | Bindings must be captured; a restore only re-authorizes them. Capture refuses host secret refs (`--secret-file`) |
| Env, labels | Its own | Inherited; `-e` / `--label` override per branch | Same | `-e` reaches exec, not the resumed workload |
| Source removable while children live? | n/a | **No**: `machine 'sm-p10-src' is the fork base for 2 clone(s)`. Use `--cascade` or delete the children first | Same | Yes (the checkpoint file is independent) |

### Q3: the workspace (10,002 tracked files, 20,000 ignored, 197 MB repo)

Host side (`ws-host.sh`, 3 runs each):

| Method | Time | Disk (df) | What the worker gets |
|---|---|---|---|
| `git worktree add -b agentyard/<t>` | 0.55–0.60 s | 83 MB | A clean checkout of HEAD. Its `.git` file points at `REPO/.git/worktrees/<t>` (absolute path), so the VM must mount **REPO/.git read-write** |
| `git clone --shared` (alternates) | 0.73–0.82 s | 83 MB | A clean checkout of HEAD with **its own `.git`**. It borrows objects from `REPO/.git/objects`, which the VM mounts **read-only** at the same path |
| `cp -c -R` of the whole folder | **2.9–3.05 s** (30 k files) | 10–28 MB | Everything, including ignored `node_modules` (Mac-native, decision 7) and **the uncommitted edit and untracked file** |
| `cp -c` of everything except ignored dirs | 0.91–0.93 s | 3 MB | The exact working tree with its own `.git` (APFS-cloned objects) |
| VM-internal `git clone --shared /src.git` (REPO/.git mounted read-only) | 16 ms on the host + **264 ms in the VM** | ~0 on the host volume until written | A clean checkout on the VM's own disk. The host can't see it, and it dies with the VM |

On the 200-file repo, every host method took 46–84 ms.

In the VM (`ws-vm.sh`):

| Method | First `git status` | Warm `git status` | Commit | Result lands as `agentyard/<t>` |
|---|---|---|---|---|
| worktree | 1272 ms (virtiofs index refresh) | — | 39 ms | Directly: the commit is already in REPO, since it's the same `.git` |
| shared clone | 932 ms | 3 ms | 18 ms | Bundle in the VM → `git bundle verify` + `git fetch bundle agentyard/t:agentyard/t` on the host: **~100 ms** |
| cp -c | 800 ms (2 changes inherited) | 3 ms | 18 ms | Bundle, ~100 ms. The task's commit also swept in the user's uncommitted README edit (`commit -a`) |
| VM-internal clone | 76 ms (VM disk) | 3 ms | 337 ms (first) | Bundle via a small read-write `/out` mount, ~100 ms |

`rg` over the tree: 22 ms on the VM disk, 28–29 ms over virtiofs. After the first index refresh, virtiofs isn't a bottleneck.

Cleanup costs: `git worktree remove` 369 ms; `rm -rf` of a shared clone 373 ms, of a 30 k-file `cp -c` copy 891 ms; `machine delete` 64–112 ms; `delete --cascade` of a golden with 2 slots 189 ms.

### Q4: state and credentials per copy

- **Cold copies:** each `create` mints its own placeholder, and several VMs can share one host token file: smolvm reads it per request (P6). Each needs its own `.credentials.json` holding its own placeholder, so the state dir must be per worker anyway.
- **Branches:** a child keeps the source's placeholder, and `--secret-file` at branch time (or a live `credentials add`) swaps the value behind it. Credentials alone wouldn't stop branching, but mounts and the socket do (table above).
- **The agent's state dir can't be shared:** host and guest don't share locks (P5), and a live session writes into it. A worker gets a fresh state dir rendered from the spec, plus at most a **copy** of the agent's memory.
- **Not tested here:** Claude itself (no login in this spike).

### Q5: cleanup and leftovers

- A branch source can't be deleted while children exist. When the children go, the source still keeps the last generation's RAM snapshot (319 MB) until it is deleted itself.
- `--hold` slots must be replaced after use ("a consumed slot is disposable").
- Checkpoint restores: no `_restore-checkpoints` cache appeared on 1.41.4 after `create --from X.checkpoint` (the docs describe one from v1.22.0), and nothing was left after deleting the machine and the file.
- After `cleanup.sh`: `~/Library/Caches/smolvm/vms/` holds only what was there before (`_pack-storage-seeds` with the same 5 seeds, and tessera-agent's `050c8baa946df518`). `smolvm machine ls` lists no `sm-p10-*`. `~/.agentyard-spike/p10` is gone. The df noise on this volume is ±200 MB from other processes, so small deltas above are approximate.

## Answers

| Question | Answer |
|---|---|
| 1. Copy mechanisms | Create-from-template; `branch` (live CoW fork, `--branchable` at start, `--hold` pools); checkpoint → `create --from`. Live `mount add` and `credentials add`; no live sockets |
| 2. Cheapest ready copy | **Cold create: 0.43 s, ~0 disk**, and 3 in parallel in 0.58 s. A branch is no faster (0.35–0.8 s), costs a ~300 MB RAM snapshot per source, and only a pre-booted held slot beats it (0.19 s). A restore is 10× slower (5 s) and can't carry the agent socket |
| 2. Does a copy keep the parent's processes? | Branch and restore: **yes**, including an orphaned copy of the pane's harness. Cold: no, which is what a worker wants |
| 3. Workspace | **Host `git clone --shared`**, mounted at `/workspace`, with the main `.git/objects` read-only at its host path. Results come back as a bundle fetched to `agentyard/<task>`. Avoid `git worktree`, which needs the main `.git` read-write: a worker could then set `core.fsmonitor` or `core.hooksPath` in the main repo's config, which would run on the Mac at the user's next `git status` |
| 4. State and creds | A fresh state dir per worker, rendered from the spec, with the agent's memory copied in as a read-only snapshot. The shared host token file is bound per worker with its own placeholder. A branch would keep the parent's mounts, socket and placeholder; it can get new mounts (`mount add`) but **never its own socket** |
| 5. Cleanup | Bundle → fetch → `machine delete` → remove the clone, state and socket. A cold worker leaves nothing in `~/Library/Caches/smolvm`. A branch would pin its source and that source's RAM snapshot |

**Verdict: use option (a), a cold `machine create --from <template>` per task.** Branching is the wrong primitive for project workers on 1.41.4:
- **Branching a project agent breaks isolation and identity.** The child shares the parent's `/workspace` and `/state` read-write, and nothing can detach them. Its socket connects as the parent, and for `rex: vm` agents it takes over the parent's Rex socket.
- **A golden-based branch (b′) only partly fixes this, and gains no speed.** It still needs a shared socket plus per-worker tokens, and a resident golden VM with ~300 MB of RAM snapshot per template.
- **Checkpoints can't hold the agent socket at all.**
- **Cold creates are as fast as branches, isolated by construction, and use the existing PlanSpawn path.** The time that matters is Claude's own startup, a few seconds, which no option avoids, because the harness must start per task with its own workspace and state.

## Implementation spec: `lifecycle: ephemeral`

**Spec.**
- `lifecycle: ephemeral` on a project. It has no long-lived `<project>-agent`; each inbound task gets a worker.
- **Options:**
  - `max_parallel` (default 4);
  - `base` (`head`, the default: the current branch's HEAD; or a ref);
  - `keep_failed` (default false).
- **Forced:** `session: fresh`.
- **Everything else is the project's spec:** template, egress, MCP, permissions, `reads:` and peers.

**Names and identity.**

| What | Value |
|---|---|
| Task id | e.g. `t-81` |
| Worker address | **`<project>#<task>`** (`backend#t-81`) |
| VM | `<project>-<task>` (`backend-t-81`) |
| Labels | `agentyard.agent=<project>`, `agentyard.task=<task>`, `agentyard.role=worker`, plus the usual `template`, `create` and `home` |
| Socket | **`~/.agentyard/agents/<project>--<task>.sock`**, its own `--mount-socket`, so the path is the identity as today. Keep task ids short: macOS socket paths are limited to 104 bytes |

The broker registers `backend#t-81` as a child of `backend`:
- It reports to `backend` in `status` and `list`. Its card isn't discoverable by peers.
- **It may call:** `a2a_reply` for its own task, `a2a_get_task`, `a2a_check_inbox`.
- **It may not call by default:** `a2a_send_task`. The task's trace and hop limits apply if a spec allows it.

**Spawn per task** (the §2.1 sequence with these changes):
1. **Admission:** if `max_parallel` workers of this project are running (or the global `max_workers`, default 8), the task queues and the sender sees `backend: queued (4 workers busy)`.
2. **Template:** as today (the hash is shared with any non-ephemeral use).
3. **Workspace:** `git clone --shared --no-hardlinks -q <project> ~/.agentyard/work/<project>/<task>`, then `git checkout -b agentyard/<task> <base>` (0.06 s for 200 files, 0.8 s for 10 k).
   - If the main checkout is dirty, say so in the envelope ("uncommitted changes in your checkout are not in this copy").
   - Never `cp -c` the folder by default: it is 3–5× slower with ignored dirs, and it carries Mac-native build output and the user's uncommitted edits into the task's commit.
4. **State:** create `~/.agentyard/state/<project>/tasks/<task>/` (0700) and render the harness config into it as for any create: `settings.json`, `.claude.json` seeded with `/workspace` trusted, and `.credentials.json` with this VM's placeholder.
   - Optional: `cp -c` the agent's `claude/projects/-workspace/memory/` into it, a snapshot that is discarded with the task.
   - Never mount the agent's own state dir.
5. **Instance:** `machine create --name backend-t-81 --from <template>` with PlanSpawn's flags, except:
   - `-v <clone>:/workspace`;
   - `-v <project>/.git/objects:<project>/.git/objects:ro`, the alternates target, at its host path;
   - `-v <task state>:/state`;
   - `-v ~/.agentyard/work/<project>/<task>.out:/out`, for the result bundle;
   - `--mount-socket …/<project>--<task>.sock:/run/agentyard.sock`;
   - `-e AGENTYARD_AGENT=backend#t-81`;
   - the same `--secret-file AGENTYARD_CLAUDE_TOKEN=<shared host token file> --credential claude=…@api.anthropic.com`.

   Then `start`. Measured: 0.43 s, 0.58 s for three at once.
6. **Rex:** `rex window new -s <project> <task> -- smolvm machine exec -it … --name backend-t-81 -- claude … "<envelope>"`, so there is **one window per worker in the project's session**, named after the task. Two follow-ups:
   - **Tabs:** tabs opened next to a worker window must exec into *that worker's* VM. `tabs.go` has to map a tab to a VM by window, not by session.
   - **`rex: vm` projects:** the session lives inside a VM that can't exec into another VM. Put their worker windows in a host-server session `<project>-workers` (open decision).
7. **Start check, hooks and delivery:** as for any agent. The task is the first prompt, so nothing is typed.

**How results land.**
- **When the worker calls `a2a_reply`:**
  1. The broker waits for its `Stop` (idle).
  2. It runs `git bundle create /out/result.bundle agentyard/<task> ^<base>` in the worker (`machine exec -u agent`).
  3. On the host it runs `git -C <project> bundle verify` and `git fetch <bundle> agentyard/<task>:agentyard/<task>`.
  4. The reply's artifacts carry `branch: agentyard/<task>` and the head commit.
- **The user's checkout is never written:** no checkpoint ref is needed and HEAD doesn't move. That is decision 3's `land: branch`, without its drawback.
- **The host never runs git inside the worker's clone.** A bundle is data only, while the clone's `.git/config` is worker-controlled. If the VM died first, the broker recreates it cold (0.5 s, the same mounts) just to make the bundle.
- **No commits:** the reply says so, and no branch is made.

**Cleanup.**
- **Normally:** after landing, close the window (the harness exits). Then:
  1. `machine delete -f` (0.1 s);
  2. `rm -rf` the clone, the `.out` dir and the task state dir (0.4 s for 10 k files);
  3. remove the socket.

  Nothing is left in `~/Library/Caches/smolvm`.
- **Touched workers:** a worker you have touched (focused or typed into) is never discarded automatically, per the §2 rule. It shows `done · touched: close its window to discard`.
- **Failures:** a failed or cancelled task deletes the worker, unless `keep_failed` is set, in which case `agentyard discard <project>#<task>` removes it.
- **At daemon start:** reconcile the `agentyard.role=worker` VMs.
  - If its task is open, relaunch `--continue` from the kept task state.
  - If its task is closed, land the result if it hasn't landed, then delete.
  - Delete orphans whose clone dir is gone.

**Parallelism limits.**
- **Memory:** an idle worker VM is ~330–390 MB of host memory before the harness. Claude's own footprint per worker is not measured here and is probably several hundred MB.
- **Disk:** a checkout of the tracked tree (~8 KB per file, 83 MB for 10 k files) plus ~10 MB of VM disk.
- **Defaults:**
  - `max_parallel: 4` per project;
  - `max_workers: 8` per host;
  - refuse new workers below 2 GB free disk, as a guardrail with a clear message.
- **Every worker shares the subscription's usage limits** (§6). `agentyard status` counts them, and `pause` covers workers.

**Not chosen, and when to revisit.**
- **A held branch pool:** a golden per template parked in `smolvm-branch-ready`, with `--hold` slots released per task. It gives a 0.19 s ready worker, but it needs a token-authenticated shared socket and keeps ~300 MB of RAM snapshot plus a resident VM per template. Revisit only if smolvm adds per-branch `--mount-socket`, or if in-VM warm-up (e.g. `npm ci`) dominates and can be done before the branch point.
- **Never branch a live project agent.**

## Proposed plan changes

1. **§2 Agent lifecycle, `ephemeral`:** "A fresh VM per task, created cold from the template (0.4 s) with its own `git clone --shared` workspace, state dir and socket (`<project>#<task>`). The result lands as branch `agentyard/<task>`, and the worker is deleted afterwards."
2. **§2.1 "Later" line:** replace it with: "Branching was measured in P10 and rejected for workers. A branch keeps its source's mounts (read-write), its `--mount-socket` (same identity) and its explicit `--expose-socket` host path (taken over). It runs the source's processes, and it pins the source plus a RAM-sized snapshot. Cold creates are as fast."
3. **§4.1 identity:** add worker addresses `<project>#<task>`, with their socket at `agents/<project>--<task>.sock`.
4. **Decision 3:** ephemeral projects always land on `agentyard/<task>`, through a bundle, and never touch the checkout.
5. **§9 Safety:** a writable mount of a repo's `.git` lets the guest set `core.fsmonitor` or `core.hooksPath`, which then runs on the Mac at the next host `git status`. That's true of today's resident agents too, whose `/workspace` includes `.git`, so it's worth a note or a read-only `.git/config` and `.git/hooks` overlay.
6. **§8 config:** `ephemeral: {max_parallel, base, keep_failed}` and a global `max_workers`.

## Open questions

- Claude's own memory per worker and its start time to SessionStart in a cold worker. Both need a logged-in run, and both set the real `max_parallel` default.
- `rex: vm` projects: where worker windows live (a host-side `<project>-workers` session?), and how a tab next to a worker reaches the worker's VM under `rex: host` (map by window).
- Should a worker see the user's uncommitted changes? The `base: dirty` option would be `cp -c` of the tracked files only (0.9 s for 10 k, no ignored dirs), committed as a base commit on `agentyard/<task>`.
- `git clone --shared` depends on the main repo not pruning objects the clone borrows during the task. That's fine for normal `gc` (reachable or recent objects); a history rewrite plus `gc --prune=now` mid-task would break the worker.
