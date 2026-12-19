# P11: read-only `.git/config` and `.git/hooks` mounts (PLAN.md §11 decision 8, option (a))

smolvm 1.41.4, macOS arm64, host git 2.56.1, guest git 2.47.3 (the e2e template), 2026-12-18. No Claude login: plain shells only.

## Question

An agent can write its project's `.git` (it commits there), so it can plant a config key or hook that runs on the Mac the next time the user runs git in that folder. Option (a) of decision 8: mount `.git/config` (one file) and `.git/hooks` (a folder) read-only over the read-write `/workspace` mount. Can smolvm do that, does the agent's `git commit` still work, and can the agent get around it?

## Setup

All scratch is in `~/.agentyard-spike/p11/` (deleted at the end). The template is an APFS clone (`cp -c`) of `/tmp/e2e-sm/templates/5754b1d78f08.smolmachine`: same content hash, so smolvm reuses that template's storage seed and **no new seed was made** (free space 4143 MB before and after).

| File | What |
|---|---|
| `common.sh` | Paths, the `guard` that stops under 2.5 GB free, `x` (exec as the workload user, `agent`) |
| `mkrepo.sh DIR` | A one-commit repo with git's sample hooks |
| `run.sh` | Every check below in order, then cleanup. `bash run.sh` reproduces it (about 30 s) |

Host git in `run.sh` only resolves paths and lists config (`rev-parse --git-common-dir`, `rev-parse --git-path`, `config --show-origin`, `check-attr`): it never runs a planted hook or driver. The one command it lets git run is `/bin/cat` as a filter, to show what a driver in config does.

The VM is created the way `PlanSpawn` does it (`-u agent -w /workspace -v REPO:/workspace`), plus `-v REPO/.git/hooks:/workspace/.git/hooks:ro`.

## Results

### 1. A single-file mount is refused

```
$ smolvm machine create … -v REPO/.git/config:/workspace/.git/config:ro
Error: mount operation failed: validate host path: source path on host must be a directory (virtiofs limitation): …/repo/.git/config
```

This is by design in the source: `HostMount::new_with_system_mounts` (`src/data/storage.rs`) refuses any source that `!is_dir()`. There is no file-mount flag on `machine create`, and `machine mount add` takes the same `HostMount`.

### 2. A folder mount inside `/workspace` works, and it's enforced on the host

```
67 101 0:34 / /workspace           rw,relatime,idmapped - virtiofs smolvm0 rw
68 67  0:35 / /workspace/.git/hooks ro,relatime,idmapped - virtiofs smolvm1 rw
```

| As `agent` (uid 1000, no sudo) | Result |
|---|---|
| `git add` + `git commit` | **works** (`6afee77 agent commit`) |
| write `.git/hooks/pre-commit` | `Read-only file system` |
| `chmod +x .git/hooks/pre-commit.sample` | `Read-only file system` |
| `rm .git/hooks/commit-msg.sample` | `Read-only file system` |
| `mv .git/hooks .git/hooks-x` (the mount point) | `Device or resource busy` |
| `git config core.hooksPath /workspace/.githooks` | **works**: `file:.git/config /workspace/.githooks` |
| rename a new file over `.git/config` | works |
| unlink `.git/config` and recreate it | works |

As guest **root**, `mount -o remount,rw /workspace/.git/hooks` succeeds (the guest's mount flag says `rw` afterwards), but the write still fails with `Read-only file system`: smolvm's virtiofs server enforces `:ro` on the host side. So the hooks folder really is read-only, even to a guest root.

### 3. Every way around it

None of these touches the read-only mount.

| Bypass | How | Host git sees |
|---|---|---|
| **config is writable** | `git config core.hooksPath …`, `core.fsmonitor`, `filter.x.clean`, … (`.git/config` can't be mounted read-only, see 1) | the planted key |
| **`.git/commondir`** (no write to config or hooks at all) | `mkdir .git/evil`, put a `config` and `hooks/` there, `echo evil > .git/commondir` | `rev-parse --git-common-dir` → `…/repo/.git/evil`; `core.fsmonitor` = `echo P11-FSMONITOR` and `core.hooksPath` from `file:…/.git/evil/config` |
| **rename `.git`**: the ro mount moves with it | `mv .git .git-old` works (only the mount point itself is busy). The mount follows: `/workspace/.git-old/hooks ro`. Copy everything but `hooks` into a new `.git`, then add a writable `hooks/` | `.git/hooks/pre-commit`, `-rwxr-xr-x`, planted by the agent; `rev-parse --git-path hooks/pre-commit` → `.git/hooks/pre-commit` |
| `.git` replaced by a `gitdir: X` file | the same rename, then a one-line `.git` file | git uses X's config and hooks (gitguard's tests cover it) |

A quirk seen in step 6: once `.git/hooks` is gone, smolvm's guest agent recreates the mount target as an empty **root-owned** folder within a second (`drwxr-xr-x root root … hooks`, with `user.containers.override_stat` on the host). It doesn't stop anything: the agent owns the parent, so it renames the stub away. A missing mount target is `create_dir_all`'d as root when mounts are bound (`crates/smolvm-agent/src/attach.rs`, `nsfile.rs`).

Even making `.git` itself a mount point (so it can't be renamed) leaves `config` and `commondir` writable, because commits need `.git` writable: `index.lock`, `HEAD`, `ORIG_HEAD`, `COMMIT_EDITMSG`, `config.lock` all live at its top level.

### 4. Attributes alone run nothing

`.gitattributes` (`* filter=p11 diff=p11 merge=p11`) and `.git/info/attributes` (`* filter=p11b diff=p11b`) both apply (`check-attr`: filter `p11b`, diff `p11b`, merge `p11`). With no driver in config, `GIT_TRACE=1` shows **no `run_command`** for `status`, `diff`, `add`, `diff --cached`, `log -p`, `commit` or `checkout` on the host. Add `filter.p11b.clean=cat` to config and `add` runs `/bin/cat` at once.

So attributes only pick a driver by name, and a driver needs config: a repo's attributes are harmless on their own. The exception is a driver the **user's own** global config defines (git-lfs's `filter.lfs.*`, say): attributes can route files into it. That runs the user's own program on files the agent chose. It is not a planted command, so the watch doesn't track attributes.

## Answers

1. **Can smolvm 1.41.4 mount `.git/config` read-only?** No. Single files are refused ("virtiofs limitation"); only folders mount.
2. **Can it mount `.git/hooks` read-only inside the rw `/workspace`?** Yes. The guest kernel and the host both enforce it, and a guest root can't write through it either.
3. **Can the agent still commit?** Yes.
4. **Do writes to config and hooks fail?** Hooks: yes (write, chmod, rm and rename all fail). Config: no, it can't be protected.
5. **Can it get around them?** Yes, three ways without touching the mount: `core.hooksPath` in the writable config, `.git/commondir` (redirects both config and hooks), and renaming `.git` (the mount moves with it). `include.path` needs a config write, which is already possible.
6. **Rename-over and unlink of `.git/config`?** Both work; nothing in `.git` but the mount point is protected. Over virtiofs the mount point itself gives `EBUSY` to `mv` and `rmdir`, and a missing mount target is recreated root-owned (see the quirk above).
7. **Attributes?** Harmless on their own: no command runs without a driver in config. A user's own global drivers (lfs) can be selected, but that's their program.

**Verdict: option (a) doesn't work in smolvm 1.41.4.** It protects one folder that the agent can route around in three ways, and the file that matters most can't be mounted at all. Even with file mounts, `commondir` and the `.git` rename would remain. **Option (b), the watch, is the defence**, and it must also watch `.git/commondir`, a `.git` file or link, `config.worktree`, every included file, submodule repos under `.git/modules`, and any `core.hooksPath` folder. `internal/gitguard` does all of this.

## Proposed plan changes

- §11 decision 8: **decided (b), on by default.** (a) is rejected: smolvm mounts only folders, and the hooks mount is bypassed by `core.hooksPath`, `.git/commondir` and renaming `.git`.
- §9 Safety notes: say that the user's own git in a project folder is watched, not protected. List what the watch covers, and say that it warns but never blocks.

## Open questions

- Nested repos the agent creates inside the project (`/workspace/vendor/x/.git`) aren't watched; git only goes into them when the user `cd`s there, or when they're registered as submodules (then `.git/modules` covers them).
- The user's other worktrees (`.git/worktrees/<w>/config.worktree`) aren't read.
- If smolvm ever gains file mounts, they still wouldn't close `commondir` or the rename, so this verdict stands.
