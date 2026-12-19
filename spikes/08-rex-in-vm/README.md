# P8: Rex server inside the VM

smolvm 1.41.4, Rex 1.0.1 (host and guest: the same commit, `fd6318a`), macOS arm64, Debian trixie guest. 2026-12-17.

**Verdict: the preferred design works from the CLI side.** A Linux Rex server runs as the VM's workload. The host reaches it through smolvm `--expose-socket`, with no pairing, login or Rex config. Every block opened with no command (a new tab, a split, `rex new` from the Mac) is Linux, as `agent`, in `/workspace`. Event semantics, `write`, `capture` and OSC 7501 match the host server, and latency is within about 2 ms of a host server. The session survives a VM stop and start and an in-VM server restart.

Two things are left for you to check by hand in Rex.app:
- whether it accepts a `unix://` host;
- whether it obeys client actions from a remote server. This one decides how much the hardened variant below matters. We recommend the hardened variant anyway.

The fallback (the daemon replacing Mac tabs) is not needed.

## Question

Can a project's Rex session live on a Rex server inside its VM, so that every tab, including Rex's own "new tab", opens in Linux (PLAN §2, §5, §10 P8)?

## Setup

| File | What |
|---|---|
| `fetch-rex.sh` | Downloads `rex_1.0.1_arm64.deb` from the apt pool into `~/.agentyard-spike/p8/dl-deb/` and checks its SHA-256 against the repo's `Packages` index. Nothing is installed on the Mac |
| `template/init-rex.sh` | `--init` for the build VM: checks the sha, runs `dpkg -i`, makes the state dir, and adds the `/etc/profile.d` cwd hook |
| `build-template.sh` | P5 `agent-base.smolmachine` → build VM `sm-p8-build` (with `--outbound-localhost-only` and the .deb mounted read-only) → init → `pack create --from-vm` → `out/agent-rex.smolmachine` |
| `mkagent-rex.sh` | Creates an instance whose workload is `rex server run`, with the socket exposed at `~/.agentyard-spike/p8/sock/<name>.sock`. `ROOT_SERVER=1` selects the hardened variant |
| `template/agent-login.sh`, `template/init-rootsrv.sh` | The hardened variant: the server runs as guest root, and root's login shell drops to `agent` |
| `rx` | `rx <vm> <rex args>` = `rex -S unix://…/<vm>.sock --autostart=false …` |
| `tabs-test.sh` | The done-when check: opens blocks as a person would and asks each one for its OS, user and cwd |
| `latency.py` | CLI call, OSC→event and write→capture latency through any endpoint |
| `isolation.sh` | Probes host loopback, the gateway, the internet, the host Rex socket path and Rex endpoints from inside the VM |

Reproduce:

```sh
cd spikes/08-rex-in-vm
./build-template.sh                                              # 5 s; out/agent-rex.smolmachine
./mkagent-rex.sh sm-p8-a ../_fixtures/backend                    # server runs as agent
ROOT_SERVER=1 ./mkagent-rex.sh sm-p8-r ../_fixtures/backend --allow-host api.anthropic.com   # hardened
./rx sm-p8-a server status
./tabs-test.sh sm-p8-a ; ./tabs-test.sh sm-p8-r
python3 -I latency.py unix://$HOME/.agentyard-spike/p8/sock/sm-p8-a.sock 20
./isolation.sh sm-p8-a
smolvm machine delete --name sm-p8-a -f ; smolvm machine delete --name sm-p8-r -f
```

The instance command (`mkagent-rex.sh`, default variant):

```sh
smolvm machine create --name <vm> --from out/agent-rex.smolmachine \
  -u agent -w /workspace -v <ws>:/workspace -e USER=agent \
  --expose-socket /home/agent/.local/state/rex/run/server.sock:$HOME/.agentyard-spike/p8/sock/<vm>.sock \
  [egress flags] -- rex server run --log-format text
smolvm machine start --name <vm>
```

The hardened variant differs in these flags: `-u root`, `-e REX_BROWSER=off`, `--init 'sh /p8build/init-rootsrv.sh'`, plus the template dir mounted at `/p8build` and `--expose-socket /root/.local/state/rex/run/server.sock:…`.

Egress used: **none for the build.** The .deb came in through a read-only mount after a host-side download from `pkgs.superlogical.com` (the docs were read from `www.superlogical.com` and the release list from `blob.superlogical.com`). Runtime instances got none, except `--allow-host api.anthropic.com` on the isolation and hardened runs. If the real template downloads it inside the VM instead, it needs only `pkgs.superlogical.com`, because all the dependencies are already in trixie-slim.

## Results

### 1. The package

The `Packages` index for `stable/main/binary-arm64` lists `rex 1.0.1`, `Depends: libc6 (>= 2.26), libpam0g`, `Pre-Depends: passwd`, `Recommends: systemd`, with a 15.3 MB .deb. All three are already in trixie-slim (`libc6 2.41`, `libpam0g 1.7.0`, `passwd 4.17.4`), so `dpkg -i` needs no network. I read its maintainer scripts:
- preinst creates a `rex` system user;
- postinst only prints hints and runs `systemctl` when systemd is running (it isn't in smolvm);
- nothing is enabled.

Contents:
- `/usr/bin/rex` (48 MB, server and CLI in one binary), with a `rex-open` link;
- `xterm-rex` terminfo;
- systemd units;
- `/etc/rex/accounts.jsonc` (empty);
- an ssh `TERM` fallback.

```
rex 1.0.1
commit: fd6318a2a8b1aeb29f554dc25d55aaaa8febbdb0      # host: same commit
api: revision 31 (supports 0 to 31)
Packed: out/agent-rex … Assets: out/agent-rex.smolmachine (313545KB compressed)   # 321 MB vs P5 303 MB
Flattened layer: 865402880 bytes                        # vs 816844800 for P5: +48 MB
timing: total=5s
```

I read the install script (`install.sh`, 2780 lines, downloaded into its own directory) only as far as needed to find the release and package URLs. I never ran it: the direct .deb was simpler, and its checksum can be pinned.

### 2. Reaching the in-VM server

| Path | Works | Auth | Latency (median, n=20) |
|---|---|---|---|
| **`--expose-socket GUEST:HOST`** (a guest-listening Unix socket appears as a host socket file, 0755, in a 0700 dir) | **yes** | none: smolvm's bridge connects in the guest as **uid 0**, and the personal server admits it (`you: uid 0 over unix`, `peer_credentials`) | `server.status` CLI call **18.5 ms**, OSC→event 18.0 ms, write→capture 41.7 ms |
| Throwaway **host** server (scratch socket, for comparison) | - | - | 17.0 / 16.8 / 38.2 ms |
| `-p PORT:7297` + `--extra-listen http://0.0.0.0:7297` | refused by Rex: "a TCP endpoint whose callers Rex cannot identify … `--allow-anonymous`" | - | - |
| the same + `--allow-anonymous` | yes (smolvm binds the host side to `127.0.0.1`/`[::1]` only) | **anonymous, full access for any process on the Mac's loopback** | 19.0 / 19.0 / 42.9 ms |
| `--mount-socket` | the wrong direction (host → guest), not used | | |
| `ssh://` (Rex's recommended remote path) | not tried: it needs sshd in the VM plus a port | | |

The exposed socket keeps working across a VM stop and start, and across an in-VM server restart. While the server is down, the host file stays and connections fail (`no Rex server is running at …`).

### 3. Sessions, blocks, events, send, capture, OSC 7501

```
$ ./rx sm-p8-a new sm-p8 --window shell --json          → session:01a28538-…, block:01a28538-…
agent@sm-p8-a:~$ echo "OS=$(uname -sm) USER=$(id -un) PWD=$PWD SHELL=$SHELL TERM=$TERM"
OS=Linux aarch64 USER=agent PWD=/home/agent SHELL=/bin/bash TERM=xterm-rex      # before the cwd hook
      2       0 agent    rex server run --log-format text
     19       2 agent    -bash
```

- **write** (the driver's `block.method write`, one bracketed paste + CR): `{"bytes_written":58}` in 26 ms. The two pasted lines ran as one paste (bash has `bracketed_paste` set).
- **OSC 7501** (`printf` in the block): both the root record and a child `id=agentyard` record were set. `program_status_changed` arrived on `rex events -s <id> --json`:
  `{"records":[{"state":"working","app":"claude-code","msg":"thinking hard",…,"owner":{"pid":36,"name":"bash"}},{"id":"agentyard","state":"blocked","kind":"permission",…}]}`
- **New: Rex sees the real guest process.** `process` → `{"child":{"pid":36,"user":"agent","name":"bash","cwd":"/home/agent"},…}`, and `process_changed` events name the foreground program (`sleep`). Through `smolvm machine exec -it` on the host server, Rex only ever saw `smolvm-bin` (P1).
- **Close vs crash** (filtered event stream). This matches the host server and `internal/driver/rex` exactly:
  ```
  window close (person)  → window_closed 3d5752, block_closed 7f66fb                 (no child_exited)
  exit 3                 → child_exited eb0fac {"exit_code":3,"error":"exit status 3"}, window_closed, block_closed
  SIGKILL                → child_exited 6fe1a8 {"exit_code":-1,"error":"signal: killed"}, window_closed, block_closed
  ```
- `rex events --all` also shows a `client_connected`/`client_disconnected` pair for every CLI call, so filter those out.

### 4. Tabs with no command (the done-when)

`tabs-test.sh`, after the cwd hook:

```
63b5b7  [os=Linux user=agent pwd=/workspace shell=-bash term=xterm-rex]        # rex new, run from a Mac cwd
72faef  [os=Linux user=agent pwd=/workspace shell=-bash term=xterm-rex]        # window new, no command ("new tab")
68472a  [os=Linux user=agent pwd=/workspace shell=-bash term=xterm-rex]        # split
e69820  [os=Linux user=agent pwd=/tmp shell=-bash term=xterm-rex]              # --cwd /tmp is kept
63fe3e  cmd-pwd=/workspace [os=Linux user=agent pwd=/workspace …]              # a command
```

Rex 1.0.1 has **no server-side default shell or cwd setting**: `init.lua` has resume rules, actions and Lua events, nothing else. The defaults come from the OS:
- **Shell:** the account's passwd shell, as a login shell. Change it with `chsh`, or per block with `--shell`.
- **cwd:** the requested cwd if it exists in the VM. Otherwise, or with none given (the host CLI sends a Mac path), the block starts in `$HOME`. The template's `/etc/profile.d/agentyard-workspace.sh` sends a Rex terminal that starts in `$HOME` to `/workspace`, and the hardened wrapper does the same.
- **Rex.app:** has a per-remote-host "shell each one starts" setting (Settings > Remote Hosts). That is client-side and not needed here.

Env vars passed with `create -e` reach every tab, because the workload's env is the server's env. So do the pack's baked env vars (seen: `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`, `DISABLE_AUTOUPDATER=1`). Rex adds `COLORTERM=truecolor`, `TERM=xterm-rex` (the terminfo is in the template), `REX_BLOCK`, `OSC7577_TOKEN`, a per-terminal `SSH_AUTH_SOCK`, and `BROWSER=rex-open`. The guest has no `TZ`, so pass `-e TZ=<host tz>` at create.

### 5. VM stop and start, server restart

| Event | What happened |
|---|---|
| `smolvm machine stop` (85 ms) | The workload gets SIGTERM, and Rex saves: `Rex server stopped`, then on the next start `restored saved sessions … clean_shutdown=true`. The host `rex events` stream ends with `server went away: … EOF`. No `child_exited` or `block_closed` is sent |
| `machine start` (0.18 s, server answers about 100 ms later) | **The same session, window and block IDs** (`db7bba`, `a0dc18`, `0309b3`), **a new `instance_id`**, and the same `host` id (state is on the instance disk). Blocks come back as plain login shells (`not replaying creation options on restore … dropped=[command]`) in their old cwd. Scrollback is gone. This is the same as a host server restart (P1) |
| In-VM `rex server stop` (run from inside the VM) | The workload exits, **the VM keeps running, and nothing restarts the server** (smolvm's CLI has no restart policy). `smolvm machine exec -d -u agent -w /workspace -- rex server run …` brings it back in **83 ms** with the session restored. But a server started that way is killed on the next VM stop (`clean_shutdown=false`; the layout still restored). So prefer a stop and start, which relaunches it as the workload |
| `rex -S <vm-sock> server stop` **from the host** | Does nothing to the VM. It is a local pidfile operation, and it only tried to read `~/Library/Application Support/rex/servers/<hash>/runtime.json`. Stop a remote server with `rex -S … api call server.stop` |

### 6. Isolation (`isolation.sh`)

A throwaway HTTP server on host `127.0.0.1:<random>` stood in for any host service. The probes ran as `agent` in the guest. `000` = no connection.

| Egress flags | host 127.0.0.1 | host.docker.internal | gateway 100.96.0.1 | example.com | api.anthropic.com |
|---|---|---|---|---|---|
| `--outbound-localhost-only` | 000 | 000 | not probed | 000 | 000 |
| `--allow-host api.anthropic.com` (the agent's real policy) | 000 | 000 | 000 | 000 | **404** (reached) |
| no flag, **this** pack | 000 | 000 | 000 | 000 | 000 |

- **The pack carries the build VM's egress policy.** The manifest has `"network": true, "allowed_cidrs": ["127.0.0.0/8","::1/128"]`, because the last build layer ran with `--outbound-localhost-only`. So this template is closed by default, unlike P5's open one, and `--allow-host` on create replaces the policy. This partly answers P5's open question about network-less instances.
- **The host Rex server listens only on its Unix socket.** pid 40606: `--listen unix://…/server.sock`, no TCP. No host path is mounted except `/workspace`. In the guest, `rex -S "unix:///Users/…/server.sock"` gets "no Rex server", and `rex -S 127.0.0.1:7297` gets "connection refused". The in-VM `rex hosts list` is empty, Tailscale is off (`tailscale: disabled`), and `machine egress-events` shows **no network attempts by Rex at all**.
- **The real exposure is the other direction.** With the default variant, `agent` owns its server, so anything in the VM (Claude included) can drive it:
  - type into every tab of the session (the same VM and user, so no escalation);
  - drive **clients attached to it**. That means `rex open URL|FILE` (opens a URL, or downloads a file and opens it in its default app, on the Mac; `BROWSER=rex-open` is the default in every tab), and `rex -C <app> do client.*`. The Mac app offers actions such as `client.setting.terminal.shell.command` ("Sets the command a new local terminal runs"), `client.host.connect` and `client.host.forward_port`.

  If Rex.app runs actions asked for by a remote server, an agent-owned server is a way out of the VM. Not tested: it needs the app attached (see "Try it in Rex.app").
- **SSH agent:** each tab's `SSH_AUTH_SOCK` is a Rex-managed socket. Per the docs, it leads to your Mac's agent only while someone runs `rex forward ssh-agent` (client-initiated).
- **Hardened variant (`ROOT_SERVER=1`), tested:** the server runs as guest root, and root's login shell is `agent-login`, which `setpriv`s to `agent`, sets `REX_AUTOSTART=0`, and `cd`s to `/workspace`. `-e REX_BROWSER=off` is also set. Results:
  ```
  cfc2b6  [os=Linux user=agent pwd=/workspace shell=/bin/bash term=xterm-rex]     # all 5 tabs: agent, /workspace (/tmp kept)
  $ rex -S unix:///root/.local/state/rex/run/server.sock ls → dial unix …: connect: permission denied
  $ ls /root → Permission denied ;  $ ls $SSH_AUTH_SOCK → Permission denied
  $ rex ls / rex open https://example.com → no Rex server … REX_AUTOSTART=0 turns autostart off
  BROWSER=unset ; anthropic=404 (with --allow-host api.anthropic.com)
  ```
  OSC 7501 still works (`{"state":"idle","app":"claude-code",…}`). After a VM stop and start, all 5 restored blocks are `agent`, in their old cwds, with `clean_shutdown=true`. `rex window new … -- claude --version` → `2.1.351 (Claude Code)`, run as `agent` through the wrapper. Without the `REX_AUTOSTART=0` fix, a bare `rex ls` in a tab silently started a second, empty server owned by `agent`.

### 7. What launches the server

The machine's **workload** (`machine create … -- rex server run --log-format text`) starts on every `machine start`, after `--init` on the first start. smolvm stops it with SIGTERM (clean save, default 10 s timeout). `machine exec` processes share its PID namespace (`ps` shows `rex server run` as pid 2 next to exec'd commands), and exec'd commands as `agent` can use the server in the default variant. The hooks socket (`--mount-socket`) and `agentyard-guest` are unaffected. A plain `nohup rex server run &` from a non-tty exec also survives the exec, but the workload is the right launcher.

## Answers (PLAN §10 P8 checks, and the 8 questions)

1. **Linux arm64 Rex in the template:** yes. Download `rex_1.0.1_arm64.deb` from `pkgs.superlogical.com/rex/apt/pool/…` (pin its sha256 from `Packages`), then `dpkg -i`. All its dependencies are already in trixie-slim. The cost is **+18 MB packed (321 vs 303 MB), +48 MB on disk, and 5 s to layer.** It is the same version and commit as the host, 1.0.1 (`fd6318a`). The docs say the app and the server needn't match ("either one can be newer"), and a pair too far apart is refused with "update the server/client". Pin the template to the host's version anyway and put it in the template hash.
2. **Host → in-VM server:** use smolvm **`--expose-socket <guest sock>:<host path>`** (create-only). It adds about 1.5 ms over a host server (an 18.5 ms CLI round trip vs 17.0). `-p` port forwarding also works, but only with Rex's `--allow-anonymous`, which gives every local process full access, so don't use it.
3. **Auth or pairing:** **none** for the Unix socket. The smolvm bridge reaches the guest server as uid 0, and a Rex personal server admits uid 0 over `peer_credentials`. No login, Tailscale, pairing or Rex identity change was needed, and nothing was written to your Rex home. What Rex.app needs to attach is untested (below).
4. **Through the connection:** session create, `window new`, the one-write bracketed paste, `capture`, `rex events --json` and OSC 7501 all work unchanged. **Event semantics match the host server:** a close fires `window_closed` + `block_closed` with no `child_exited`; an exit or a kill fires `child_exited` first. One improvement: `process`/`process_changed` now show the real guest program and cwd.
5. **A plain block or tab is Linux, `agent`, in `/workspace`:** **yes.** That covers `rex new` from the Mac, `window new` with no command, a split, a command, and restored blocks. Rex has no server-side default cwd or shell (`rex config`/`init.lua` has none): the shell is the passwd shell, and the cwd falls back to `$HOME` when the requested one isn't in the VM. One line in `/etc/profile.d` (or the hardened wrapper) maps that fallback to `/workspace`.
6. **VM stop and start:** the session, window and block IDs survive; `instance_id` changes; the blocks return as plain shells (the command isn't replayed) and scrollback is lost, as on a host restart. The host's event stream ends with "server went away" and **no `child_exited`**. **In-VM server restart:** the same restore. Nothing restarts the server by itself, so the daemon restarts it with `machine stop`+`start` (preferred) or `exec -d` (83 ms, but unclean on the next stop). Recreating the instance loses the layout, because Rex state lives on the instance disk.
7. **Isolation:** the in-VM server can't reach the host's Rex server. The host server is Unix-only and not mounted, the VM's egress allowlist blocks host loopback and the gateway, and Rex makes no network calls. **But an agent-owned in-VM server can drive whatever app attaches to it** (`rex open`, and possibly `rex -C <app> do client.*`). The hardened variant (server as root, tabs dropped to `agent`, `REX_BROWSER=off`, `REX_AUTOSTART=0`) leaves the agent no way to reach the server, and it was tested to keep everything else working.
8. **Launch:** as the machine's workload (`create … -- rex server run`), next to `machine exec`'d processes, with the same PID namespace and a clean SIGTERM save on stop.

**Done-when status:** the CLI half is met: a tab opened with no command reports Linux and `/workspace`, and delivery, badges, close-is-stop and the restart signals behave as in Phase 2. **Not yet shown:** a person opening a tab in Rex.app attached to the VM, and the real `agentyard open` wiring.

## Proposed plan changes

1. **§5 "Tabs run in the VM": P8 is confirmed, so drop the fallback to a footnote.** Spell out the mechanism:
   - The template has the Rex .deb at the host's version (sha-pinned; Rex version in the template hash).
   - The workload is `rex server run --log-format text`, as guest **root**, with root's login shell = a `setpriv` wrapper to `agent` that `cd`s to `/workspace` and sets `REX_AUTOSTART=0`, plus `-e REX_BROWSER=off`.
   - The socket goes to the host with `--expose-socket /root/.local/state/rex/run/server.sock:~/.agentyard/rex/<project>.sock`.
   - The daemon talks to it with `rex -S unix://~/.agentyard/rex/<project>.sock --autostart=false`.
2. **§5 principle "Agents never get the Rex socket":** widen it to **"…not even their own VM's"**, because a Rex server can drive the clients attached to it (`rex open`, client actions). The hardened variant enforces this. `exec` must always pass `-u agent`, because the create user becomes root.
3. **§2.1 step 3 runtime flags:** add `--expose-socket …` (create-only), the workload command, `-e TZ=<host tz>`, `-e REX_BROWSER=off`, and `-u root` for the workload (exec still `-u agent`). `COLORTERM` and `TERM` now come from Rex (`truecolor`, `xterm-rex`), so `-e COLORTERM` is no longer needed.
4. **§2.1 step 5 (Rex):** the session lives on the VM's server: `rex -S <vm> new <project> --window shell`, then `rex -S <vm> window new agent -- claude --model … --permission-mode … [--continue] "<envelope>"`. **There is no `smolvm machine exec` in the command any more.** The agent runs as a plain child of the in-VM Rex.
5. **§2.1 recovery and the Rex driver:**
   - **VM stop:** the VM's server goes away. Expect stream end + "server went away" and no `child_exited`, then confirm with `smolvm machine status` before marking the agent `stopped`. The "exec dies under a live VM" case no longer exists.
   - **Server restart:** detect it by a changed `instance_id` per VM server (the driver already does this), then relaunch `claude --continue` in the restored block's place.
   - **Server death with the VM still up:** nothing restarts it, so the daemon runs `machine stop`+`start`.
   - **Subscriptions:** one `rex events` subscription per running VM. Ignore the `client_connected/disconnected` noise each CLI call causes.
6. **§3 state:** Rex now sees the guest's processes (`process.foreground.name` = `claude`, its cwd). Remove "Rex sees only `smolvm-bin`" (P1). `input_mode` may now be meaningful (untested).
7. **§2.1 template / P5:** a pack inherits the build VM's egress policy. Make the last build layer run with `--outbound-localhost-only`, so every template is **closed by default** and an instance missing its egress flags gets no network instead of the open internet.
8. **§8.1 / Rex.app:** each project is a separate Rex **host**, not a session on one host. Say how the user reaches it (see the open question on registering hosts), and that Rex keeps no scrollback across a VM or server restart.

## Open questions

- **Does Rex.app accept a `unix://` remote host, and with no prompt?** `rex hosts add` documents `unix://` endpoints ("works only on a device where the path exists"). The app's "Add Remote Host…" is untested. If the app needs a TCP or SSH address, the anonymous TCP listener is a regression, so prefer finding a Unix or SSH path.
- **Registering one host per project with no user step.** `rex hosts add` writes to your Rex home (synced to other devices, where a `unix://` endpoint is skipped). The docs also say "`rex hosts` today is CLI-only. It doesn't sync to your GUI client". So today agentyard probably can't add hosts to the app for you, which means one "Add Remote Host…" per project. Cross-server blocks (`host` in block creation: "the block appears in this session, and the host's server runs it") could keep sessions on the host server while blocks run in the VM. Untested, because it needs a `hosts.list` record.
- **Does Rex.app run client actions or `rex open` asked for by a remote server?** This decides whether the hardened variant is required or only prudent.
- Terminal-borne paths that no Rex setting closes. They apply to both variants and to today's `exec -it` design: OSC 52 clipboard writes, OSC 7577 resume hints (they need `OSC7577_TOKEN`, which is in the tab's env), and hyperlinks.
- Resume after a server restart: Claude is now a direct child of Rex, so a `resume.trust` rule in root's `init.lua` (or Rex's built-in Claude rule) might bring it back by itself. Untested with real Claude.
- Rex state on the instance disk is lost on recreate (template or resources change). Test `--state-dir /state/rex` on the state mount (root writes are fine for a root server; P5's cross-host locking doesn't matter because only the guest uses it).
- The guest has no `/etc/machine-id`. Rex keys its state by machine ID when a home dir is shared. Harmless here, but note it if the state moves to a mount.
- `smolvm machine monitor`, or a Smolfile restart policy, might restart a dead workload by itself. Not explored.

## Try it in Rex.app (by hand)

These steps add a host to Rex.app. That is a saved setting in the app, and it may sync to your Rex home, so step 7 removes it. Nothing here touches your own Rex server or its sessions.

1. Start two VMs, one per variant, each with a session ready:
   ```sh
   cd spikes/08-rex-in-vm
   ./mkagent-rex.sh sm-p8-ui ../_fixtures/backend                 # server owned by agent
   ROOT_SERVER=1 ./mkagent-rex.sh sm-p8-uir ../_fixtures/backend  # hardened
   ./rx sm-p8-ui new sm-p8 --window shell ; ./rx sm-p8-uir new sm-p8 --window shell
   ```
2. In Rex.app choose **Add Remote Host…** and enter `unix:///Users/prashantgupta/.agentyard-spike/p8/sock/sm-p8-ui.sock`. Note whether it accepts a `unix://` address, and whether it asks for pairing, a login or Tailscale.
3. Open session `sm-p8` on that host, press **new tab** (⌘T), and run `uname -a; id; pwd`. Expect `Linux … aarch64`, `uid=1000(agent)` and `/workspace`. Also split a pane and check the same. Resize the window and check that `stty size` follows.
4. **The isolation check, in a tab on `sm-p8-ui`.** Each command answers one question:
   - `rex client ls`: your app should appear, and its id is what `-C` needs;
   - `rex -C <app-id> actions | grep -c client.setting`: does the app report its actions to this remote server?
   - `rex -C <app-id> do client.version.copy`: is a harmless action from the VM obeyed? Check whether the clipboard now holds Rex version info;
   - `rex open https://example.com`: does your Mac's browser open?
   - `ssh-add -l`: expect "Could not open a connection" unless you forwarded an agent.
5. Repeat step 2 for `sm-p8-uir.sock`, then repeat steps 3 and 4 there. Expect step 3 to be the same, and every `rex` command in step 4 to fail with `REX_AUTOSTART=0 …`, or with permission denied for `-S /root/…`.
6. From the Mac, `./rx sm-p8-ui client ls` shows the app's principal.
7. Clean up: remove both hosts in Rex.app (Settings > Remote Hosts), then
   `smolvm machine delete --name sm-p8-ui -f; smolvm machine delete --name sm-p8-uir -f`.

What to record: the answers to step 2, steps 4 and 5, and anything in the app that differs from a local session (session picker, badges, notifications, scrollback).
