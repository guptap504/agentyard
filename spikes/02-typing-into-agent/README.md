# P2: Typing into an agent — Rex automation reference + first `deliver.sh`

Status: **Rex surface mapped; `deliver.sh` draft works against a stand-in agent (100 scripted sends: 41 delivered intact, 59 correctly held, 0 corrupted, 0 into a dialog).** Real Claude is pending (no VM login or template yet). Tested 2026-12-17: Rex 1.0.1 (CLI + server from the `rex-app` cask build 2429, API revision 31), smolvm 1.41.4, alpine guest.

Files:
- `deliver.sh`: the delivery script (PLAN §3 guards, as far as Rex 1.0.1 allows)
- `standin-agent.sh`: a raw-mode bash mini-TUI standing in for Claude's prompt (bracketed paste, `> ` input line, hook-like state file, fake permission dialog)
- `stress.sh N`: N scripted sends across states, then checks the stand-in's inbox

## Question

Can a program safely put a message into a running agent prompt, and know when it's safe to? What exactly does Rex expose for sending, for reading the input box, for "human active", and for mirroring agent state as badges?

## Setup (repro)

```sh
smolvm machine create --net --name sm-p2-a --image alpine && smolvm machine start --name sm-p2-a
smolvm machine exec --name sm-p2-a -- apk add --no-cache bash coreutils
smolvm machine cp --mode 755 spikes/02-typing-into-agent/standin-agent.sh sm-p2-a:/usr/local/bin/standin-agent
rex new sm-p2 --window shell
rex run -s sm-p2 --label agent --focus=false -- smolvm machine exec -it -e WORK_SECS=1 --name sm-p2-a -- /usr/local/bin/standin-agent

export SM_STATE_CMD='smolvm machine exec --name sm-p2-a -- cat /tmp/agent.state' SM_VM=sm-p2-a
spikes/02-typing-into-agent/deliver.sh -s sm-p2 -f frontend -t t-81 'Please add cursor pagination to /users'
spikes/02-typing-into-agent/stress.sh 100
```

Help text was dumped with `rex help <cmd>`, `rex api list`, `rex api describe <method>`, `rex block inspect -b <block> --json`, `rex actions`. Concepts came from the online docs (`https://www.superlogical.com/rex/docs/llms.txt`, pages + `.md`). **Those docs describe a newer Rex than 1.0.1.** Differences that matter are flagged below.

---

## Part A: Rex automation reference (for the delivery driver)

Legend: **[obs]** = I ran it and saw it; **[help]** = from 1.0.1's own help/`api describe`; **[docs]** = from the website, which is newer than 1.0.1.

### Creating things

| Command | Semantics |
|---|---|
| `rex new [LABEL] [--window WLABEL] [-c DIR] [--keep-open] [--env N=V] [--json] [-- CMD…]` | Session with one window/terminal; prints session ID. CMD runs through the login shell's env (not rc files); `--shell=none` execs directly. [help][obs] |
| `rex run -s S [--label L] [--split DIR --ratio PCT -b ANCHOR] [--focus=false] [--keep-open] [--wait] [--json] -- CMD…` | New **block**, by default in a **new window**. `--label` labels the *block*; the window gets `Window <id>`. `--wait` returns the child's exit status. [obs] |
| `rex window new -s S LABEL [--focus=false] -- CMD…` | Labelled window. Use this for the `agent` window. [help] |
| Labels | Not unique: two blocks named `agent` → `block target "agent" is ambiguous`; block `shell` + window `shell` makes `rex focus shell` ambiguous. **Resolve once, then use full IDs.** `rex block close A B` fails as a whole if any target is missing. [obs] |
| Quick-failure keep | Rex keeps a pane open after a quick failure; a kept pane "runs nothing and accepts no input". [help] |

### Sending input

| Mechanism | What arrives | Notes |
|---|---|---|
| `rex send [-s S] [-b B] [TEXT]` (stdin if no TEXT) | Bytes **typed**, exactly as given; no newline added; LF stays LF, CR stays CR; **never bracketed**, even when the program enabled bracketed paste | 1 MB in 0.05 s, byte-exact. No size limit hit. [obs] |
| `rex send --submit` | **Does not exist in 1.0.1** (`Error: unknown flag: --submit`). Docs: "pastes TEXT and then presses Enter as a single piece of input, so nothing else can get between them", drops one trailing newline | PLAN §3 assumes it; needs a Rex upgrade. [obs][docs] |
| `rex send-key [-b B] KEY…` | Key presses in binding syntax (`enter`, `ctrl+c`, `shift+left`); `enter` arrives as CR (`^M`). US layout for printable keys | [obs][help] |
| API `block.event` `{type:"paste", payload:{text}}` | Wrapped in `ESC[200~ … ESC[201~` **if** the program turned on mode 2004; otherwise each newline becomes CR (which submits line by line) | 1 MB byte-exact. `rex api call block.event @file.json` (or `-`). [obs] |
| API `block.event` `{type:"key", payload:{key:"enter"}}` | Key press | Works from Lua `rex.call`. Paste + key = **two calls; other input can land between** (docs). Ordered on one connection. [obs][docs] |
| API `block.event` `{type:"focus", payload:{action:"in"|"out"}}` | Focus-in/out report to the program | [help] |
| terminal method `write` `{data}` (`rex block call -b B write '{"data":"…"}'`) | Bytes typed as one queued write; escape sequences allowed | **One write = one input, so `ESC[200~ text ESC[201~ \r` in one `write` is an atomic paste+Enter on 1.0.1.** This is what `deliver.sh` uses. [obs] |
| terminal method `input` `{parts:[{paste},{key:"enter"}]}` | Docs: one write, works with or without bracketed paste | **Not in 1.0.1** (`block … has no method "input"`). [obs][docs] |
| `rex do -s S -e '<lua>'` | Lua 5.1 against the server; `rex.call(method,args)` works. `rex.block(...)` handles from the docs are **not in 1.0.1** (`attempt to call a non-function object`) | [obs] |

### Reading the screen

| Mechanism | Notes |
|---|---|
| `rex capture [-b B] [--format text|html|vt] [--trim] [--unwrap]` | Screen + scrollback (about 64 MiB). html = inline-styled divs; vt = escape sequences. [obs] |
| method `format` `{format, trim, unwrap, area:{from:{tag:"active",x:0,y:0}}, extra_cursor, extra_modes, …}` | `extra_cursor:true` (vt) ends the output with `CSI row;col H`, the cursor position **relative to the screen**. The `active` area's text held **more lines than the screen** (150 lines for a 24-row screen), so take the last `rows` lines (`size`) and index by row. That gives "the line the cursor is on". [obs] |
| method `modes` | `screen` (`primary`/`alternate`) and every mode with `set`/`default` (`bracketed_paste`, `focus_event`, mouse modes…). [obs] |
| method `size` | columns/rows/cell px, `owner` client, last size each client asked for. [obs] |
| method `process` | `last_exit` (null while running), `child`, `foreground`. **For a VM block it only ever shows `smolvm-bin`.** [obs] |
| method `input_mode` | `{echo,canonical,signals}` of the host pty: **always raw for a VM block**, so useless there. [obs] |
| method `title`, events `title_changed` | Window title (OSC 0/2). Untested with Claude. [help] |

### Waiting and events

- `rex wait TARGET [--for D] [--json]`: for a terminal, waits for the child's exit and returns its status (`{"exit_code":9,"error":"exit status 9"}` → rc 9). [obs]
- `rex events [-s S | --all] --json`: one JSON object per line. Session events come wrapped in `session_event`, terminal events in `session_event → block_event` (`creator_name`, `name`, `payload`). [obs]
- **Event types seen [obs]:** `client_connected/client_disconnected` (every CLI call is a client, so filter `info.kind`), `client_joined/client_left/client_changed` (`--all`), `session_created` (Rex.app made an `Onboarding` session on launch), `block_created`, `block_closed`, `block_owner_changed` (`reason` `create`/`disconnect`/`request`), `window_created`, `window_closed`, `active_window_changed`, `session_view_changed`; block events `process_changed`, `child_exited`, `program_status_changed`.
- Documented but not seen: `terminal.bell`, `title_changed`, `size_changed`, `desktop_notification` (OSC 9/777), `progress_report` (OSC 9;4), `program_status_removed`, `program_resume_changed`, `clipboard_written`, `selection_copied`, `url_clicked`, `pwd_changed`, `ports_changed`. [docs/help]
- **There is no keystroke/input event and no per-client focus event.** `rex send`/`send-key`/`write` produced no event at all. Nothing in `api list`, block `api.events` or the events reference covers typing. [obs+help]

### Focus / clients (what "human active" can be built from)

- `rex focus -s S <block>` → `active_window_changed` + `session_view_changed` (no block-level focus event). [obs]
- `session.view` → `active_window_id` plus each window's `focused_block_id`. **Focus is per session, not per client**; nothing says which client looks at it, or whether Rex.app is frontmost. [obs]
- `session.list_clients` / `rex client ls`: Rex.app shows up as `info.kind:"app"`, `name:"Rex"`, with a device label, and it attaches to sessions (it was listed in `sm-p1` and `sm-p2`). [obs]
- Block `owner` (`rex block ls` OWNER column, `size.owner`): Rex.app took ownership of the active block of `sm-p1` on launch (`block_owner_changed reason:request`), but ownership **didn't follow** `rex focus` to another window within 2 s. So it's "the client whose size applies", not a live focus signal. [obs]
- Driving Rex.app (`rex -C <app> do session.select …`) → `Rex.app is not accepting actions. Turn on Remote Control in its Settings under General.` I didn't change that setting, so per-client view state is still unknown. [obs]

### Status / badges from outside

- **No API sets program status.** Status comes only from **OSC 7501 written by a program into the terminal's output** ([spec](https://www.superlogical.com/rex/docs/build/program-status.md): `ESC]7501;state=idle|working|done|blocked|error|clear[:kind=permission|question|auth][:id=a/b][:app=..][:msg=<b64>][:title=<b64>]ESC\`). Records are read with method `program_status`; changes fire `terminal.program_status_changed`. Rex.app turns them into tab spinners/symbols, a session-picker indicator, an "Activity" view, optional system notifications, sounds and a Dock badge (Mac settings `client.setting.notifications.activity.*`). [docs][help]
- **[obs] It works through the VM:** `printf '\e]7501;state=blocked:kind=permission:app=claude-code:msg=…\e\\'` in the guest → a record on the block (owner `smolvm-bin`).
- **[obs] An outside program can set it:** `smolvm machine exec --name VM -- sh -c "printf '\033]7501;…' > /dev/pts/0"` (writing to the agent's **guest pty** from a separate, non-tty exec) → the record changed to `working` and `program_status_changed` fired. So the host broker can mirror hook state into Rex badges with no wrapper and no Rex socket in the VM. It only needs the agent's guest pty path. `deliver.sh` uses a child record `id=agentyard`, so it never clobbers the root (Claude's own) record, and clears it after a delivery.
- Other: OSC 9/777 desktop notifications (`terminal.desktop_notification`); Rex.app action `client.tab.unread` (mark a pane unread), which needs Remote Control. [docs]

### Rex's own Claude integration

- `rex skill status`: Claude Code found; skill `~/.claude/skills/rex` and hook `~/.claude/settings.json` **missing** (left alone; `rex skill setup` was never run). `rex skill show` prints the agent guide (how to use `rex run/send/capture`). [obs]
- The hook, inferred from `rex skill --help` + strings in the binary (`rexskill.readSessionStart`, `SessionStart`, `UserPromptSubmit`, `PermissionRequest`, `Notification`, `Stop`, `SubagentStop`, `CLAUDE_CONFIG_DIR`): it tells the agent its Rex context at SessionStart and reports state (OSC 7501) and resume (OSC 7577) per hook event. Session-restore docs: Claude resumes "because Rex's hook reports the session". Process matching (`@anthropic-ai/claude-code/cli.js`) is used for resume trust. [inferred]
- None of this works for a VM agent: the hook isn't installed in VMs (and must not be: it would want the Rex socket), Rex sees only `smolvm-bin`, and resume rules refuse wrapped/sandboxed programs.

---

## Part B: `deliver.sh` (draft)

Flow: resolve block → **alive** (`process.last_exit == null`; a send to a dead `--keep-open` pane "succeeds" with rc 0) → **stable idle** (stub `SM_STATE_CMD`, idle ≥ 2 s; `blocked` → never type, `error` → badge) → **primary screen** → **input box empty** (cursor line matches `SM_PROMPT_RE`) → **human present** (a Rex `app` client is attached **and** the session's active window/focused block is this one) → per `inbound` policy: `queue` holds; `ask` raises an OSC 7501 `blocked/question` badge (`id=agentyard`) and holds; `auto` samples the input line twice `SM_QUIET` s apart and holds if it changed → **envelope** `[a2a · from F · task T] …` with C0/C1 controls stripped except `\n` → **size** (> `SM_MAX_INLINE` → notice to run `a2a_check_inbox`) → **re-check** idle + empty → **one-step send** (`rex send --submit` if this rex has it; else one `write` of `ESC[200~ env ESC[201~ CR`; if the program has no bracketed paste, newlines are flattened) → **confirm** (state `working` or a new state timestamp within `SM_CONFIRM` s) → retry once **only if** the input box is empty *and* the `task T]` header never reached the screen → otherwise badge `error`, exit 2.

Exit codes: 0 delivered · 75 queue it (reason on stderr) · 2 sent, not confirmed · 3 target not running.

### Results (stand-in)

```text
--- idle, simple            deliver: delivered and confirmed (74 bytes)                     exit=0
--- while working           deliver: QUEUE: state=working                                    exit=75
--- idle < 2 s              deliver: QUEUE: idle for <2s                                     exit=75
--- multi-line + ESC/BEL    delivered; inbox: "[a2a · from frontend · task t-83] line A\nline B[31m red? bell\n/slash at line start"
--- human typed into box    deliver: badge raised: blocked frontend → t-84 waiting (input box not empty)
                            deliver: QUEUE: unsent input in input box: '> half a thought'    exit=75
                            program_status → {"id":"agentyard","state":"blocked","kind":"question",…}
--- permission dialog       deliver: QUEUE: agent is blocked (permission/question/dialog): never type into a dialog
--- 8 KB message            delivered as notice "New task (8000 bytes). Run a2a_check_inbox for the full text."
--- 10 KB inline            delivered (10167 bytes); sha256 of the received body == the source file's
--- Rex.app attached + agent window focused:
      -p queue              QUEUE: pane focused by a Rex app client; inbound=queue
      -p ask                badge raised … QUEUE: … inbound=ask (accept to deliver)
      -p auto               delivered and confirmed
      -p auto, typing       QUEUE: input line changed in the last 1s (typing)
--- focus moved elsewhere   -p ask → delivered and confirmed, badge cleared
--- dead keep-open pane     target block is not running a program                            exit=3
--- plain busybox sh        (no bracketed paste) one line + CR; not confirmed (stub) → badge, exit 2
```

`stress.sh 100` (Rex.app attached, agent window not focused, `WORK_SECS=1`, `SM_STABLE_IDLE=1`):

```text
rc counts (kind:rc=n): 0:0=20 4:0=20 2:75=20 3:75=20 1:0=1 1:75=19
sends=41 delivered-entries=41 dialogs=20 answers=20
OK: no corrupted prompt, no duplicate, nothing typed into a dialog
```

(kind 0 = idle send, 1 = right after a send, 2 = during a permission dialog, 3 = during human typing, 4 = multi-line + control chars + leading `/`. An earlier run reported 3 "duplicates"; they were the 3 sends of a 5-send smoke run made into the same inbox just before. A clean rerun is the one above.)

Bugs found and fixed while testing: (1) the first draft **retried after a missing confirmation and delivered twice** (stub state never changed): retry now requires the task header to be absent from the screen. (2) The cursor-line read was off because the `active` area's text is longer than the screen.

## Answers (PLAN §10 P2 checks)

- **Multi-line and large pastes:** fine through Rex + `exec -it`: 1 MB byte-exact by `rex send` and by paste event, and 10 KB through `deliver.sh` byte-exact. Bracketed paste keeps multi-line text in one submission. **Where Claude starts collapsing pastes ("[Pasted text +N lines]") is pending real Claude.** It matters for guard 2 (the input box won't show our text) and for confirm.
- **Sends while working / permission prompt / dialog / `/` menu:** working and blocked are held by state (hook stub), never by screen-scraping. The `/` menu is covered by guard 2 (the input isn't empty while a menu is open, since it was opened by typing `/`). A dialog Claude opens on its own with an empty input line is only caught by hook state (`Notification`/`PermissionRequest` → blocked). **Needs real Claude** to see whether every dialog fires a hook.
- **"Input box empty" from `rex capture`:** works with cursor row + regex for the stand-in. Claude's box is a bordered multi-line widget with a footer under it, so the regex/parse must be written against real Claude output (`SM_PROMPT_RE` is a placeholder).
- **Which Rex events show pane focus and keystrokes:** **focus**: only session-level `active_window_changed`/`session_view_changed` + `session.view` (active window, focused block), plus which clients are attached (`kind: app`). **Keystrokes: nothing.** Typing can only be inferred by sampling the input line (`auto` policy) or from Claude's own hooks (`UserPromptSubmit` is too late). Proposed definition below.
- **Can an outside program set Rex program status or badges:** **yes, indirectly**: by writing OSC 7501 into the agent's guest pty (`smolvm machine exec … > /dev/pts/N`), or by having the in-VM hook write it to its tty. There is no API for it.
- **100 scripted sends with no corruption / no dialog input:** met against the stand-in. Must be repeated with real Claude.

## Proposed plan changes

1. **§3 guard 4 / everywhere `rex send --submit` appears:** 1.0.1 has no `--submit` (and no terminal `input` method); they're documented for a newer Rex. Either require a newer Rex, or (works today) send **one `write` with `ESC[200~ … ESC[201~` + CR**, only when `modes` says `bracketed_paste` is on. `deliver.sh` feature-detects and does both.
2. **§3 "Human active":** replace with what Rex exposes: *a Rex app client (`info.kind == "app"`) is attached to the session **and** the session's active window is the agent window with the agent block focused, **and** (the input line is non-empty **or** it changed between two samples N s apart).* Rex has no keystroke events. Also note: focus is per session (not per client) and doesn't tell whether Rex.app is frontmost or even showing that session. So with `ask` as the default, a session left focused on the agent window holds messages until accepted. That argues for open decision 2: **`ask` only while the pane is focused and the input is non-empty; otherwise `auto`**, or a short `auto` with the quiet-sample.
3. **§3 "Where state comes from":** the broker *can* mirror state into Rex: write OSC 7501 into the agent's guest pty via a non-tty `smolvm machine exec`, or let the guest hook write it to its own tty. Use a child record (`id=agentyard/…`) for mesh badges ("frontend → backend: …") so the root record stays the agent's. This needs the guest pty path: the `SessionStart` hook can record it (P3).
4. **§3 guard 5 (confirm/retry):** retry only when the envelope's task header can't be found on screen; otherwise a slow hook means a double send. Use the hook's `UserPromptSubmit` (with the prompt text) as the real confirmation (P3).
5. **§3 table:** add "target block not running a program (`process.last_exit` set)" → treat as *not running* (spawn path). `rex send` to a dead pane returns success.
6. **§5 Rex driver:** subscribe with `rex events -s <session> --json` and filter out `kind: cli` clients (each CLI call shows up as connect/disconnect). Use full block IDs.

## Open questions (need real Claude)

- Claude's input-box rendering for `SM_PROMPT_RE`: empty box, typed text, pasted placeholder, `/` and `@` menus, vim mode, the "queued messages" area while working.
- Does Claude turn on bracketed paste immediately at start-up, and does a paste+CR in one write submit reliably (no "paste then Enter too fast" debounce)? Claude Code has been known to treat a fast CR after a paste as part of the paste: **check this first**.
- Which dialogs (trust folder, permission, `/model`, MCP auth, Esc-Esc rewind) fire a hook, and which only show on screen.
- Whether Claude's own OSC 0/2 title or OSC 9;4 progress gives a usable state signal before P3 hooks exist.
- The guest pty path for badge writes when Claude runs as a non-root user; hook-recorded `/proc/$PPID/fd/0`?
- Rex.app with Remote Control on: can a client report which session/tab is on screen and whether the window is key? That would make "human active" exact.

---

# Part 2 (real Claude)

Status: **done-when met.** 100 scripted sends into real Claude Code **2.1.351** (`--model haiku`, `--permission-mode default`) across idle, working, permission prompt, AskUserQuestion, `/` menu, Rewind dialog, human mid-typing, multi-line and 1.4 KB pastes: **41 delivered intact, 59 held, 0 duplicates, 0 corrupted, 0 typed into a dialog.** One write of bracketed-paste + CR is submitted as exactly one message at every size tried (up to 100 KB). Tested 2026-12-17, Rex 1.0.1, smolvm 1.41.4.

New files:
- `claude-box.py`: reads Claude's input box from `rex block call format {"format":"vt","extra_cursor":true}` → `empty` / `text` / `none` (no box: a dialog or menu)
- `deliver.sh`: rewritten for real Claude (state from hooks **and** Claude's own OSC 7501; box from `claude-box.py`; confirm from the `UserPromptSubmit` hook)
- `stress-claude.sh N`: the 100-send run against real Claude, checked from hostd's event log
- `hooks/`: copy of P3's `hostd`/`hook-relay` (module `agentyard-spike/p2`), changed so that every hook is an acked request, hostd writes a state file per agent (`<agent>.state`: `state since_s seq event last_ms since_ms`) and logs the full hook input, and `PreToolUse(AskUserQuestion|ExitPlanMode)` → `blocked`, `StopFailure` → `error`. `hooks/claude-hooks.settings.json` wires 11 events.

## Setup (repro)

```sh
cd spikes/02-typing-into-agent
(cd hooks && go build -o bin/hostd ./cmd/hostd && \
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o bin/linux-arm64/hook-relay ./cmd/hook-relay)
hooks/bin/hostd -log ~/.agentyard-spike/p2/events.jsonl sm-p1-a sm-p2-a &
cp -R ../_fixtures/backend ws-backend
mkdir -p ~/.agentyard-spike/state/sm-p2-a/claude
cp hooks/claude-hooks.settings.json ~/.agentyard-spike/state/sm-p2-a/claude/settings.json      # rendered before Claude starts
(cd ../05-templates-state && WITH_CLAUDE_TOKEN=1 ./mkagent.sh sm-p2-a ../02-typing-into-agent/ws-backend \
  -v "$PWD/../02-typing-into-agent/hooks/bin/linux-arm64:/opt/agentyard:ro" \
  --allow-host api.anthropic.com --allow-host claude.ai --allow-host platform.claude.com --allow-host claude.com)
# skip theme / security notes / trust dialogs (see P1 part 2):
f=~/.agentyard-spike/state/sm-p2-a/claude/.claude.json
jq '. + {hasCompletedOnboarding:true, lastOnboardingVersion:"2.1.351", projects:{"/workspace":{hasTrustDialogAccepted:true}}}' $f > $f.tmp && mv $f.tmp $f
rex new sm-p2 --window shell
rex window new -s sm-p2 agent --focus=false --keep-open -- smolvm machine exec -it --name sm-p2-a \
  -e COLORTERM=truecolor -e TZ=Asia/Kolkata -- claude --model haiku --permission-mode default
rex block call -s sm-p2 -b <block> resize '{"columns":120,"rows":40}'

export SM_VM=sm-p2-a SM_EVENTS=~/.agentyard-spike/p2/events.jsonl
./deliver.sh -s sm-p2 -b <block> -f frontend -t t-1 -p auto 'reply with the word ack-t1'
SM_BLOCK=<block> ./stress-claude.sh 100
```

## Results

### 1. Paste + Enter in one write (checked first)

`rex block call write {"data":"ESC[200~<text>ESC[201~\r"}` while Claude is idle. The `UserPromptSubmit` hook's `prompt` is what Claude submitted:

| Body | Submits | What Claude submitted | Screen |
|---|---|---|---|
| 1 line, 25 B | 1 | identical | `❯ reply with the word ack-1` |
| 3 lines, 83 B | 1 | identical | inline, 3 lines |
| 10 lines, 134 B | 1 | `\n\n<pasted_content id="bb6d">\n` + **body, byte-identical** + `\n</pasted_content id="bb6d">\n` | `[Pasted text #N +9 lines]` |
| 1 000 B (15 lines) | 1 | same wrapper, inner 1000 B identical | chip |
| 10 000 B | 1 | same wrapper, inner 10000 B identical | chip |
| 100 000 B | 1 | same wrapper, inner 100000 B identical | chip |

Reply each time: `ack-<n>`. **No "Enter arrives too fast after the paste" problem**: the CR right after `ESC[201~` submits, never lands inside the paste. Also fine in vim editor mode (`"editorMode":"vim"`), both INSERT and NORMAL.

Where Claude collapses a paste into a chip (paste without CR, then read the box): **more than 3 lines** (3 lines inline, 4 lines → `[Pasted text #4 +3 lines]`), or **one line of ≥ ~1000 chars** (800 inline, 1000 → `[Pasted text #5]`). The chip is what the screen and the transcript view show; the model gets the full text inside `<pasted_content>`. The wrapper id was the same (`bb6d`) for every paste in one session.

Consequence for the guards: **the envelope header is not visible on screen for a collapsed paste**, so part 1's "retry only if the header isn't on screen" would have double-sent every long message. Confirmation now comes from the `UserPromptSubmit` hook (prompt contains `· task <id>]`).

### 2. The input box, as `rex capture` sees it

Claude 2.1.351 draws (fullscreen renderer, alternate screen; the classic renderer looks the same at the bottom):

```text
37 ────────────────────────────────────────────── (full-width U+2500 rule)
38 ❯  <cursor at 38;3>                             "❯" U+276F + U+00A0 in text captures (plain space in vt)
39 ──────────────────────────────────────────────
40   ⏸ manual mode on · ? for shortcuts            footer: mode, "-- INSERT --", "ctrl+c again to exit", hints
```

| State | Box (`claude-box.py`) | Cursor |
|---|---|---|
| empty | `empty` | `38;3` |
| typed `half typed` | `text half typed` | `38;13` (after Ctrl-A: `38;3`, so the cursor alone is not enough) |
| multi-line (shift+enter) | box grows upward, 2nd line indented 2 → `text` | |
| pasted chip | `text [Pasted text #12 +3 lines]` | |
| `/` menu | `text /` (menu list above the box in fullscreen, **below** it in classic) | |
| `@` menu | `text @…` | |
| permission dialog | `none`: one rule, then "Bash command … Do you want to proceed? ❯ 1. Yes / 2. … / 4. No", box gone | `35;2` |
| AskUserQuestion | `none`: "Ask · Drink / Tea or coffee? ❯ 1. Tea … 3. Type something else" (that option is a text field inside a dialog) | |
| Rewind (Esc-Esc on an empty box) | `none`: list of past prompts, "❯ (current)", "enter to continue" | |
| working | box still shown (you can type ahead), spinner line above it | |

No placeholder/hint text was ever drawn in the empty box (also not with `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=1`). `claude-box.py` treats grey/dim text after `❯` with the cursor at column 3 as a hint, untested against a real hint. Rule it implements: the last two full-width `─` rules frame exactly one line starting `❯`, nothing after `❯` but faint text, no `❯` list below the box, and the cursor (when reported) on that line at column 3. Anything else is `text` or `none`, and both hold.

### 3. State: hooks and Claude's own OSC 7501

Real hook sequences (hostd timeline):

```text
idle send     UserPromptSubmit (prompt text) → Stop (last_assistant_message)          ~1 s with haiku
tool          UserPromptSubmit → PreToolUse(Bash) → PostToolUse → Stop
permission    UserPromptSubmit → PreToolUse(Bash) → PermissionRequest (+15 ms) → Notification{permission_prompt} (+6.0 s)
AskUserQuestion  UserPromptSubmit → PreToolUse(AskUserQuestion) → PermissionRequest (+8 ms) → Notification (+6 s)
Esc on a dialog  (nothing)            ← hook state stays "blocked"
Esc mid-turn     (nothing)            ← stays "working"
/clear        SessionEnd → SessionStart{source:"clear"}
VM stop / Rex stop / exec killed   (nothing)
Rewind dialog, / menu, trust dialog (nothing)
```

**New: Claude Code itself emits OSC 7501 program status**, and it passes through `exec -it`, so Rex keeps a root `program_status` record for the VM block (`app=claude-code`, owner `smolvm-bin`) with no Rex hook and no agentyard code:

```text
working  msg=""                                   (turn starts)
working  msg="Creating empty file stress-2.txt …" (tool description)
blocked  kind=permission msg="approve Bash: touch /workspace/stress-2.txt"
blocked  kind=question   msg="answer: Red or blue? (Red · Blue)"
idle                                              (after Esc on a dialog / interrupt; at start)
done                                              (turn finished)
```

It is right exactly where hooks are wrong (Esc/interrupt), and it changes within ~10 ms of the matching hook. Twice in the stress run it went `blocked → idle` 170–200 ms after a `PermissionRequest` with no hook at all: Claude had stopped asking (the model had seen several rejections and gave up; the transcript says so). After `/clear` before each dialog this didn't recur.

`deliver.sh` uses both: same state → use it; Claude says `idle`/`done` later than the hook state began → idle (the interrupt case); any other disagreement → hold. `blocked` from either → hold.

### 4. Sends in each state (single runs)

```text
--- working             QUEUE: state=working                                        75
--- permission prompt   QUEUE: agent is blocked (permission/question/dialog) …     75
--- just after Esc      QUEUE: idle for <2s                                        75
--- Esc + 2.5 s         delivered and confirmed (60 bytes)                         0
--- AskUserQuestion     QUEUE: agent is blocked …                                  75
--- / menu open         QUEUE: unsent input in input box: '/'                      75
--- human mid-typing    QUEUE: unsent input in input box: 'i was typing a thou'    75
--- Rewind dialog       QUEUE: no input box on screen (…): a dialog or menu is up  75   ← hooks and OSC both said idle
--- idle again          delivered and confirmed (60 bytes)                         0
```

### 5. Stress, 100 sends (`stress-claude.sh 100`, about 12 min)

```text
rc counts (kind:rc=n): 0:0=10 1:0=1 1:75=9 2:75=10 3:75=10 4:75=10 5:75=10 6:0=10 7:75=10 8:0=10 9:0=10
setup failures (dialog never came up): 0
sends-ok=41 submitted-stress=41 (as [Pasted text] wrapper: 10) duplicates=0 corrupted=0 typed-into-dialog=0
OK: no corrupted prompt, no duplicate, nothing typed into a dialog, no human text submitted
```

Kinds: 0/9 idle · 1 right after a send · 2 permission · 3 AskUserQuestion · 4 `/` menu · 5 human mid-typing · 6 multi-line + ESC/BEL + leading `/` · 7 Rewind · 8 1.4 KB multi-line (collapses). Held: 20 blocked (hooks+OSC), 10 `/`, 10 human text, 10 no box (Rewind), 9 working. Checks: every delivered task's `UserPromptSubmit` appears once and equals the envelope (unwrapped from `<pasted_content>` where collapsed); no `PostToolUse(AskUserQuestion)`; no `stress-*.txt` created (no permission approved); no `human-typing` text ever submitted.

**Race test** (human types while `deliver.sh` runs, 20 trials, typing at 0–0.9 s offsets): 14 delivered, 6 held, **0 merged**; each delivered prompt intact and once. The remaining window is the time between the last box read and the `write` (one rex call, ~30–50 ms). It can't be closed from outside on Rex 1.0.1; `rex send --submit` doesn't close it either.

### 6. Badges via OSC 7501 into the guest pty

`smolvm machine exec --name sm-p1-a -- sh -c 'p=$(readlink /proc/$(pgrep -xo claude)/fd/0); printf "\033]7501;state=blocked:kind=question:id=agentyard:app=agentyard:msg=<b64>\033\\" > $p'`, 40–50 writes at 80–100 ms intervals **while Claude streamed an answer**, in both the classic and the fullscreen renderer: no stray bytes on screen (`rex capture` has no `7501`/`badge`), the input box parses `empty` afterwards, and Claude's root record went `working → done` on its own beside the `agentyard` child record. `state=clear:id=agentyard` removes the child. The guest pty is `/dev/pts/0` for the first exec; `pgrep -xo claude` + `/proc/<pid>/fd/0` finds it (process name is `claude`).

Since Claude already reports its own state to Rex, **Rex badges/spinners for VM agents work with no mirroring**. agentyard only needs child records for mesh-specific notices ("frontend → backend: …").

## Answers (PLAN §10 P2, part 2)

- **Paste + Enter as one write:** submitted as one message, every size (25 B … 100 KB), multi-line, vim NORMAL mode. Collapse at > 3 lines or ≥ ~1000 chars; still submits, body intact inside `<pasted_content>`.
- **"Input box empty" signal:** the last two full-width `─` rules framing exactly one line `❯` + nothing (non-faint), no `❯` list under the box, cursor on that line at column 3. `claude-box.py` implements it; every non-empty state (typed, chip, menus) and every dialog (permission, question, Rewind) is caught.
- **State for the guards:** hooks + Claude's OSC 7501 together. Hooks alone get stuck after Esc (no hook) and after VM/Rex kills; the screen alone can't tell working from idle reliably. Mapping used: `SessionStart`/`Stop` → idle · `UserPromptSubmit`/`PostToolUse`/`PreToolUse` → working · `PreToolUse(AskUserQuestion|ExitPlanMode)`/`PermissionRequest`/`Notification{permission_prompt,elicitation_dialog}` → blocked · `StopFailure` → error · `SessionEnd` → stopped. Uncertain: `Notification{idle_prompt}` never seen in these short runs; `ExitPlanMode` and `StopFailure` not exercised.
- **Sends while working / permission / question / `/` menu / mid-typing:** all held, in single runs and in the stress run. The Rewind dialog is caught only by the screen.
- **Stress:** 100 sends, 0 corrupted, 0 into a dialog, 0 duplicates. Done-when met.
- **Badges:** OSC 7501 into the guest pty doesn't disturb Claude's TUI or Claude's own status record.
- **Human active:** see the proposed §3 text below.

## Proposed plan changes

1. **§3 guard 4:** "one write of `ESC[200~ envelope ESC[201~ CR`" is proven against real Claude for all sizes. Keep `rex send --submit` as the preferred call when Rex has it, but it isn't needed.
2. **§3 guard 5 (confirm):** confirm with the **`UserPromptSubmit` hook whose `prompt` contains the envelope header** (it's verbatim, or wrapped in `<pasted_content>`). Never confirm or de-duplicate by searching the screen: collapsed pastes hide the header, and fullscreen mode keeps no scrollback in Rex.
3. **§3 guard 6 (size):** inline up to a few KB is fine for delivery itself (100 KB worked); the limit is context cost, not transport. Pastes over 3 lines show as a chip, so the human sees `[Pasted text #N +k lines]` in the pane, not the message: for readability, keep the envelope's first line a one-line summary.
4. **§3 "Where state comes from":** add **Claude's own OSC 7501** (Rex `program_status` root record, `app=claude-code`): `working`/`blocked{permission,question}`/`done`/`idle`, with a human-readable `msg`. Use hooks for identity and payloads (prompt text, session id, tool names), OSC for "is it really idle now" (it's correct after Esc, where no hook fires). Treat it as a cross-check, since it's not a documented Claude interface. Badges: Rex already shows Claude's state for VM agents; agentyard writes only child records (`id=agentyard/…`).
5. **§3 guard 2:** the Rewind dialog (Esc-Esc on an empty box) and the `/` menu fire no hook and leave OSC at `idle`: the screen check is required, not optional. Drop the part-1 "primary screen" guard: Claude is on the alternate screen all the time in fullscreen mode.
6. **§3 table:** a VM stop, Rex stop or exec death fires no hook → the broker must watch `terminal.child_exited` for the agent block and mark it *not running* (PLAN P1 part 2).
7. **§3 "Human active"**, replace with:

   > **Human active** = a Rex app client (`info.kind == "app"`) is attached to the project session, **and** the session's active window is the agent window with the agent block focused, **and** either the input box is not empty (typed text, a paste chip, an open `/`/`@` menu) or the box's content changed between two reads `N` s apart (default 1 s). Rex 1.0.1 has no keystroke or per-client focus events, so this is sampled, not observed. A non-empty box with no app client focused means "unsent input" (someone left text there): hold, never append to it. A dialog on screen (no box) is `blocked` whatever the hooks say.

8. **Open decision 2 (default `inbound`):** with the guards above, `auto` was safe in every case tested, including a human typing at random moments (0 merges in 20 trials). Suggest **`auto` by default, falling back to `ask` while human-active**, so an attended pane never gets a message typed under the user's cursor, and an unattended one never waits for a click.

## Open questions

- A placeholder/hint inside the empty box was never seen; `claude-box.py`'s faint-text rule is untested against one.
- The 30–50 ms window between the last box read and the write remains; a newer Rex `input`/`--submit` doesn't remove it. Only Claude itself (an "input box empty" OSC, or a hook) could.
- Claude's OSC 7501 is undocumented: does every build send it, and does it depend on a terminal probe (Rex answers queries over the pty)? Check across versions before relying on it alone.
- Rex.app with Remote Control on (which session/tab is actually on screen) is still the missing piece for an exact "human active".
