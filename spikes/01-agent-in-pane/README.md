# P1: Agent in a pane — groundwork with stand-in TUIs

Status: **pty/Rex half done with stand-ins** (alpine VM: busybox sh, vim, htop, top). The Claude half is pending: Claude login in VMs and the Claude VM template weren't available yet. Tested 2026-12-17 on macOS arm64, Rex 1.0.1 (server + CLI from the `rex-app` cask, build 2429), smolvm 1.41.4, alpine 3.25.1 guest.

## Question

Does a TUI inside `smolvm machine exec -it`, inside a Rex window, behave well enough for all-day use (pty, colours, resize, paste, Ctrl keys, exit codes)? What does the pane show when the VM stops underneath it? Does Rex bring the agent window back after a Rex restart, and so does agentyard need a pane wrapper (PLAN §5)?

## Setup (repro)

```sh
smolvm machine create --net --name sm-p1-a --image alpine
smolvm machine start --name sm-p1-a
smolvm machine exec --name sm-p1-a -- apk add --no-cache vim htop ncurses bash coreutils

rex new sm-p1 --window shell
rex run -s sm-p1 --label agent --focus=false -- smolvm machine exec -it --name sm-p1-a -- /bin/sh
# drive it headless:
rex send -s sm-p1 -b agent 'echo TERM=$TERM; stty size' && rex send-key -s sm-p1 -b agent enter
rex capture -s sm-p1 -b agent --trim | tail
```

Checks were driven with `rex send`, `rex send-key`, `rex capture [--format=html|vt]`, `rex block call -b agent {size,resize,modes,process,input_mode,program_status}` and `rex events -s sm-p1 --json`. No Rex app client was attached for most of it, so the terminal had no size owner and stayed 80×24 unless resized by API.

## Results

| Check | Result (observed) |
|---|---|
| TERM in guest | `TERM=xterm-256color` (smolvm sets it, even without `-t`). `tput colors` → `256`. `tty` → `/dev/pts/0` |
| Colours | 16-colour, 256-colour (`38;5;208`) and truecolour (`38;2;10;200;30`) plus bold all arrive intact. `capture --format=vt` shows `^[[38;5;1mRED … ^[[38;2;10;200;30mTRUECOLOR … ^[[1mBOLD`; `--format=html` gives inline-styled divs |
| Unicode | `héllo → ✓ 日本語 🚀` typed with `rex send` and echoed back correctly |
| Resize | `rex block call -b agent resize '{"columns":132,"rows":40}'` → `stty size` in the guest says `40 132` straight away. With vim open, resize to 100×30 redraws (ruler moves to column ~82). SIGWINCH goes through `smolvm exec`. Note: `rex resize` is for the split ratio, not the terminal size |
| Full-screen TUIs | vim (alternate screen, mouse SGR, focus events, bracketed paste turned on, as `modes` reports), htop (colours in the HTML capture), busybox top: all render and quit cleanly |
| Large paste (raw) | `rex send < file` into `cat > /tmp/x`: 10 KB, 100 KB and **1 MB** all arrive byte-identical (sha256 matches). The rex CLI returns in 0.03–0.05 s |
| Large paste (paste event) | `rex api call block.event` with `{"type":"paste"}`, 100 KB and 1 MB: identical sha256 |
| Bracketed paste | Guest `printf '\e[?2004h'; cat -v`: a `paste` event arrives as `^[[200~via-paste-1^[[201~`. `rex send` and the terminal `write` method arrive **unbracketed** (they "type"). Without bracketed paste, a paste event's newlines become CR |
| Ctrl-C / Ctrl-D | `rex send-key ctrl+c` kills `cat` in the guest, back to the prompt. `ctrl+d` at an empty guest shell ends it; the block closes (exit 0) |
| Exit status | `rex run --wait -- smolvm machine exec -it … sh -c 'exit 7'` → rex exits `7`. With `--keep-open`, `process.last_exit` = `{"exit_code":9,"error":"exit status 9"}` and `rex wait --json` prints the same. `terminal.child_exited` fires with the code |
| What Rex can see inside | `process` shows only the host side: `child` and `foreground` are `smolvm-bin` (pid of the exec client). Guest processes (vim, claude) are invisible to Rex. `input_mode` is always `{"echo":false,"canonical":false,"signals":false}` (smolvm puts the host pty in raw mode), so it says nothing about the guest |
| VM stopped underneath | `smolvm machine stop --name sm-p1-a` while `top` runs: the exec client exits **1** at once. Without `--keep-open` the block and its window close (`child_exited {"exit_code":1}`, `window_closed`, `block_closed`). With `--keep-open` the pane keeps the last frame plus `WARN failed to reset socket write timeout … (os error 22)` and `Error: io operation failed: connection closed`; modes back to defaults. **`rex send` to that dead pane still exits 0**, so senders must check `process.last_exit` first |
| Guest processes on disconnect | When the exec client dies (Rex server stop), the guest shell **and its background `sleep`** are gone (`ps` in the VM afterwards shows only init). The VM itself stays `running` |
| OSC from guest | `printf '\e]7501;state=blocked:kind=permission:app=claude-code:msg=…\e\\'` in the guest → `program_status` record on the Rex block (owner `smolvm-bin`) and a `terminal.program_status_changed` event. So OSC 7501 (status) passes through `exec -it` |

### Rex server restart (default server; **I stopped and restarted the user's Rex server once**)

Before: session `sm-p1` with blocks `shell` (login shell), `agent` (`smolvm machine exec -it --name sm-p1-a -- /bin/sh`, with `sleep 100000 &` started in it) and `hostsh` (`/bin/zsh -f`). `program_resume_records` was `{"records":[]}` for both.

```text
$ rex server stop        → Rex server stopped.
$ smolvm machine status --name sm-p1-a → running            (VM survives)
$ rex server start; rex block ls -s sm-p1
1  47d76d  shell   2  12db3a  agent   3  a50f6a  hostsh      (layout, IDs and labels restored)
$ rex capture -s sm-p1 -b agent --trim
Last login: Thu Dec 17 16:55:03 on ttys008
prashantgupta@… ~/D/C/p/agentyard>                          (a fresh fish login shell, child=login fg=fish)
$ rex capture -s sm-p1 -b agent | grep -c marker-before-restart
0                                                          (scrollback not kept across a server restart)
$ smolvm machine exec --name sm-p1-a -- ps                 (guest shell + sleep are gone)
```

So with no rule, every block comes back as **a plain shell in its old cwd**; the VM-exec command is **not** re-run, and the program inside the guest died with the exec client.

Why (docs, [session-restore](https://www.superlogical.com/rex/docs/features/session-restore.md), [resume-rules](https://www.superlogical.com/rex/docs/customize/resume-rules.md)): Rex resumes a program only if it reports itself with OSC 7577, or if a `detect` rule in `init.lua` matches its command line. Rex's Claude resume depends on the hook `rex skill setup` installs and **refuses programs that run "under another program that isn't a shell, such as a sandbox"**. So Rex's built-in Claude resume will never cover Claude inside a VM.

**Detect-rule test** (on a separate, throwaway Rex server so the user's config stayed untouched):

```lua
-- spikes scratch init.lua, server: rex server run --listen unix://…/rx.sock --state-dir … --config …
rex.set("resume.trust.smvm", {
  command = { "smolvm-bin", "machine", "exec", "-it", "--name", "sm-p1-a", "--", "/bin/sh" },
  run     = { "smolvm", "machine", "exec", "-it", "--name", "sm-p1-a", "--", "/bin/sh" },
  detect  = true,
})
```

```text
program_resume_records → {"source":"detected","trusted":true,"rule":"smvm","command":["smolvm","machine","exec","-it","--name","sm-p1-a","--","/bin/sh"]}
(server stop + run again)
server log: terminal: resuming saved program program=smolvm rule=smvm shell=fish job=true
in the block: echo now=$$ before=$(cat /tmp/iso-before-pid) → now=13 before=12
```

With a detect rule, Rex **re-runs the exec after a restart**, as a job of the user's shell, attaching a *new* guest process to the still-running VM. `command` must name `smolvm-bin` (the process Rex sees, argv0 `/opt/homebrew/bin/../Cellar/smolvm/1.41.4/bin/../libexec/smolvm-bin`) and `run` gives the real command line. `run` takes fixed words only, so it is one rule per agent.

## Answers (PLAN §10 P1 checks)

- **pty, resize, colours, paste, scrolling:** good. Colours (truecolour), unicode, resize/SIGWINCH, 1 MB pastes, bracketed paste, Ctrl-C/Ctrl-D and exit codes all pass through `smolvm machine exec -it` unchanged. Scrollback is Rex's (64 MiB, `rex capture`). GUI scrolling wasn't checked by hand. Verdict: **no pty problem found that would need a wrapper or another way into the VM.**
- **`claude "<prompt>"` / `claude --resume <id> "<prompt>"`:** pending: needs the Claude template and in-VM auth. What to check once they exist: (1) the first prompt is taken and the session stays interactive; (2) Claude turns on bracketed paste and focus reporting (`rex block call modes`); (3) the title it sets (`terminal.title_changed`); (4) `--resume` and `--continue` from the state dir; (5) a real hour-long coding session, the "feels like host" bar.
- **Rex resume after a restart:** Rex brings back the **window/block and its label**, but as a plain host shell, and the guest Claude has died. Rex's built-in Claude resume can't apply (wrapped program, and its hook isn't installed in VMs). A per-agent `detect` rule *does* make Rex re-run the exec.
- **What the pane shows when the VM stops:** the exec exits 1 right away; the pane closes (or, with `--keep-open`, keeps the last frame and `Error: io operation failed: connection closed`). Events: `child_exited {"exit_code":1}` then `block_closed`/`window_closed`.

## Proposed plan changes

1. **§5 "No pane wrapper by default" holds.** pty quality doesn't need one, and a restart can be handled without one. After a Rex restart, agentyardd reconciles: for each project session with an `agent` block whose foreground isn't `smolvm-bin` (`rex block call process`), close it and `rex run` the agent again with `claude --continue` (or `--resume <last id>` from the hook log). The conversation survives in the state dir; only the in-flight turn is lost. Option for later: agentyard writes generated per-agent `detect` rules into a file the user's `init.lua` `require`s, so Rex re-runs the exec on its own. That still re-runs a fixed command line, so it would have to be `… -- claude --continue …`.
2. **§2.1 step 5 / §2:** `rex run --label agent` labels the **block**; the window gets `Window <id>`. Use `rex window new -s <proj> agent -- smolvm machine exec -it …` (window label) and also set the block label. Labels aren't unique (two `agent` blocks can coexist, and a block and a window can share a label: `rex focus shell` was ambiguous), so the driver should keep and use full block IDs.
3. **§2 lifecycle:** add the fact that **an agent's Claude dies whenever its exec client dies** (Rex server stop/restart, the pane closed, the VM stopped). The VM keeps running. "Never stop a running agent" therefore also means agentyard must restart it after a Rex restart (point 1).
4. **§5 Rex driver:** the autostarted Rex server runs with `exit-empty: true` and quits when it has no sessions. agentyardd should expect that (or `rex server start` a persistent one) instead of assuming the server is always up.
5. **§3 state:** Rex sees only `smolvm-bin` as the foreground process, so Rex's process-based agent detection and `input_mode` can't work for VM agents. This supports "state comes from our hooks".

## Open questions

- Real Claude: everything in the second bullet of Answers.
- GUI-side scrolling and selection, and Rex.app's size ownership: with Rex.app attached, `resize` from the CLI only applies when the caller owns the block. Not exercised.
- `smolvm machine exec` prints its own `WARN …` log line into the pane on disconnect; maybe there is a quieter flag.
- Does a detect rule survive smolvm upgrades? argv0 contains the Cellar version path, and the rule matches by name `smolvm-bin`, which worked here.

---

# Part 2 (real Claude)

Status: **done.** Real, logged-in Claude Code **2.1.351** (`--model haiku`) in a `smolvm machine exec -it` inside Rex 1.0.1 windows, 2026-12-17. A short real coding exchange (add `Sub` + a table-driven test, `go test ./...` green) worked with no friction in the pane itself. The friction is all around it: first-run dialogs, env not passed through, and lifecycle events the hooks don't see.

## Setup (repro)

```sh
cd spikes
cp -R _fixtures/backend 01-agent-in-pane/ws-backend          # + a tiny main.go/go.mod for a real coding task
# hooks (from 02's copy of P3): hostd on the host, relay mounted read-only, settings rendered before Claude starts
02-typing-into-agent/hooks/bin/hostd -log ~/.agentyard-spike/p2/events.jsonl sm-p1-a sm-p2-a &
mkdir -p ~/.agentyard-spike/state/sm-p1-a/claude
cp 02-typing-into-agent/hooks/claude-hooks.settings.json ~/.agentyard-spike/state/sm-p1-a/claude/settings.json
cd 05-templates-state
WITH_CLAUDE_TOKEN=1 ./mkagent.sh sm-p1-a ../01-agent-in-pane/ws-backend \
  -v "$PWD/../02-typing-into-agent/hooks/bin/linux-arm64:/opt/agentyard:ro" \
  --allow-host api.anthropic.com --allow-host claude.ai --allow-host platform.claude.com --allow-host claude.com

rex new sm-p1 --window shell
rex window new -s sm-p1 agent --focus=false --keep-open -- \
  smolvm machine exec -it --name sm-p1-a -e COLORTERM=truecolor -e TZ=Asia/Kolkata -- claude --model haiku
rex block call -s sm-p1 -b <block> resize '{"columns":120,"rows":40}'   # no Rex.app owns the size, so set it
```

Driven with `rex send`, `rex send-key`, `rex block call {write,format,modes,size,process,program_status,title}`, `rex events --json`. The Rex-restart test ran on a **throwaway server** (`rex server run --listen unix://<scratch>/rx.sock --state-dir … --config <scratch>/init.lua`, CLI via `rex -S unix://…`); the default server was never stopped.

## Results

| Check | Observed |
|---|---|
| First start in a fresh state dir | **Three dialogs before the prompt**: theme picker, "Security notes / Press Enter", then the **trust dialog for `/workspace`, with `❯ No, exit` preselected** (Enter there exits Claude). No hook fires before trust is accepted. Pre-seeding `$CLAUDE_CONFIG_DIR/.claude.json` from the host with `{"hasCompletedOnboarding":true,"lastOnboardingVersion":"2.1.351","projects":{"/workspace":{"hasTrustDialogAccepted":true}}}` skips all three (verified on `sm-p2-a`) |
| Default permission mode | `⏵⏵ auto mode on` (the classifier) is the default in this build. `--permission-mode default` gives `⏸ manual mode on` and real permission dialogs |
| Renderer | **Fullscreen TUI by default**: alternate screen, mouse tracking (`mouse_event_any`, SGR), `focus_event`, `bracketed_paste`, `report_color_scheme` all set (`rex block call modes`). Title `Claude Code` (OSC 0/2). If a fullscreen start didn't finish last time (exec killed by a VM stop / Rex stop), the next start falls back to the **classic renderer** (primary screen, scrollback) and says so: "Claude Code's fullscreen renderer didn't finish starting last time … /tui classic". `/tui fullscreen` switches back. `CLAUDE_CODE_DISABLE_ALTERNATE_SCREEN` exists in the binary (untested) |
| Colours | Without help, 256-colour only (`38;5;…`): the guest gets `TERM=xterm-256color` but **no `COLORTERM`**. With `-e COLORTERM=truecolor` on the exec: truecolour (`38;2;…`), same as on the host |
| Timezone | Guest is UTC ("done 12:11 PM" at 17:41 IST). `-e TZ=Asia/Kolkata` on the exec fixes it. agentyard should pass the host's `TZ`/`COLORTERM` (and maybe `LANG`) on every exec |
| Resize while drawing | 4 resizes (100×30 → 140×45 → 90×25 → 120×40) while a 150-line answer streamed: final screen clean, no artefacts. Claude redraws on each SIGWINCH |
| Scrolling a long answer | Fullscreen mode keeps history **inside Claude**, not in Rex: `rex capture` returns only the 40 visible rows. PageUp scrolls (sticky prompt header, "Jump to bottom (ctrl+end)"); `block.event {"type":"wheel"}` was accepted. In classic mode Rex has the scrollback (236 lines captured). GUI wheel scrolling in Rex.app not checked by hand |
| Paste | Bracketed paste on; pastes over 3 lines or about 1000 chars become a `[Pasted text #N +k lines]` chip, details in P2 part 2 |
| `/` menu | Opens **above** the box in fullscreen, **below** it in classic. Esc closes the menu but leaves `/` typed; Esc-Esc with text clears the box; **Esc-Esc on an empty box opens the Rewind dialog** ("Enter to continue") |
| Ctrl-C | First Ctrl-C clears typed input and arms "ctrl+c again to exit"; a second one within ~2 s **exits Claude** (and the window closes without `--keep-open`). Never send Ctrl-C to an agent |
| `claude "<prompt>"` | `claude --model haiku "reply with the word ack-fresh"`: `SessionStart(source=startup)` 18:08:43.739 → `UserPromptSubmit` (+35 ms, prompt verbatim) → `Stop` "ack-fresh" (+1.0 s), then an idle interactive prompt; the process stays up |
| Session id | `SessionStart` hook input has `session_id` and `transcript_path` (`/state/claude/projects/-workspace/<id>.jsonl`, 200 KB after one short exchange). Also visible on the host at `~/.agentyard-spike/state/<agent>/claude/projects/-workspace/` |
| `--resume <id> "<prompt>"` | "What function did you add in the previous turn?" → `Sub`. History restored |
| `--continue` | Restores the last conversation. Claude was at its prompt about 0.3 s after `rex window new` |
| VM stopped under a working Claude | `smolvm machine stop` mid-turn: exec exits **1** at once; with `--keep-open` the pane keeps the last frame with smolvm's `WARN failed to reset socket write timeout …` and `Error: io operation failed: connection closed` drawn **over Claude's UI** (screen stays `alternate`). **No `Stop`/`SessionEnd` hook**: hook state stays `working` forever |
| …and `--continue` after it | `machine start` 0.19 s, then `--continue`: conversation back, including the interrupted prompt; the partial answer and the in-flight tool call are gone. Total about 4 s to a usable prompt |
| Rex restart, detect rule (throwaway server) | Rule `resume.trust.smp1` with `command = {"smolvm-bin","machine","exec","-it","--name","sm-p1-a","--","claude","--model","haiku","--continue"}` (and the same `run` with `smolvm`). `program_resume_records` showed it trusted. `rex server stop` → guest `claude` gone (no hook fired). Server start → server log `resuming saved program … rule=smp1`, `SessionStart(source=resume)` **0.3 s after start**. "What was the codeword?" → `PELICAN-42` (said before the restart) |
| Rex restart, no rule (agentyardd reconcile) | After start the block's foreground is `fish` (plain shell). Close it and `rex window new … claude --continue`: prompt back about 0.3 s later, conversation intact |
| Two `--continue` on one VM | Not tested on purpose. Nothing stops a second exec from continuing the same conversation; agentyard must make sure one agent = one live Claude |

## Answers (PLAN §10 P1)

- **pty, resize, colours, paste, scrolling:** good with two env fixes (`COLORTERM`, `TZ`). Resize during streaming is clean. Scrolling works, but in fullscreen mode history lives inside Claude, so **`rex capture` can't read past the visible screen** (matters for any screen-based check: use hooks). Verdict: **no wrapper needed for the pty.**
- **`claude "<prompt>"` / `--resume <id> "<prompt>"` / `--continue`:** all interactive, first prompt submitted, history restored. The session id comes from the `SessionStart` hook (or the newest `projects/-workspace/*.jsonl`).
- **Rex restart:** both ways work and are fast (≤ 0.5 s to a resumed prompt): a per-agent detect rule makes Rex re-run `… claude --continue` by itself; without it, agentyardd closes the shell block and relaunches. Only the in-flight turn is lost.
- **VM stopped underneath:** exec exits 1, pane shows smolvm's error over the last frame, **no hook fires**. `--continue` after `machine start` restores everything but the in-flight turn.
- **Done-when (feels like host Claude):** yes for the pane. The friction vs host Claude is: (1) first-run dialogs (fix: pre-seed `.claude.json`), (2) colour/timezone (fix: pass env), (3) `auto mode` default vs whatever the user has on the host, (4) after any hard kill the next start is in the classic renderer once.

## Proposed plan changes

1. **§2.1 step 4 (render config):** besides `settings.json` (hooks), render `.claude.json` with `hasCompletedOnboarding`, `lastOnboardingVersion` and `projects["/workspace"].hasTrustDialogAccepted=true` before the first start, so an agent never sits on the trust dialog (where `No, exit` is preselected and no hook fires). Consider copying the user's `theme` and `editorMode` from the host config (read-only, no secrets).
2. **§5 launch command:** `smolvm machine exec -it --name <vm> -e COLORTERM=truecolor -e TZ=<host TZ> [-e LANG] -- claude …`. Add `--permission-mode` from the agent spec explicitly; don't rely on the build's default (`auto` here).
3. **§2 lifecycle / §3 state:** a VM stop, a Rex stop, or the exec dying fires **no** Claude hook. The broker must treat `terminal.child_exited` on the agent block (and `smolvm machine status`) as `stopped`, or the state stays `working`/`idle` forever.
4. **§5 restart:** keep "agentyardd reconciles" as the default (works with no Rex config). Generated per-agent detect rules are a nice-to-have: same speed, but one rule per agent and a fixed command line.
5. **§5 "no pane wrapper":** confirmed with real Claude.

## Open questions

- Hand-checked GUI feel in Rex.app (wheel scroll, selection/copy in fullscreen mode, mouse clicks) wasn't exercised; everything here was via the API with no app client owning the size.
- Does the classic-renderer fallback after a hard kill need handling (e.g. clear `fullscreenBootPending` in `.claude.json` before relaunch)? Harmless, but the UI differs between starts, and the input-box parser must handle both (P2's does).
- Longer sessions (an hour of real work, auto-compaction) not run; the token budget was spent on P2's stress test.
