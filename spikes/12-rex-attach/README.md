# P12: attach to an agent's Rex session from a plain terminal (kitty)

## Question

Can a user attach to an agent's Rex session from their own terminal (kitty), without Rex.app, the way `tmux attach` works?

Rex 1.0.1's CLI has no interactive client: `rex capture` reads a screen and `rex send` types into it, but nothing does both live.

## Setup

- A throwaway Rex server in the scratchpad, plus the e2e home (`e2e/setup.sh`, Rex at `/tmp/e2e-rex/rx.sock`). Never the default server.
- The full protocol comes from the server itself: `curl --unix-socket <sock> http://localhost/llms.txt` (6,241 lines, API revision 31).
- `go build -o p12 .`, then `P12_SOCK=<sock> ./p12 attach -s <session>`. Detach with Ctrl-\.
- `./p12 dump` records the raw stream to a file; `./p12 bench` times a keystroke round trip.
- To stand in for kitty, `p12 attach` ran inside a second Rex terminal, and `rex capture`/`send`/`send-key` on that outer terminal acted as the user. Rex's terminal is Ghostty-based and speaks the kitty keyboard protocol, so key encoding matches kitty's.

## How it works (rex.control.v1 + rex.data.terminal.v1)

1. **Control connection:** a WebSocket at `/api/control`, subprotocol `rex.control.v1`, carrying JSON hello/welcome then request/response messages. The client sends `session.list`, then `session.attach`, then `session.own_block` (mode `take`).
2. **Size:** `com.superlogical.terminal.resize` with the local `term.GetSize`, sent again on SIGWINCH.
3. **Stream:** `data.connect` returns a ticket for the data WebSocket at `/api/data` (subprotocol `rex.data.terminal.v1`).
   - Handshake: HELLO (0x01 + 16 ticket bytes), answered by WELCOME (0x81, a reconnect token, the resume window and a 64-bit nonce).
   - The stream opens with **a binary Ghostty snapshot (`GHOSTSNP`)**, which kitty can't play. It ends exactly where the first nonce-marked Rex message begins: `ESC _ rex1;<nonce>;{"type":"resize",…} ESC \`.
   - After that comes the program's raw output, with Rex messages (`resize`, `theme`, `child_exited`) mixed in as APCs. They are filtered out across chunk boundaries; an APC the program printed (another nonce, or kitty graphics) passes through.
4. **First screen:** `com.superlogical.terminal.format` with `format: vt` and every `extra_*` returns escape sequences that redraw the screen, scrollback, cursor, modes and **kitty keyboard state**. They are written after scrolling the user's screen into kitty's scrollback, followed by the stream bytes held back meanwhile.
5. **Input:** raw stdin goes to `com.superlogical.terminal.write` as is, with no translation into key events. A UTF-8 character is never split across writes.
6. **Detach:** Ctrl-\ is matched as the byte 0x1c, or as kitty's `CSI 92;5u` when the program has the protocol on. Then:
   - the terminal modes the program left on are reset (kitty flags, mouse, bracketed paste, focus events, cursor), and the alternate screen is left only if the program entered it;
   - the block is released with `session.disown_block`;
   - the stream is closed with 1000.

## Results

| Check | Result |
|---|---|
| Shell: first paint, typing, output streaming | ✅ `echo typed-through-attach $((6*7))`, typed in the outer terminal, ran in the inner one and showed `42` in both |
| Colours / styles | ✅ bold, 16- and 256-colour pass through |
| Resize follows the local terminal | ✅ outer set to 120×35, then `stty size` inside printed `35 120` |
| Detach (0x1c and kitty `CSI 92;5u`) | ✅ the inner program keeps running; ownership is released; the outer shell continues below `[p12: detached]` |
| Kitty keyboard protocol | ✅ the program's `CSI > 1 u` reaches the outer terminal through the stream, and keys come back encoded: Shift-Enter `\x1b[13;2u`, Ctrl-I `\x1b[105;5u` (not Tab), Esc `\x1b[27u`, Alt-x `\x1b[120;3u`, `é` as UTF-8 |
| Full-screen app (vim, alternate screen) | ✅ works and returns cleanly; the outer screen's earlier output survives in scrollback |
| **Real agent: Claude Code (haiku) in a agentyard VM** | ✅ the input box painted; a two-line prompt (Shift-Enter) submitted with Enter; `● pong` streamed back; a bracketed paste arrived as two lines |
| Another client typing while attached (what the broker does) | ✅ `rex send` from a non-owner still types, and the attached view shows it live |
| Two viewers of different sizes (stand-in for Rex.app + attach) | ⚠️ the most recent to attach sets the size; the other sees wrapped lines meanwhile. When it detaches, Rex returns the size to the remaining viewer by itself |
| Keystroke round trip (write → echo on the stream), local socket | ✅ p50 0.19 ms, p90 0.32 ms, p99 0.68 ms (n=200) |

## Answers

- **Yes: a kitty-native `agentyard attach <project>` is feasible** with documented Rex APIs only. No Rex.app, no private SDK (`go.superlogical.com/rex/sdk` isn't public), no key translation.
- **kitty is the best case.** Its keyboard protocol is negotiated end to end by the program itself, because Rex tracks the mode and `format` replays it. Other terminals work too, with legacy key encoding.
- **The binary snapshot is not a problem.** Skip to the first nonce-marked message and paint with `format: vt` instead.

## Proposed plan changes

> Done: built as `agentyard attach` (`internal/rexattach`), with the presence fix; see PLAN.md §3 "Human active" and §10.

- **New CLI command:** `agentyard attach <project> [--window W]`. It attaches to the agent's window (the daemon knows its block) and needs no daemon round trip beyond resolving the session. Detach with Ctrl-\, configurable.
- **Presence:** **the broker must count an attached terminal as a person at the pane.** Today `driver/rex.View` sets `AppAttached` only for clients of kind `app`, so the broker would treat an attached user as away. "Auto unless active" could then type a task into a half-written prompt.
  - Fix: the attach client says `kind: cli` and `name: agentyard attach`; `View` counts that name as present too.
  - `attach` also focuses the agent's block (`session.focus_block`), so `FocusedBlock` matches.
- **Remote agents:** `ssh -t host agentyard attach x` needs no new work. Optionally, `attach name@host` could do that ssh itself.
- **Hardening for the real command:**
  - resume the data stream after a drop (RESUME with the byte count, which `Stream.Recv` already keeps);
  - exit on `block_closed`;
  - apply `theme` messages as OSC 10/11/4, and restore the defaults at detach;
  - a `--read-only` mode that takes no ownership and sends no input.

## Open questions

- **Rex.app's view while a terminal owns the block:** whether the app shows the size it was given, and whether it takes ownership back by itself. Checking needs the app: attach in kitty while the same session is open in Rex.app.
- **The race between `format` and held bytes:** output between the snapshot and the `format` reply can be drawn twice. Claude's redraws (cursor-addressed) hide it, and the forced resize at attach makes it redraw anyway. A plain shell printing at that exact moment could show a duplicated line.
- **kitty itself:** everything here ran in a Ghostty-based terminal speaking kitty's keyboard protocol, not in kitty. One real kitty session confirms it: `P12_SOCK=… ./p12 attach -s <session>`.
