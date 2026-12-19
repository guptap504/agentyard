# P5: Templates & agent state (part 1: template + spawn, no login)

smolvm 1.41.4, macOS arm64 (16 GiB, 10 cores), 2026-12-17. Claude Code 2.1.351.

## Question

Does the §2.1 split (template → instance → state) work in smolvm, how fast is a spawn, and where does each setting belong: in the pack or in the `machine create --from` flags? This part also produces the **agent base template** that P1–P4 and P6 reuse (`out/agent-base.smolmachine`, plus `mkagent.sh`).

Out of scope here, and still **pending** (they need a logged-in Claude, P6): login surviving recreation, and `claude --resume` continuing a conversation after recreation.

## Setup

Files:

| File | What |
|---|---|
| `template/Smolfile` | debian:trixie-slim, env `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` + `DISABLE_AUTOUPDATER=1`, workdir `/workspace`, `init = sh /agentyard-build/init.sh` |
| `template/init.sh` | apt `git ripgrep curl ca-certificates openssh-client jq procps less util-linux`; Go 1.27.5 from go.dev; user `agent` (uid 1000); Claude native installer run as `agent`; symlinks in `/usr/local/bin`; `safe.directory '*'`; strips `~/.claude*`, apt lists, caches; writes `/etc/agentyard-template` (versions) |
| `build-template.sh` | create build VM `sm-p5-build` → start (runs init) → assert marker → stop → `pack create --from-vm` → `out/agent-base{,.smolmachine}` |
| `mkagent.sh` | create + start an instance from the template with the standard mounts (below) |
| `dummy-sock.py` | host Unix-socket listener that logs lines, so `--mount-socket` has something to bind |
| `timing.sh` | cold / warm / exec timings, 3 runs each |
| `check-template-secrets.sh` | unpacks a `.smolmachine` and greps it for credentials |

Reproduce:

```bash
cd spikes/05-templates-state
./build-template.sh                                   # ~60 s, writes out/agent-base.smolmachine
python3 -I dummy-sock.py ~/.agentyard-spike/agents/sm-p5-a.sock &
./mkagent.sh sm-p5-a ../_fixtures/backend             # create --from + start
smolvm machine exec --name sm-p5-a -- claude --version
./timing.sh sm-p5-a 3
./check-template-secrets.sh out/agent-base.smolmachine
smolvm machine delete --name sm-p5-a -f
```

What `mkagent.sh <name> <workspace> [extra create flags…]` runs:

```bash
smolvm machine create --name <name> --from out/agent-base.smolmachine \
  -u agent -w /workspace \
  -v <workspace>:/workspace \
  -v ~/.agentyard-spike/state/<name>:/state \            # dir created 0700
  -e CLAUDE_CONFIG_DIR=/state/claude -e USER=agent \
  [extra flags…] \
  --mount-socket ~/.agentyard-spike/agents/<name>.sock:/run/agentyard.sock \   # must already be listening (NO_SOCKET=1 skips)
  [--secret-keychain CLAUDE_CODE_OAUTH_TOKEN=agentyard-spike-claude]          # only with WITH_CLAUDE_TOKEN=1 (not tested)
smolvm machine start --name <name>
```

`RECREATE=1` deletes an existing instance first; the state dir is never touched. `TEMPLATE=` points at another `.smolmachine`. Example with egress: `./mkagent.sh sm-p1-a ../_fixtures/backend --allow-host api.anthropic.com`.

## Results

### Distro choice: debian:trixie-slim (glibc)

Both distros were tried with the native installer (`curl -fsSL https://claude.ai/install.sh | bash`) in an ephemeral VM:

| | alpine:3.22 (musl) | debian:trixie-slim (glibc 2.41) |
|---|---|---|
| Native installer | works, installs the musl build; `claude --version` → `2.1.351 (Claude Code)` (needs `libgcc libstdc++ ripgrep bash`) | works; `2.1.351 (Claude Code)` |
| Claude install size | 316 MB | 325 MB |
| Distro Go | 1.24.13 (too old) | older still; both need go.dev tarballs |
| Probe wall time (pull + install) | 105 s | 95 s |

Chose Debian. Both run Claude, so the deciding points were: glibc is what the rest of the template tier will need (MCP server packages with prebuilt native binaries, Node/Python wheels, `CGO` builds), Claude on musl needs extra packages and `USE_BUILTIN_RIPGREP=0` in the docs, and the base image size difference (~8 vs ~30 MB) is lost under Claude's 325 MB. smolvm's own `coding-agent` packet also uses a Debian base.

### Build

Two builds, base image already in the cache:

```
timing: init=56s stop=0s pack=3s total=59s
timing: init=56s stop=0s pack=4s total=60s
Flattened layer: 816844800 bytes
Packed: out/agent-base (stub: 39758KB, total: 335956KB)
Assets: out/agent-base.smolmachine (296196KB compressed)
```

- **Template:** `out/agent-base.smolmachine`, **303 MB** (817 MB of rootfs uncompressed). The 53 MB `out/agent-base` stub is only for running the pack as a standalone executable. `create --from` needs just the `.smolmachine`.
- The pack is a zstd-compressed tar (`agent-rootfs.tar`, `layers/<sha>.tar`, a sparse 20 GiB `storage.ext4`), followed by a JSON manifest and a `SMOLPACK` trailer. `./out/agent-base info` prints the manifest.
- The cold-pull probe above (95 s) gives the template build with no cached image at roughly 60 s plus the pull.

### Spawn timings (median of 3, `timing.sh`)

```
cold[1]: create+start=2719ms exec(claude --version)=201ms total=2920ms   # first create from a new template file
cold[2]: create+start=264ms  exec(claude --version)=211ms total=475ms
cold[3]: create+start=279ms  exec(claude --version)=198ms total=477ms
warm[1]: start=136ms exec=129ms total=265ms
warm[2]: start=141ms exec=116ms total=257ms
warm[3]: start=139ms exec=129ms total=268ms
exec[1]: true=32ms claude--version=34ms
exec[2]: true=31ms claude--version=32ms
exec[3]: true=31ms claude--version=33ms
```

| Path | Median |
|---|---|
| **Cold, first instance after a template (re)build** (create --from + start + exec `claude --version`) | **2.9 s** (one run per template file: smolvm extracts the pack once and caches it under `~/Library/Caches/smolvm/vms/_pack-storage-seeds`) |
| **Cold, template already extracted** | **0.48 s** (create+start 0.27 s, first exec 0.2 s) |
| **Warm** (stop → start + exec) | **0.27 s** (start 0.14 s, exec 0.13 s) |
| **`exec` on a running VM** | **31 ms** (`true`), 33 ms (`claude --version`) |

### Pack vs `create --from` flags

The pack manifest carries: `image` label, `cmd` (`bash`), `env` (PATH plus the Smolfile env), `workdir`, `cpus`, `mem`, **`network: true`**. It does not carry host mounts (the build VM's `/agentyard-build` mount was dropped), the `user`, credentials or secrets.

Tested on `create --from` (instance `sm-p5-b`: `--cpus 2 --mem 2048 -e CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=0 -e FOO=bar -w /tmp --allow-host api.anthropic.com --init '…'`):

| Setting | Where it lives | Runtime flag overrides the pack? |
|---|---|---|
| cpus / mem | pack (4 / 4096) | yes: `nproc`=2, 1989 MiB |
| env | pack (baked) + `-e` | yes: `-e` replaced the baked `…NONESSENTIAL_TRAFFIC=1` with `0`; `FOO=bar` added; `DISABLE_AUTOUPDATER=1` kept |
| workdir | pack (`/workspace`) | yes: `-w /tmp` |
| user | **not in pack**: default exec user is `root` | `-u agent` at create sets the default user for `exec` |
| network | pack (`network: true`, from the build Smolfile's `net = true`) | `--allow-host api.anthropic.com` narrowed it: anthropic → HTTP 404 (reached), example.com blocked. **With no egress flag the instance gets the pack's open network** |
| `--init` | create | yes, it ran on the instance's first start, as root |
| `-v`, `--mount-socket`, `--secret-*`, `--credential`, `--label` | create only | n/a (mounts and secrets are never packed) |

Rebuilding (overwriting) the template file did not touch an existing instance: `sm-p5-a` restarted fine afterwards and still had the old build's `/etc/agentyard-template`. Each instance holds its own copy, and `machine ls --json` reports `image: debian:trixie-slim`, not the template. `--label agentyard.template=<hash>` at create works and shows in `ls --json` under `labels`, so that is how to find stale instances.

### Mounts, ownership, locking (virtio-fs)

Guest `/proc/mounts`: `smolvm0 /workspace virtiofs rw,relatime,idmapped`, `smolvm1 /state virtiofs rw,relatime,idmapped`.

- **Ownership is id-mapped.** Host files (uid 501) show up as `agent:agent` in the guest (with `-u agent`). Guest writes land on the host as `501:20`. Host-written files (e.g. rendered config, 0600) are readable and writable by `agent`. Host-created dirs are writable too.
- **Guest ownership is stored in an xattr**, `user.containers.override_stat` (`501:20:0100600` for an agent-written file). **A file written as guest `root` is stored as `0:0` and is then unreadable by `agent`** (`cat: Permission denied` on a 0600 file). Anything that writes into the state dir from inside the VM must run as `agent`.
- `flock` between two processes **in the guest** works: the second `flock -n` is refused while the first holds it, and succeeds after release. Rename-over (`mv tmp.json atomic.json`) and symlinks work.
- **Locks are not shared across host↔guest:** while a host process held `fcntl.flock` (or `lockf`) on the file, the guest's `flock -n` still got the lock.
- The mounted socket shows in the guest as `srwxrwxrwx root root /run/agentyard.sock`. `curl --unix-socket` from the guest as `agent` reached the host listener (it logged the request lines).

### Persistence without login

1. `sm-p5-a` wrote `/state/claude/marker.txt` (0600), a fake `projects/-workspace/fake-session.jsonl` and a lockfile.
2. The instance was deleted and recreated from the template 5 times (`timing.sh` ×3, then a manual delete + `RECREATE=1 ./mkagent.sh`).
3. On the new instance as `agent`: the marker and the session file were intact, `echo gen3 >> marker.txt` worked, and `flock -n` on the old lockfile worked. On the host, all files were still `501:20` and the dir `0700`.

### Secrets in the template

`check-template-secrets.sh out/agent-base.smolmachine` (8 s):
- The manifest env holds only PATH plus the two Claude flags.
- No `.claude`, `.claude.json`, `.credentials.json`, `.netrc`, `.git-credentials` or ssh keys anywhere in the rootfs. `/home/agent` holds only dotfiles and `.local/{bin,share,state}/claude` (the binary, plus an empty `locks` dir).
- The only token-named file was `/root/.config/go/telemetry/local/upload.token`, empty, written by `go version` during init. `init.sh` now deletes `/root/.config/go`.
- The raw grep finds 0 token-shaped `sk-ant-<kind>NN-<40+ chars>` strings in the whole pack, `storage.ext4` included. The Claude binary holds short literal prefixes (`sk-ant-oat`, `sk-ant-admin01-`, …), so a naive `grep sk-ant-` gives false positives.
- Matches under `usr/local/go/src/**/testdata` (example PEM keys) are Go's own test fixtures and are filtered out.

## Answers (PLAN.md §10, P5 checks)

| Check | Answer |
|---|---|
| Spawn time with the template present; build time without | **Build ≈ 60 s** (cached base image; +pull on a fresh host). **Cold spawn 0.48 s** (2.9 s for the first instance per new template file), **warm 0.27 s**, **exec 31 ms**. |
| Login, history and `--resume` survive delete + recreate | **Mechanism confirmed, Claude itself pending.** Arbitrary files in `CLAUDE_CONFIG_DIR=/state/claude` (including a fake `projects/…/*.jsonl`) survive 5 recreations, readable and writable as `agent`. **Pending (needs a logged-in Claude, P6):** a real `/login` or token, a real conversation, and `claude --resume <id>` after recreation. |
| File locking and permissions on virtio-fs | `flock` works inside one guest. **Not coherent between host and guest.** Ownership is id-mapped: host uid ↔ guest `agent`. Root-in-guest writes become root-owned and are invisible to `agent` when 0600. Rename and symlinks work. |
| The packed template holds no secrets | **Confirmed** by unpacking and grepping (`check-template-secrets.sh`). Secret refs aren't packable by design (smolvm rejects them for packs). |
| Done when: `--resume` continues the old conversation after recreation, still logged in | **Not yet**: blocked on auth. |

## Proposed plan changes

1. **§2.1 spawn timings:** replace "this takes minutes the first time" with "≈1 minute". Add: cold instance from a cached template ≈0.5 s (≈3 s for the first instance after a rebuild), warm start ≈0.3 s, exec ≈30 ms.
2. **§2.1 "the instance is disposable":** create is so cheap (0.5 s vs 0.3 s warm) that agentyard could **recreate the instance on every spawn** and drop the "hash matches → `machine start`" branch. The only cost is the instance disk (Go module/build caches, anything `apt install`ed by hand). If we do that, put caches on the state dir or a separate cache mount (e.g. `GOMODCACHE=/state/cache/go`). Decide at the gate.
3. **§2.1 step 3, runtime flags:** spell out what must always be passed at create, because the pack doesn't carry it or carries an unsafe default:
   - `-u agent`: the pack has no user, so the default would be root.
   - `-w /workspace`
   - `-e CLAUDE_CONFIG_DIR=/state/claude`
   - **an explicit egress policy**: the pack has `network: true`, so an instance created without `--allow-host…` gets the open internet.
   - `--label agentyard.template=<hash>`: the only way to tell which template an instance came from, since `ls` shows the base image.
4. **§2.1 "Agent state":** mount `~/.agentyard/state/<project>/` (0700) at `/state`, with `CLAUDE_CONFIG_DIR=/state/claude` (room for `agy`/`codex` subdirs and the rendered config next to it). Add the rule: **only the agent user writes inside the state dir from the guest**. A root write is stored as root (xattr `user.containers.override_stat`) and then unreadable by the agent. Host-side writes are fine (they appear as the agent user).
5. **§2.1 step 4, render config:** host↔guest file locks are not shared, so rendering into the state dir must finish **before** the harness starts and must never happen while a session runs. That already matches "applies on the next start"; make it explicit.
6. **Template tier:** the harness version belongs in the template hash. The installer pulls "latest" unless pinned (`CLAUDE_VERSION` in `init.sh`). `DISABLE_AUTOUPDATER=1` is baked in so a running agent never drifts from its template.
7. **Template build:** the Smolfile keeps `net = true` only for `init`. It ends up in the pack, which is why (3) needs an explicit egress policy.

Not a plan change, a smolvm finding: **a relative volume in a Smolfile (`.:/x`) resolves against the CWD of `machine create`, not the Smolfile's directory** (the coding-agent docs imply the latter). `build-template.sh` `cd`s first.

## Open questions

- **Pending on auth (P6):** does a `/login` (or `CLAUDE_CODE_OAUTH_TOKEN` via `--secret-keychain`) plus a real session survive recreation, and does `claude --resume` pick it up from `/state/claude/projects/-workspace/`? `WITH_CLAUDE_TOKEN=1` in `mkagent.sh` is untested.
- Does the virtio-fs id-map always target the `-u` user? Observed only with `-u agent` (uid 1000). Not tested: an instance without `-u` (root), or a host uid other than 501.
- Can a pack-derived instance be made **network-less**? No `--no-net` was found, and the pack forces `network: true`. Alternatives: an `--allow-cidr`/`--outbound-localhost-only` trick, or a template built with `net` off and `init` fetching through a different path.
- Disk cost per instance: `du` of the cache dirs shows ~860 MB for one instance and 1.7 GB of pack seeds (two template builds). These are likely APFS clones, so `du` overstates. Measure with `df` before and after N instances, and prune old seeds when templates change (`smolvm pack prune`?).
- Should the base template include Node (for `npx`-style MCP servers) or should that be per-spec toolchain? Left out for now.
- The `WARN refusing stale or transfer-owned VM cleanup … machine execution changed since this handle was acquired` line printed on the first `create` after a delete appeared harmless, but its cause is unknown.

---

# Part 2: login, history and `--resume` across recreation (run in P6, 2026-12-17)

## Setup

The host access token was bound with `--credential`, so the guest holds only a placeholder (see `../06-auth-egress/README.md`). The VM used `~/.agentyard-spike/p6/tok`, a spike-local copy; `WITH_CLAUDE_CRED=1` does the same from the shared secrets file.

```bash
NO_SOCKET=1 ./mkagent.sh sm-p6-k ../_fixtures/backend --allow-host api.anthropic.com --allow-host claude.ai \
  --allow-host platform.claude.com --allow-host claude.com \
  --secret-file CLAUDE_CODE_OAUTH_TOKEN=$HOME/.agentyard-spike/p6/tok --credential claude=CLAUDE_CODE_OAUTH_TOKEN@api.anthropic.com
rex run -s sm-p6 --label k --focus=false -- smolvm machine exec -it --name sm-p6-k -- claude --model haiku
#   … short conversation, /exit
RECREATE=1 NO_SOCKET=1 ./mkagent.sh sm-p6-k …same flags…
rex run -s sm-p6 --label k2 --focus=false -- smolvm machine exec -it --name sm-p6-k -- claude --model haiku --continue
#   … one turn, /exit
RECREATE=1 NO_SOCKET=1 ./mkagent.sh sm-p6-k …same flags…
rex run -s sm-p6 --label k3 --focus=false -- smolvm machine exec -it --name sm-p6-k -- claude --model haiku --resume 3b9afe79-bfae-415f-b0a1-2fc64a4f4e6e
```

## Results

First instance: the onboarding wizard ran (theme → security notes → folder trust, whose default choice is "No, exit"). Then:

```
❯ Remember the codeword BLUE-HERON. Reply with just: noted
● noted
```

The state dir now held `.claude.json`, `history.jsonl`, `projects/-workspace/3b9afe79-….jsonl` (184 KB), `sessions/`, `plugins/`, `policy-limits.json*`, `remote-settings.json` and `settings.json`. Grepping it found 0 token-shaped strings and 0 placeholders.

After `RECREATE=1` (new machine, new `created_at`, new placeholder): `claude auth status` → `{"loggedIn":true,"authMethod":"oauth_token"}`. There was **no onboarding and no trust prompt**, because both live in `/state/claude/.claude.json`. `--continue` showed the old transcript, and:

```
❯ After recreation: what was the codeword? Reply with just the codeword, then -CONT.
● BLUE-HERON-CONT
```

After a second `RECREATE=1`, `--resume 3b9afe79-…`:

```
❯ Resumed by id: repeat the codeword with suffix -RES.
● BLUE-HERON-RES
```

All three runs appended to the same session file.

## Answers (completing Part 1's table)

| Check | Answer |
|---|---|
| Login, history and `--resume` survive delete + recreate | **Yes.** `--continue` and `--resume <id>` both continue the conversation after recreation, still logged in, with no first-run screens. "Logged in" here means the `--credential` binding is passed again at create, which agentyard does on every create anyway. With the access-token-only `.credentials.json` projection (in `/state/claude`), the login file itself also survives, as any state file does |
| Done when | **Met.** |

## Proposed plan changes (additions)

8. **§2.1 render config:** seed `/state/claude/.claude.json` on the first create with `hasCompletedOnboarding`, `lastOnboardingVersion` and `projects["/workspace"].hasTrustDialogAccepted: true`. Otherwise the first interactive start stops on three wizard screens, and the trust prompt's default is "No, exit".
9. **Placeholders are minted per create** and change on every recreation. Nothing in the state dir may hold one across a recreate unless agentyard rewrites it at create (the recommended Claude projection writes the placeholder into `.credentials.json`; `mkclaude-hybrid.sh` does that after each create).

`mkagent.sh` now also has `WITH_CLAUDE_CRED=1` (token bound with `--credential`). The `--secret-keychain` line in Part 1's "What `mkagent.sh` runs" is out of date: `WITH_CLAUDE_TOKEN=1` uses `--secret-file`.
