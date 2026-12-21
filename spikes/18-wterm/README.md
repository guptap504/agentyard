# P18: wterm with the Ghostty core as the app's terminal

## Question

The app's terminal is xterm.js 6 (P15 chose it over ghostty-web 0.4.0). Can a web terminal built on libghostty give us the features modern terminals have, without writing them ourselves? The candidates were wterm (Vercel Labs, Apache-2.0) with `@wterm/ghostty` (libghostty-vt compiled to WASM), ghostty-web (Coder, MIT), and a few young projects (ntwebterm, Wraith, webterm). ghostty-web's two P15 blockers are still open pull requests: keeping the view when scrolled back while output arrives (#150), and kitty graphics (#197). So wterm is the one tested here.

Checked in the real app, through Rex, against xterm.js:

1. the kitty keyboard protocol;
2. kitty graphics;
3. OSC 8 hyperlinks;
4. OSC 52 clipboard writes;
5. Unicode (graphemes, emoji, flags, Devanagari) and styled underlines;
6. the view staying put in history while output arrives;
7. legacy keys (Option as Meta, Shift+Enter, Ctrl keys) and the app's shortcuts;
8. the mouse wheel, with and without mouse tracking;
9. throughput, key-to-screen latency, switching, idle CPU and memory;
10. a repaint from Rex (reattach, app restart).

## Setup

The spike is in the app itself, on branch `spike-wterm`. `gui/frontend/src/term/widget-wterm.ts` is a wterm widget with the same surface as `widget.ts`. `localStorage["ay.term"]` picks the widget: `xterm` (the default), `wterm` or `wterm-webgl`.

macOS 27.2 (Apple silicon), WKWebView, Rex 1.0.1, `@wterm/dom`, `@wterm/core` and `@wterm/ghostty` 0.6.1, `@xterm/xterm` 6.0.0.

A throwaway home under `$P18` (default `~/.agentyard-spike/p18`) has one unisolated project, `demo`, and its own Rex server. A stub stands in for `claude` at `$P18/home/runtime/bin/claude`: it sends the SessionStart hook and runs `zsh -f`. Never let the home's setup link the real `claude` there; check `agentyard spec demo` before `up`.

```sh
# $P18/env.sh exports AGENTYARD_HOME, AGENTYARD_CLAUDE_TOKEN_FILE (a fake token),
# AGENTYARD_REX_SERVER (the private Rex server), AGENTYARD_GUI_DEBUG_SOCK and PATH (with tools/ for kt.py)
tools/relaunch.sh                 # builds the frontend and the debug app (-tags debug), starts it on $P18
tools/use.sh wterm                # switches the widget, reloads, opens demo's window
tools/keytest2.sh 0; tools/keytest2.sh 1   # Mac-shaped keys, legacy and kitty mode
tools/mousetest.sh; tools/bench.sh; tools/idle.sh
```

`tools/kt.py` is the program side, run in the terminal (keys, img, link, osc52, styles, sync, mouse, altnomouse). `tools/p18.js` is the app side, loaded through the debug socket by `ev2.sh`.

## Results

### Features (wterm + Ghostty core; xterm.js for comparison)

| | wterm | xterm.js 6 |
|---|---|---|
| Kitty keyboard (flags 1) | exact: Shift+Enter `CSI 13;2u`, Esc `CSI 27u`, Ctrl+I `CSI 105;5u`, Ctrl+[ `CSI 91;5u`, Ctrl+C `CSI 99;5u`. The program's `CSI > 1 u` reaches wterm's core through Rex | none |
| Kitty graphics (direct PNG) | drawn (a canvas over the grid) | nothing |
| OSC 8 | a real `<a href>` | a link (dashed underline) |
| Plain URLs | not linked | not linked (no web-links addon) |
| OSC 52 | `onClipboardWrite("p18 clipboard")`; the app decides | needs an addon |
| Unicode | 👩‍👩‍👧 as one glyph, 🇮🇳 as a flag, नमस्ते shaped, combining é | family split in three, flag as boxed letters, Devanagari broken |
| Underlines | curly, coloured curly, double, strike | the same |
| Scrolled back while output arrives | stays at its line (2711 of 3000) through 40 new lines | stays |
| Select all, selection text | works (native DOM selection) | works |

### Keys (synthetic events shaped as a Mac sends them: Option+A is `å` on `KeyA`)

| | xterm.js | wterm as shipped | wterm + the wrapper's fixes |
|---|---|---|---|
| Option+A, B (legacy) | `ESC a`, `ESC b` | `ESC å`, `ESC ∫` | `ESC a`, `ESC b` |
| Option+A, B (kitty) | n/a | `CSI 229;3u`, `CSI 8747;3u` | `CSI 97;3u`, `CSI 98;3u` (as kitty and Ghostty send) |
| Shift+Enter (legacy) | `ESC CR` (our patch) | `CSI 13;2u`, which a plain shell prints | `ESC CR` |
| Ctrl+[, Ctrl+I, Ctrl+C | `ESC`, `TAB`, `^C` | the same | the same |
| ⌘K | opens the palette; the program gets nothing | the same | the same |

Real key events (CGEventPostToPid) reach an app only when it's active. Bringing it forward would have taken the screen from the user, so the real-key run is left for later.

### Mouse wheel (three 100 px notches)

| | xterm.js + `wheel.ts` | wterm as shipped | wterm + the wrapper |
|---|---|---|---|
| Mouse tracking on (SGR) | 17 reports (a line each) | 3 (one per event: the slow scroll fixed in 8d6ad70) | 17 |
| Alternate screen, no tracking (`less`) | 17 arrows | nothing | 17 arrows |

### Speed (`cat` of 5 MB through Rex, 3 runs; key-to-screen, 40 keys; 8 windows open)

| | xterm.js | wterm (DOM) | wterm (WebGL) |
|---|---|---|---|
| Throughput | 39–55 MB/s | 29–39 MB/s | 18–21 MB/s |
| Key to screen, p50 / max | 20 / 40 ms | 35 / 37 ms | not measurable (DOM text catches up when output goes quiet) |
| Window switch, p50 | 33 ms | 34 ms | |
| Idle CPU, app + WebKit | 4.3–4.9 % | 4.2 % | |
| WebContent memory, 8 × 10,000 lines | 727 MB | 864 MB | |

Key to screen is measured from the DOM, so for wterm it includes the paint. For xterm.js it is the parse plus one frame. The gap is about one frame.

### Repaint from Rex

After a reload, the panes repaint from Rex's `terminal.format` (`vt` with every extra). Text, colours, curly underlines, emoji and Devanagari all came back, and so do the kitty keyboard flags (`extra_kitty_keyboard`). **The image did not.** Rex 1.0.1's format has no extra for images, so they're lost on any reattach, evicted pane or app restart, whatever the widget.

### Size

+600 KB for `ghostty-vt.wasm`, plus 73 KB for wterm's built-in core (unused, could be dropped). Each terminal loads its own core instance.

## Answers

- **The features:** wterm with the Ghostty core gives kitty keyboard, kitty graphics, OSC 8, OSC 52 and correct Unicode through Rex, with no code of ours beyond wiring.
- **Our fixes:** we must keep three, all small, in our wrapper: Option as Meta, Shift+Enter without the kitty protocol, and the wheel. They use the core's own modes (`kittyKeyboardFlags`, `mouseTracking`, `mouseEncoding`, `usingAltScreen`, `cursorKeysApp`). They're the same fixes P15 and 8d6ad70 made for xterm.js.
- **Query replies:** Rex answers the program's queries, so the core's replies are dropped (`quiet` in `widget-wterm.ts`), as `quietReports` does for xterm.js.
- **The cost:** about 30 % less throughput than xterm.js (still about 38 MB/s), about a frame more key latency, and about 140 MB more memory with 8 full terminals. Switching and idle CPU are the same. The WebGL renderer is slower here; use the DOM one.
- **Images after a repaint** need Rex. It would have to send kitty graphics state on attach, or we'd have to read its Ghostty snapshot (`GHOSTSNP`), which a libghostty core might be able to load.

## Proposed plan changes

1. **Switch the app's terminal to wterm + `@wterm/ghostty`** (pinned), with the wrapper's fixes. Keep `widget.ts`'s surface, so it's one file plus CSS. Then remove the xterm.js packages.
2. **Wire up what's now available:**
   - OSC 52 writes go to the clipboard (with a policy: the shown terminal only, or ask once per agent);
   - OSC 8 clicks open in the browser;
   - plain URLs get linked (wterm doesn't);
   - OSC 9/777 notifications go to Activity;
   - OSC 133 gives prompt jumps (⌘↑/↓ is taken; pick other keys);
   - OSC 7 sets the folder of a new shell.
3. **Ask Rex for images on attach** (an `extra_kitty_graphics`, or a snapshot format a libghostty core can load).

## Open questions

- Real Claude Code in a VM: its fullscreen renderer, synchronized output (`kt.py sync` is written but not judged by eye) and IME.
- Real keys on all three web views: WebView2 on Windows and WebKitGTK on Linux haven't run wterm yet.
- A faster widget path: wterm's `WorkerCore` (parsing off the main thread) wasn't tried.
- wterm is labelled a Vercel Labs experiment. Pin it, and keep the widget seam.

## Merged

wterm replaced xterm.js in `gui/frontend/src/term/widget.ts` (xterm.js and its addons are gone). What the merge found and did beyond the spike:

- **Window size in pixels.** wterm answers `CSI 14 t` and `CSI 16 t` itself, outside the core, so a program got two answers. The widget drops wterm's, and the app sends Rex a cell's size with every resize (`terminal.resize` with `cell_width_px` and `cell_height_px`; `rexattach.Options.CellSize`), so Rex's answer is right: `kt.py winsize` gets one reply, `4;765;1072` and `6;17;8` for 134×45 cells of 8×17 px.
- **Height.** Without `autoResize`, wterm sets the element's height to its rows at start. The pane's inset sets it instead (`height: auto !important`); the host fits it when its box settles, as before.
- **A blank terminal after `clear`.** wterm moves its input textarea to the cursor only on keys and while composing, and the textarea counts in the scroll height. After a `clear` that drops the history it's left far below. With an image on screen, wterm then scrolls to the scroll height, so the terminal showed only empty space. The widget moves it after every paint. (To report upstream.)
- **Freeing a terminal.** `WTerm.destroy()` leaves a core it was given alone, so a closed pane's WASM core is freed by the widget.
- **Keys.** Option as Meta covers letters, digits and the US punctuation keys, and is encoded by wterm's own encoder (legacy or kitty). ⌘A selects the terminal's text, history included. On Linux and Windows, Ctrl+Shift+C and Ctrl+Shift+V copy and paste through the system clipboard.
- **New in the app:** ⌘F (Ctrl+Shift+F) finds text in a window and its history, with a count, Enter and Shift+Enter, and Esc. ⌘-click (Ctrl-click) opens an OSC 8 link, or a plain URL under the pointer, in the browser (http, https and mailto only). A program's OSC 52 copy reaches the clipboard only from the window on screen.
- **Testing a covered window.** WebKit gives a covered window no animation frames, and a hidden one slow timers and `visibilityState: hidden`, where wterm doesn't paint. The test kit waits on message-channel ticks and paints by hand (`p18.paint()`).

Checked in the app (debug build, the stub agent, through Rex), all passing:
- keys, legacy and kitty (`keytest2.sh`);
- the wheel, with mouse tracking and on the alternate screen (`mousetest.sh`);
- the pixel-size query;
- OSC 8 and plain-URL hit testing, including `(…/a_(b)c),` and a trailing period;
- an OSC 52 copy reaching the host;
- find over 3,000 lines of history;
- a kitty image;
- styles and Unicode;
- select-all;
- the view kept in history while output arrives, and typing returning to the bottom;
- `clear` after an image;
- a repaint from Rex after a reload (text, styles, the OSC 8 link);
- ten windows: capped at 8 panes, each repainting, all closed.

The throughput and latency figures above are the spike's; the widget's hot path is unchanged.
