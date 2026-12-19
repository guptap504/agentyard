# P16: rootless gVisor (runsc) as the backend on Linux hosts with no /dev/kvm

gVisor `release-20261214.0` (runsc spec 1.2.1), Ubuntu 26.04.1 aarch64 on OrbStack (`ssh orb`: kernel 7.2.12-orbstack, no /dev/kvm, cgroup v2, 9 CPUs, 8 GB), plus a check on real Ubuntu 24.04.4 x86_64 (`ssh wtt`). Claude Code 2.1.352, Go 1.27.5, Node v26.15.1, Rex 1.0.1. 2026-12-18. Everything ran as the ssh user, with no sudo and no root.

**Verdict: yes on hosts that allow unprivileged user namespaces. No on stock Ubuntu 24.04 and later, where the AppArmor userns restriction blocks every runsc mode, on real hardware, with no rootless workaround we should ship.**

On orb, rootless `runsc run` with an OCI bundle, `--network=none`, `--host-uds` and systrap does everything smolvm does for an agent:
- the read-write `/workspace`, with files owned by the ssh user on the host;
- read-only folders, enforced by the host kernel;
- a per-agent host Unix socket;
- a Rex server reached from the host;
- with the egress proxy built here (`g16 proxy`), an allowlist and the credential swap. The upstream got the real (fake) token; the sandbox only ever held the placeholder; raw TCP, UDP and DNS out were impossible.

It is cheap:
- a sandbox starts in 12–28 ms;
- an idle one costs about 16 MB (sentry + gofer);
- it outlives the ssh session.

The price is speed and three gaps:
- **Speed:** builds run **1.5–2.1× slower than native on systrap** (ptrace 2–10×).
- **No user mapping:** only the one host uid is mapped, so the agent runs as the sandbox's (virtual) root. A non-root uid can't write `/workspace`.
- **No resource limits:** cgroup limits in the spec are silently ignored.
- **Proxy-only egress:** every tool must honour `HTTPS_PROXY`.

On wtt, with `kernel.apparmor_restrict_unprivileged_userns=1`, every runsc variant fails at `fork/exec /proc/self/exe: permission denied`. AppArmor's `unprivileged_userns` profile denies the re-exec and `setuid`/`setgid`. Even `--TESTONLY-unsafe-nonroot` needs a user namespace.

So gVisor covers no-KVM hosts such as cloud VMs, Arm VMs, Debian, Fedora, and Ubuntu with the restriction off. Stock Ubuntu 24.04+ needs a one-time admin step, or a different, weaker fallback.

## Setup

| File | What |
|---|---|
| `setup.sh` | Fills the orb workdir: runsc (sha512-checked), the `golang:1.27-trixie` rootfs via `g16 pull`, Claude (manifest sha256), Node (SHASUMS256), Rex 1.0.1 (the pinned sha256), the Go module cache, and the workloads |
| `g16/` (module `agentyard-spike/p16`, go-containerregistry v0.22.1) | One static helper, cross-compiled on the Mac (`CGO_ENABLED=0 GOOS=linux GOARCH=arm64`). Subcommands:<br>• `pull`: OCI image → rootfs, no docker, no root<br>• `certs`: proxy CA (name-constrained) + a self-signed upstream cert<br>• `proxy`: the egress proxy<br>• `upstream`: a fake HTTPS API that logs the auth headers it gets<br>• `fwd`: the in-sandbox loopback → Unix socket relay<br>• `udsecho`, `udsdial`: socket round trip<br>• `probe`: tries raw TCP, UDP and DNS |
| `mkbundle.py` | Writes an OCI `config.json` (mounts, uid, env, cwd), stdlib only |
| `nat.sh` | The native baseline: the same rootfs and binaries in an `unshare -Urmp` chroot, with no gVisor |
| `egress-test.sh` | Q4 end to end |
| `bench.sh`, `bench-inside.sh` | Q5. The same script runs natively and in gVisor |
| `rex-test.sh` | Q6 |
| `lifetime.sh` | Q7 start times (`start`), memory (`mem`), ssh survival (`survive-start`, `survive-check`) |
| `agent-idle.sh` | Q7: one idle agent (Rex + Claude + proxy) and its memory |
| `results/` | Raw outputs. `*.txt` and `*.jsonl` are gitignored, as for every spike; the numbers are copied into this README |

The common runsc invocation (Q2):

```sh
runsc --rootless --network=none --host-uds=open [--platform=systrap|ptrace] run --bundle <dir> [--detach] <id>
```

The state dir defaults to `$XDG_RUNTIME_DIR/runsc` (`/run/user/501/runsc`), so it is per user. `--ignore-cgroups` was not needed.

On orb, the scratch rootfs, layers, module cache and workspace (about 2.7 GB) were deleted at the end. Left in `~/agentyard-spikes/gvisor/` (188 MB): `bin/runsc` with its `gvisor-bin/`, `g16`, the scripts, the logs, the test CA and the fake token. On wtt nothing is left.

## 1. Install: yes

```
$ curl -I …/release/latest/aarch64/runsc                     → 404 (no bare binary any more)
$ U=https://storage.googleapis.com/gvisor/releases/release/latest/aarch64
$ curl -fsSLO $U/gvisor.tar.zstd -fsSLO $U/gvisor.tar.zstd.sha512 && sha512sum -c gvisor.tar.zstd.sha512
gvisor.tar.zstd: OK                                           # sha512 f0432ea1927fa0a5…6d483becf3, 61,123,992 bytes, Last-Modified 2026-12-16
$ bin/runsc --version
runsc version release-20261214.0
spec: 1.2.1
```

The release is now a tarball. `runsc` looks for `gvisor-bin/` next to itself (gVisor install docs):

| File | Size |
|---|---|
| `runsc` | 18.5 MB |
| `gvisor-bin/gvisor_sentry` | 53.6 MB |
| `gvisor-bin/checkpointgofer` | 46.6 MB |
| `gvisor-bin/runsc-metric-server` | 20.4 MB |
| `gvisor-bin/runsc-netgofer` | 17.7 MB |
| `containerd-shim-runsc-v1` (not needed) | 22.9 MB |
| **total unpacked** | **172 MB** (61 MB download) |

For agentyard's use, `runsc` and `gvisor_sentry` are about 72 MB.

- **orb has no `zstd` or `bzip2` binary.** I unpacked with Python 3.14's `compression.zstd`. The product should unpack in Go (`klauspost/compress/zstd`) and not depend on host tools.
- **x86_64 on wtt:** the same URL with `x86_64`; `sha512sum -c` OK; `runsc` 19.8 MB; the same version.
- **Pinning:** pin a dated release (`…/release/20261214/<arch>`) and its sha512, not `latest`.

## 2. Run rootless: yes, `run` with an OCI bundle

The rootfs: `g16 pull golang:1.27-trixie images/golang`, using go-containerregistry `remote.Image` for linux/arm64 and `mutate.Extract` (whiteouts applied). It writes every file as the ssh user, skips `chown` and device nodes, and keeps modes, setuid bits and links.

```
image golang:1.27-trixie digest sha256:415670ab…d1ac1d layers 7 compressed 315671680 bytes
extracted 36788 entries (0 device/fifo skipped) into images/golang in 38.866s     # 942 MB on disk
```

| Mode | Result |
|---|---|
| `runsc --rootless do echo hi` | works, but prints `Warning: sandbox network isn't supported with --rootless, switching to host`. **`do` silently gives the sandbox the host network** |
| `runsc --rootless --network=none do …` | works (`hi`), on systrap and ptrace |
| `runsc --rootless run --bundle B id` with no `--network` | **refused**: `rootless sandbox networking requires passt … 2024_07_26 or newer … or use --network=none or --network=host` |
| `runsc --rootless --network=none run --bundle B id` | **works**, systrap and ptrace. `--detach` works too. No cgroup flag was needed |
| `runsc --rootless create` / `start` | `Rootless mode not supported with "create"`. `run --detach` is the way to start a long-lived sandbox, then `runsc exec` |
| `--platform=kvm` | no /dev/kvm. systrap is the default and works inside OrbStack's VM |
| OCI `user` namespace with `uidMappings` (1000→0 or 1000→501) | `cannot create gofer process: gofer: fork/exec /proc/self/exe: invalid argument` / `operation not permitted`. Only the caller's uid can be mapped, because there is no `newuidmap` and no subuid entry, and installing them needs root (gVisor rootless docs) |
| `linux.resources` (memory 256 MiB, 1 CPU) | accepted, **not enforced**: `/proc/meminfo` shows the host's 8 GB and `nproc` 9. Nothing in the container's cgroup is delegated (`0::/.lxc`) |

What the sandbox looks like:
- `uname -r` 4.19.0-gvisor, `id` uid=0 inside, `/proc/self/uid_map` `0 0 4294967295` (gVisor's own view).
- **The sentry on the host:** uid 501, `NoNewPrivs: 1`, `Seccomp: 2`, caps `0x8001f`, held inside its own user namespace only.
- **The gofer:** uid 501, `Seccomp: 2`, chrooted.
- **The root filesystem:** read-only on the host. The sandbox writes to the default `--overlay2=root:self`, an unlinked filestore file. The shared image directory is never changed.

Gotcha: with the sandbox's stdout redirected to a regular file (`> out`), its output was lost. The sentry writes at its own offset, and later writes from the shell overwrote it. A pipe (`| cat > out`) works. The daemon should give sandboxes pipes or ptys, never shared files.

## 3. Mounts: yes

| Check | Result |
|---|---|
| `ws/proj` at `/workspace` rw | read and write work. Inside, files show `0 0` (root). **On the host they are owned by the ssh user** (`501 501`), which is the ownership agentyard wants |
| `ws/other` at `/peers/other` ro | `cannot create /peers/other/x: Read-only file system`. **Enforced by the host kernel:** the gofer's own mounts are `/peers/other ro,nosuid,nodev` and `/workspace rw,nosuid,nodev` |
| uid 1000 inside | `touch /workspace/x: Permission denied`: the workspace is 0755 and owned by "root" inside. With one mapped uid, a non-root agent can't write the project unless the folder is made world-writable |
| `chown 1000 /workspace/f` as root | returns 0 but does nothing (still 0:0). It works on the overlay (`/root`) |
| `chmod 4755 /workspace/f` | works; the host file becomes setuid **to the ssh user itself**, which is harmless |
| `mknod` | `Operation not permitted` |
| Host Unix socket, directory mounted (`run/a1` at `/run/agentyard`) | needs `--host-uds=open`. With `none`: `connect: connection refused` |
| Host Unix socket, the socket file mounted alone (`--ro sock:/run/agentyard.sock`, as smolvm does) | works with `--host-uds=open` |
| Host abstract socket (`@p16-abstract`, listening on the host) | `connection refused` from the sandbox, even with `--host-uds=all`; native connects. Abstract sockets are per sandbox |

The round trip (`g16 udsecho` on the host, `g16 udsdial` inside):

```
echo(pid=2213 uid=501 gid=501): hello-from-sandbox
(round trip incl. connect 241µs)
```

| (1000 sequential round trips, one connection) | per round trip |
|---|---|
| native | 6.1 µs |
| systrap | 58–131 µs |
| ptrace | 13 µs |

The host sees the peer as the sandbox process (uid 501), so identity has to come from **which** socket was dialled, as today with one socket per agent. P3/P4 calls are hundreds of µs anyway.

## 4. Egress: yes. Allowlist + token swap through a host proxy, with no network in the sandbox

The design:
- The sandbox runs with `--network=none`, which leaves only `lo` (`127.0.0.1/8`, `::1/128`).
- Its one way out is `run/eg1/egress.sock`, mounted at `/run/agentyard/egress.sock`.
- Inside, `g16 fwd 127.0.0.1:3128 /run/agentyard/egress.sock` relays to that socket, with `HTTPS_PROXY=http://127.0.0.1:3128`.
- **The proxy (`g16 proxy`) runs on the host:**
  - it accepts `CONNECT` only for allowlisted hosts, on port 443;
  - **swap hosts:** it terminates TLS with its own CA, which is name-constrained to the swap hosts, and checks that the Host header matches the CONNECT target;
  - **the swap:** it replaces the placeholder in `Authorization` or `x-api-key` with the token, re-read from a host-only 0600 file on every request (as smolvm does), and re-originates TLS upstream;
  - **refusals:** an unknown `SMOL_PLACEHOLDER_…` gets a 403;
  - other allowed hosts are spliced without being decrypted.
- Trust inside the sandbox: a per-sandbox bundle (the image's roots plus our CA), mounted read-only over `/etc/ssl/certs/ca-certificates.crt`, plus `NODE_EXTRA_CA_CERTS`.
- The "real" token is `sk-ant-api03-FAKE-P16-NOT-A-REAL-KEY-…`. The sandbox holds `ANTHROPIC_API_KEY=SMOL_PLACEHOLDER_CLAUDE_<32 hex>`.
- `api.fake-anthropic.test` is the local `g16 upstream` on 127.0.0.1:8443, with a self-signed cert.

`egress-test.sh`, from inside the sandbox:

```
--- 1 allowed, swap host, x-api-key placeholder:        200 {"ok":true}
--- 2 allowed, swap host, Bearer placeholder:           200 {"ok":true}
--- 3 swap host, literal wrong token:                   401 fake upstream: bad token
--- 4 swap host, forged placeholder:                    403 agentyard: unknown placeholder
--- 5 swap host, placeholder in the query only:         401   (not swapped, by design: headers only)
--- 6 allowed, spliced (example.com):                   200 <!doctype html>…Example Domain
--- 7 not allowed (github.com):                         curl: (56) CONNECT tunnel failed, response 403
--- 8 not allowed (IP literal 1.1.1.1):                 curl: (56) CONNECT tunnel failed, response 403
--- 9 plain http through the proxy:                     403   (only CONNECT)
--- 10 real api.anthropic.com, placeholder -> FAKE key: 401 {"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"},…}
--- 11 no proxy at all:
tcp 1.1.1.1:443                           blocked: connect: network is unreachable
tcp 140.82.112.3:22 (github)              blocked: connect: network is unreachable
udp 8.8.8.8:53 (raw DNS query)            blocked: connect: network is unreachable
resolver: lookup api.anthropic.com        blocked: dial udp 1.0.0.1:53: connect: network is unreachable
tcp host loopback 127.0.0.1:22            blocked: connect: connection refused      (the sandbox's own lo, not the host's)
https direct (no proxy) api.anthropic.com blocked: lookup … network is unreachable
interface lo flags=up|loopback|running addrs=[127.0.0.1/8 ::1/128]
--- 12 does the real (fake) token appear anywhere the sandbox can see?   matches: 0
       (grep -F over /proc/[0-9]*/environ, /proc/[0-9]*/cmdline, /etc, /tmp, /root, /workspace, /run, /opt)
--- 13 claude -p through the proxy (placeholder api key -> FAKE key at api.anthropic.com)
Invalid API key · Fix external API key
```

What the hosts saw (proxy log and fake-upstream log, both outside the sandbox):

```
{"conn":1,"event":"request","host":"api.fake-anthropic.test","method":"POST","path":"/v1/messages","status":200,"swapped":["x-api-key"]}
{"conn":4,"deny":"unknown placeholder in X-Api-Key",…}
{"conn":7,"event":"deny","host":"github.com","port":"443"}
{"conn":10,"event":"request","host":"api.anthropic.com","path":"/v1/models","status":401,"swapped":["x-api-key"],"ms":266}
{"conn":11,…"path":"/api/claude_code/policy_limits","status":401,"swapped":["x-api-key"]}     # claude
{"conn":12,…"path":"/api/claude_code/settings","status":401,"swapped":["x-api-key"]}           # claude
{"conn":13,…"method":"POST","path":"/v1/messages","status":401,"swapped":["x-api-key"]}        # claude
upstream: {"method":"POST","path":"/v1/messages","proto":"HTTP/2.0","x-api-key":"sk-ant-api03-FAKE-P16-NOT-A-REAL-KEY-0123456789","ok":true,"ua":"curl/8.14.1"}
upstream: {"method":"GET","path":"/v1/models","authorization":"Bearer sk-ant-api03-FAKE-P16-NOT-A-REAL-KEY-0123456789","ok":true}
```

The proxy speaks HTTP/1.1 to the sandbox and HTTP/2 upstream. The fake upstream answers `{"ok":true}` and never echoes the token back. A real API that echoed auth headers would leak the token into the sandbox; smolvm scrubs echoed values, and this proxy doesn't yet.

**Claude Code honours `HTTPS_PROXY`.**
- Its docs say it "respects standard proxy environment variables", checks `https_proxy`, `HTTPS_PROXY`, `http_proxy` and `HTTP_PROXY` in that order, has no SOCKS support, and trusts `NODE_EXTRA_CA_CERTS` plus the OS store ([network-config](https://code.claude.com/docs/en/network-config)).
- **Seen here:** all of `claude -p`'s traffic went through the proxy and trusted our CA (rows 11–13 above).
- **Interactive Claude with no seeded state** fails its first-run connectivity check when the proxy denies `platform.claude.com`. It says so clearly:
  ```
  Failed to connect to platform.claude.com: ERR_PROXY_TUNNEL
  A proxy is configured via HTTPS_PROXY. Check that it allows connections to the host above.
  ```
  With P6's `.claude.json` seed (`hasCompletedOnboarding`, …), it needs only `api.anthropic.com` (`agent-idle.sh`).

Other tools through the proxy:
- `git clone` of prometheus (308 MB, spliced through `github.com`) took **40.9 s in gVisor vs 37.8 s native**; the network is the bottleneck.
- `npm install` warm-up: 30 spliced connections to `registry.npmjs.org`.

## 5. Workloads: yes. 1.5–2.1× native on systrap, 2–10× on ptrace

All runs are on orb, 3 runs each; the tables show the median, in seconds.
- **"Native"** is `nat.sh`: the same rootfs and binaries in a userns chroot, no gVisor, with caches on the host disk under `/workspace`.
- **The gVisor runs** used caches on the rootfs overlay (`/root`, like an agent's `$HOME`). The "ws" run put them on the bind-mounted `/workspace`.
- Toolchains (Go, the module cache, Claude, Node) were mounted read-only, as P14 recommends.
- **The workloads:**
  - `hello` is a std-only `net/http` + `encoding/json` program. P14 doesn't name its code; this one gives P14's numbers on this hardware (cold 3.1 s, vet 0.67 s, against P14's 3.3 s and 0.59 s), so it is very likely the same kind of program.
  - `agentyard` is this repo's `./cmd/agentyard` at HEAD (257 Go files; module cache 368 MB).
  - **cold:** a fresh `GOCACHE`; **warm:** the same build again; then `go vet`.
  - **git:** the prometheus repo (1,797 files, 19,623 commits, 299 MB `.git`).
  - **npm:** express, typescript, eslint, lodash and zod, reinstalled from the npm cache (`--prefer-offline`).

| | native | gVisor systrap | ratio | systrap, ws cache | ratio | gVisor ptrace | ratio |
|---|---|---|---|---|---|---|---|
| `claude --version` | 0.003 | 0.011 | (+8 ms) | 0.014 | | 0.012 | |
| hello cold `go build` | 3.146 | 5.267 | **1.67×** | 4.903 | 1.56× | 8.450 | 2.69× |
| hello warm build | 0.057 | 0.113 | 1.98× | 0.115 | 2.02× | 0.444 | 7.8× |
| hello `go vet` | 0.669 | 1.152 | 1.72× | 1.194 | 1.78× | 2.510 | 3.75× |
| agentyard cold build | 7.579 | 12.024 | **1.59×** | 11.219 | 1.48× | 15.223 | 2.01× |
| agentyard warm build | 0.083 | 0.172 | 2.07× | 0.163 | 1.96× | 0.806 | 9.7× |
| agentyard `go vet ./...` | 2.568 | 4.418 | **1.72×** | 4.198 | 1.63× | 5.888 | 2.29× |
| `git status` (prom) | 0.002 | 0.019 | (+17 ms) | 0.022 | | 0.092 | |
| `git log --oneline \| wc -l` | 0.119 | 0.155 | 1.30× | 0.169 | 1.42× | 0.865 | 7.3× |
| `git grep -c func` | 0.011 | 0.049 | (+38 ms) | 0.038 | | 0.147 | |
| `npm install` (cached) | 0.380 | 0.634 | 1.67× | 0.624 | 1.64× | 3.224 | 8.5× |

Raw lines are in `results/bench-*.txt`. One npm run went to 1.1–1.5 s in both native and gVisor; I put that down to network revalidation.

- **systrap** costs about 1.5–1.7× on compile-heavy work and about 2× on many-small-syscall work (warm builds).
- **ptrace** is far worse on syscall-heavy work (up to 10×). Use systrap. ptrace is only for kernels where systrap fails.
- **Caches on the bind mount or the overlay:** within noise of each other. The gofer's directfs is not the bottleneck.
- **Not comparable with P14's smolvm numbers:** those ran on the Mac. smolvm can't run on orb, which has no KVM. orb is itself a VM on the same M4, so "native" here means VM speed.

## 6. Terminals: yes, a Rex server inside the sandbox

The Rex 1.0.1 arm64 .deb:
- fetched from `pkgs.superlogical.com` and checked against `internal/spec/template.go`'s sha256 (`17e27134…f280a`: OK);
- unpacked with `dpkg-deb -x` and mounted read-only at `/opt/rex/bin`;
- run as the workload: `rex server run --listen unix:///run/agentyard/rex.sock`, with `run/rex1` mounted at `/run/agentyard` and `--host-uds=all` (or `create`; both work).

The host drives it with the same binary run natively on orb (`rex -S unix://…/run/rex1/rex.sock --autostart=false`):

```
server answers 180 ms after runsc run            (160–187 ms over 3 starts)
srw------- 1 prashantgupta prashantgupta 0 rex.sock    # created by the sandbox, appears on the host as the ssh user's
you: uid 4294967295 over unix                     # host caller: no credentials cross the gofer; Rex admitted it anyway
listener: unix:///run/agentyard/rex.sock (unix, peer_credentials, primary)
pid: 1   version: 1.0.1   api: revision 31
$ rex … new p16 --window shell --json             → session:01a28a1a-…, block:01a28a1a-…
--- capture:
root@sandbox:~# echo "[os=$(uname -sr) user=$(id -un) pwd=$PWD tty=$(tty) term=$TERM]"; cd /workspace && ls | head -3; stty size
[os=Linux 4.19.0-gvisor user=root pwd=/root tty=/dev/pts/0 term=xterm-256color]
README  hello  made-by-root
24 80
--- full-screen program (alternate screen, tput lines):  alt-screen ok rows=24
--- the same socket from inside the sandbox:   you: uid 0 over unix
```

PTYs, `send`, `send-key`, `capture`, windows with commands, and the alternate screen all work. I also ran interactive Claude in a block (§7).

There are two differences from P8:
- **Unknown caller:** a host caller arrives with no credentials (`uid 4294967295`), and Rex 1.0.1 still lets it in. Nothing checks who is calling: access rests on the socket file's mode (0600, the ssh user), and on the directory.
- **The agent can drive Rex:** everything inside runs as uid 0, because there is no uid mapping. So the agent can drive its own Rex server through the socket. P8's hardened variant (server as root, tabs as `agent`) depended on a second uid. Here that needs a non-root agent uid, which can't write `/workspace` (§3). This is the main cost of having one mapped uid.

## 7. Lifetime and cost: yes

Start times, 10 runs each (`lifetime.sh start`), in ms:

| | systrap | ptrace |
|---|---|---|
| `runsc run` of `true` (new sandbox + gofer + boot + exit) | 11–28 | 12–21 |
| `runsc run --detach sleep infinity` until `runsc exec true` returns | 12–17 | 14–21 |
| `runsc exec true` in a running sandbox (warm) | 2–3 | 2–7 |
| `runsc exec claude --version` (warm; the first ever was 126 ms, cold page cache) | 7–10 | 8–13 |
| `runsc do true` | 11–20 | 14–19 |
| Rex server answering through the host socket after `runsc run` | 160–187 | |

I checked these by hand: `time runsc run` of `sh -c 'echo inside $(uname -r)'` printed `inside 4.19.0-gvisor` in 0.024 s, so they are real. For comparison, smolvm takes 0.5 s per cached agent (P14). gVisor has no image to unpack: the rootfs is a folder.

Memory, as PSS (`/proc/*/smaps_rollup`) of the sandbox's processes (the sentry plus systrap stubs) and its gofer:

| | sentry tree | gofer | MemAvailable drop |
|---|---|---|---|
| idle `sleep infinity` | 11.7–11.9 MB PSS (RSS 30 MB, 4 procs) | 4.4 MB PSS (RSS 11.9 MB) | 7–8 MB each over 5 sandboxes |
| agent idle: Rex server + an interactive Claude at its first prompt + the `fwd` relay (`agent-idle.sh`) | **anon+shmem 275 MB**, file-backed 1031 MB (the claude and rex binaries, reclaimable) | | 67 MB |

- **The idle agent, from inside:** `ps` shows rex 97 MB, claude 430 MB and fwd 25 MB of RSS; `runsc usage` reports 434 MB.
- **MemAvailable is unreliable here,** because OrbStack balloons the VM's memory. Use the PSS figures.
- **gVisor's own overhead is about 16 MB per sandbox;** the rest is the agent's own processes. P10 measured about 350 MB idle for a smolvm VM.

Surviving the ssh session (`lifetime.sh survive-start`, then exit ssh, wait 15 s, then `survive-check`):

```
my cgroup: 0::/.lxc      sandbox pid 42294 cgroup: 0::/.lxc      gofer cgroup: 0::/.lxc      sandbox parent: 1
loginctl: State=lingering Sessions=c1 Linger=yes; session c1: Type=unspecified Remote=no Service=systemd-user
KillUserProcesses: b false
now 22:40:25; last heartbeats: 17:10:20 17:10:22 17:10:24      (UTC inside; still beating)
ID surv  STATUS running
```

`runsc run --detach` reparents the sandbox to PID 1, and it survived. But **orb can't test the case that matters**:
- OrbStack's ssh creates no logind session (no `session-N.scope`);
- linger is already on;
- KillUserProcesses is `no`.

On a real host:
- **The default case:** with Ubuntu's default (`KillUserProcesses=no`), a `setsid nohup` sandbox outlives the session's scope.
- **With `KillUserProcesses=yes`:** start the daemon under `systemd-run --user` (PLAN §7's user unit) and enable linger. Since systemd 230, the polkit action `set-self-linger` defaults to `allow_any=yes`, so `loginctl enable-linger` needs no root. orb's systemd 259 policy says so; see sources. A host without polkit is untested.

**Untested:** a real sshd + `pam_systemd` session.

## 8. Ubuntu's AppArmor userns restriction: rootless runsc does not work. Tested on real Ubuntu 24.04

wtt is bare metal: Ubuntu 24.04.4, x86_64, kernel 6.8.0-137-generic, user `garvata`, with:
- `kernel.apparmor_restrict_unprivileged_userns = 1`;
- `kernel.apparmor_restrict_unprivileged_unconfined = 0`;
- `unprivileged_userns_clone = 1`;
- subuid entries, but no `newuidmap`;
- `/dev/kvm` present but not accessible.

runsc x86_64 `release-20261214.0` was downloaded to `~/agentyard-spikes/gvisor/` and sha512-checked OK. I used no sudo, docker or lxd.

| Command | Error (exit 128 where runsc ran) |
|---|---|
| `unshare -Ur id` | `unshare: write failed /proc/self/uid_map: Operation not permitted` |
| `unshare -U id` (no mapping) | works: `uid=65534(nobody)` |
| `runsc --rootless --network=none do echo hi` | `Error executing inside namespace: re-executing self: fork/exec /proc/self/exe: permission denied` |
| … `--platform=ptrace` | same |
| … `--ignore-cgroups` | same |
| … `--platform=kvm` | same (fails before the platform matters) |
| … `--network=host` | same |
| `runsc --network=none do echo hi` (no `--rootless`) | `creating container: cannot set up cgroup for root: configuring cgroup: open /sys/fs/cgroup/cgroup.subtree_control: permission denied` |
| `runsc --network=none --ignore-cgroups do echo hi` | `creating container: cannot create gofer process: gofer: fork/exec /proc/self/exe: permission denied` |
| `runsc --TESTONLY-unsafe-nonroot --network=none --ignore-cgroups [--platform=ptrace] do echo hi` | `creating container: cannot create gofer process: unable to run a rootless container without userns` |
| `runsc --rootless --TESTONLY-unsafe-nonroot …` | `re-executing self: fork/exec /proc/self/exe: permission denied` |

The kernel log (`journalctl -k`; the user is in `adm`) shows why:

```
apparmor="AUDIT"  operation="userns_create" info="Userns create - transitioning profile" profile="unconfined" comm="runsc" target="unprivileged_userns"
apparmor="DENIED" operation="capable" profile="unprivileged_userns" comm="runsc" capability=6 capname="setgid"
apparmor="DENIED" operation="capable" profile="unprivileged_userns" comm="runsc" capability=7 capname="setuid"
apparmor="DENIED" operation="exec" info="Failed name lookup - disconnected path" error=-13 profile="unprivileged_userns" name="/proc/self/exe" comm="runsc"
```

The restriction lets an unconfined process create a user namespace, but moves it into the `unprivileged_userns` profile. That profile denies capabilities, so the uid_map write fails, and here it also denies runsc's re-exec of `/proc/self/exe`. **Every runsc mode needs a mapped user namespace, including the TESTONLY one,** so there is no rootless mode left.

Workarounds, none tested (deliberately):
- **An AppArmor profile for runsc with `userns,`:** the sanctioned fix, the same one Ubuntu gives for bwrap. It needs root once (for example a agentyard-provided profile for a fixed runsc path, installed by an admin). **Not seamless,** but it is one step.
- **The sysctl set to 0:** needs root and weakens the whole host.
- **`aa-exec -p <a permissive shipped profile>`** (for example `trinity`, or busybox): this is Qualys's 2025 bypass of the restriction. It works only while `apparmor_restrict_unprivileged_unconfined=0`, which is the case on wtt. **A product must not rely on a security bypass:** Ubuntu treats it as something to mitigate, and an admin flipping one sysctl breaks it.
- **Running under LXD or docker:** both groups are root-equivalent. (Ubuntu notes that LXD disables the restriction while it runs.) Out of bounds.
- **A no-userns fallback** (Landlock + seccomp on the host kernel, for example a Landlock filesystem allowlist with ABI ≥ 4 TCP-connect rules, plus seccomp denying `AF_INET`/`AF_INET6` sockets except via our socket): rootless and works under the restriction. It is much weaker isolation (the full host kernel is exposed), so it would be a labelled "weak" backend. Not explored here.
- **smolvm on KVM, where it exists:** wtt has `/dev/kvm`, but the user isn't in `kvm`. Joining needs an admin, once. For cloud VMs with nested virtualization, this is the better ask.

**So on stock Ubuntu 24.04+, agentyard must detect the restriction and ask for a one-time admin step.** The detection is: `sysctl kernel.apparmor_restrict_unprivileged_userns` is 1 and `unshare -Ur true` fails. The admin step is a runsc AppArmor profile, or kvm group membership. There's no silent rootless path.

## 9. A non-root agent (2026-12-19, orb, runsc release-20261214.0)

Can the agent run as `agent` (uid 1000) in a rootless sandbox and still create files in `/workspace`? No: every way tried fails. The test used a `debian:trixie-slim` rootfs, a `/workspace` bind owned by the ssh user (uid 0 inside), and `mkbundle.py`.

| Tried | Result |
|---|---|
| OCI `uidMappings` for the container (§3) | the gofer can't start: only the caller's uid can be mapped |
| A nested user namespace inside gVisor (`unshare -U`), agent 1000 → the sandbox's 0 | gVisor refuses any `uid_map` whose parent id is 0, even with CAP_SETUID and CAP_SYS_ADMIN (`1000 0 1`, `0 0 1`: EPERM; `1000 1000 1`, `0 1000 1`: ok). `gid_map 1000 0 1` is allowed |
| uid 1000 with CAP_DAC_OVERRIDE and CAP_FOWNER (ambient) | existing files can be changed, but creating a file or folder fails with `Invalid argument`: the gofer can't give it to uid 1000, which isn't mapped on the host |
| An id-mapped `/workspace` mount (OCI 1.1 `uidMappings` on the mount, hostID 0 or 501) | runsc makes it on the host: `failed to start helper process for userns unshare: fork/exec /proc/self/exe: operation not permitted`. The bare `idmap` option is ignored |

Neither `newuidmap` nor a subuid range exists on orb (wtt has both). Mapping more than the one uid takes a host userns made through `newuidmap`, as rootless Podman makes for runsc, and that takes the `uidmap` package and a subuid entry, installed by an admin.

What does work rootless: the agent stays uid 0 but holds **no capabilities** (empty bounding set, `no_new_privs`). It owns every file it needs (they're all the sandbox's 0), and it can't setuid, chown, or bypass permissions. Tools still see uid 0.

## Answers

| Question | Answer |
|---|---|
| 1 Install | **Yes.** A 61 MB tarball (172 MB unpacked: `runsc` 18.5 MB + `gvisor-bin/`), sha512 verified, `release-20261214.0`, arm64 and x86_64. No root, but unpack zstd in Go (orb has no zstd binary) |
| 2 Run rootless | **Yes:** `runsc --rootless --network=none [--host-uds=open\|all] run [--detach] --bundle B id`, then `runsc exec`. `create` is unsupported, `do` silently switches to host networking, and `run` with no `--network` refuses (it wants passt). systrap and ptrace both work; no cgroup flag needed. **Not available:** uid mappings and resource limits (accepted, ignored) |
| 3 Mounts | **Yes.** rw `/workspace` (host files owned by the ssh user), ro enforced by the host kernel in the gofer, a host socket (dir or file mount) with `--host-uds=open`, 6–131 µs per round trip |
| 4 Egress | **Yes, with our own proxy.** Allowlist, deny, raw TCP/UDP/DNS impossible, and the token swapped on egress with the sandbox seeing only the placeholder (0 matches). Claude honours `HTTPS_PROXY` and `NODE_EXTRA_CA_CERTS` |
| 5 Workloads | **Yes.** Claude, git (clone through the proxy, status, log, grep), Go cold/warm/vet, npm. systrap 1.5–2.1× native, ptrace 2–10× |
| 6 Terminals | **Yes.** A Rex server in the sandbox listens on a host-visible socket, and the host CLI opens a session, runs commands and captures. But the agent, also uid 0, can drive it |
| 7 Lifetime | **Yes.** 12–28 ms cold start, 2–3 ms exec, ~16 MB per idle sandbox. It outlived the ssh session on orb, but orb has no logind session, so that is weak evidence |
| 8 AppArmor | **No**, on real Ubuntu 24.04.4: every variant fails at the userns step. The only clean fix needs root once |

## Proposed plan changes

1. **§5 backends, add `gvisor` (Linux only):** used when `/dev/kvm` isn't usable and `unshare -Ur true` succeeds. smolvm stays the default where KVM works (stronger isolation, its own egress and credentials code, P14's numbers).
2. **Install (PLAN §7, "On Linux hosts"):**
   - the remote installer fetches a pinned dated gVisor release plus its sha512 into `~/.agentyard/runtime/gvisor-<date>/`, and unpacks the zstd tarball in Go (keep `gvisor-bin/` next to `runsc`);
   - images are pulled with go-containerregistry into `~/.agentyard/images/<digest>/` as plain folders;
   - toolchain and harness layers are read-only mounts, as P14 already decided.
3. **Egress for gvisor:** build the proxy into the daemon (`g16 proxy` is the prototype), one listener socket per agent, and the relay into the guest binary. Keep P6's rules:
   - an allowlist by name;
   - TLS terminated only on credential hosts;
   - the token re-read per request;
   - forged placeholders get a 403.

   Add the gaps found here:
   - scrub echoed header values;
   - deny connects to private/loopback/metadata addresses after resolving (DNS rebinding);
   - surface denials in `status`, the equivalent of `egress-events`.
4. **Always pass `--network=none`** explicitly. Never use `runsc do` in the product (it falls back to host networking).
5. **Agent uid under gvisor:** run the agent as the sandbox's root, set `IS_SANDBOX=1` (otherwise `--dangerously-skip-permissions cannot be used with root/sudo privileges`), and accept that `rex: vm`'s hardening is weaker. Alternatively, keep `rex: host` for gvisor agents.
6. **Resource limits:** none under rootless gVisor here. On systemd hosts, put each sandbox in a `systemd-run --user --scope -p MemoryMax=… -p CPUQuota=…` (user delegation; untested), or report "no limits".
7. **The Ubuntu 24.04+ restriction:** detect it at `agentyard` remote setup and print the one-time admin command (a runsc AppArmor profile, or `usermod -aG kvm`). Never use `aa-exec` bypasses.

## Open questions

- **Real sshd + `pam_systemd`:** does a `setsid` sandbox survive logout with `KillUserProcesses=yes`, and does `systemd-run --user` with self-enabled linger work with no polkit agent? orb can't show it.
- **The AppArmor profile:** what is the smallest one that lets runsc work under the restriction (`userns,` plus what else?), and can agentyard ship it as a file for the admin to drop into `/etc/apparmor.d/`? Untested; needs root on a test box.
- **Rex and credential-less callers:** Rex 1.0.1 admits a caller with uid 4294967295 over a `peer_credentials` listener. Is that intended? If it isn't, a Rex fix would make the server refuse host callers through gVisor.
- **Bare-metal performance:** systrap on bare-metal Arm and x86 cloud VMs (orb is itself a VM, and the ratio may differ). `--platform=kvm` where /dev/kvm exists but smolvm isn't wanted.
- **Faster egress options:**
  - `--network-proxy-path` (experimental): a SOCK_SEQPACKET socket to an external network stack, which would avoid the in-guest relay;
  - passt, for netstack networking with the proxy enforced by passt instead.
- **Abstract sockets and other host IPC:** confirmed blocked for abstract Unix sockets. FIFOs are off by default (`--host-fifo=none`).
- **Multiple users on one cloud VM:** each user's runsc state lives under their own `$XDG_RUNTIME_DIR/runsc` and their sandboxes run as their uid, so users are separated by normal Unix permissions. Not tested with two accounts.
- **Image pulls for private registries,** and how big the image cache gets per host.

## Sources

- gVisor install: https://gvisor.dev/docs/user_guide/install/ (the tarball, `gvisor.tar.zstd.sha512`, `gvisor-bin/` next to runsc)
- gVisor rootless: https://gvisor.dev/docs/user_guide/rootless/ (re-exec in a new userns, caller-only mapping, `create` unsupported, passt for rootless netstack, `--ignore-cgroups`)
- `runsc help`, `runsc flags`, `runsc help run|do` from release-20261214.0 (`--host-uds none|open|create|all`, `--overlay2` default `root:self`, `--network-proxy-path`, `--TESTONLY-unsafe-nonroot`)
- Claude Code network config: https://code.claude.com/docs/en/network-config (proxy env vars, no SOCKS, `NODE_EXTRA_CA_CERTS`, OS store, required hosts)
- Ubuntu AppArmor userns restriction: https://discourse.ubuntu.com/t/understanding-apparmor-user-namespace-restriction/58007 ; Launchpad bug 2046477 (enabled by default); Docker rootless troubleshooting https://docs.docker.com/engine/security/rootless/troubleshoot/
- Qualys, three bypasses of Ubuntu's unprivileged userns restrictions (2025-03-27): https://www.qualys.com/2025/three-bypasses-of-Ubuntu-unprivileged-user-namespace-restrictions.txt , https://openwall.com/lists/oss-security/2025/03/27/6
- systemd v230 announcement (users may set linger for themselves without authentication): https://lists.freedesktop.org/archives/systemd-devel/2016-May/036706.html ; orb's `/usr/share/polkit-1/actions/org.freedesktop.login1.policy` (`set-self-linger`: allow_any yes, systemd 259)
- Rex 1.0.1 .deb pin: `internal/spec/template.go`; P8 `spikes/08-rex-in-vm/README.md`
- P6 (`spikes/06-auth-egress/README.md`) for the credential and egress rules mirrored here; P14 for the build benchmark and read-only layers
