# P15: a Wails v3 desktop GUI around a live agent terminal

## Question

Can a Wails v3 app (Go plus a web frontend, no Rust) give a fast, good-looking GUI with an always-visible agents sidebar and per-agent window tabs, around a live terminal that renders Claude Code faithfully? Which terminal widget should it use: **ghostty-web** (libghostty-vt in WASM) or **xterm.js**? Which transport should carry the bytes, and which switching model: one widget per window kept alive, or one widget repainted from Rex's snapshot?

The UX takes ideas from herdr (agent > windows as tabs > panes, state roll-up, a jump to whoever needs you, a fuzzy switcher, no prefix key) with its own look.

## What was built

`spikes/15-wails-gui/` is its own Go module (`github.com/guptap504/agentyard/spikes/wailsgui`, `replace … => ../..`). It imports `internal/rexattach`, so Wails and cgo stay out of the main module: `go list ./...` at the repo root lists no spike package, and `go build ./...` and the `rexattach`/`cli` tests pass.

| Part | What it does |
|---|---|
| `term.go` | One Rex window on screen: `rexattach.Attach` with `Out` going to the frontend and `In` coming from it. Output is coalesced up to 256 KB per frame. |
| `mesh.go` | The bound service. It lists Rex sessions and their windows (`rex ls --json` and `rexattach.Look`), opens a shell (`rex window new`), and handles `Open`, `Input`, `Resize`, `Close`. Agent state comes from the daemon (`agentyard list --json --watch`, when `WAILSGUI_AGENTYARD` is set), else from an activity heuristic (a read-only attach per session: working while output flows, idle after 2 s quiet). Plus the unseen "done" marker and a mock remote host. |
| `main.go` | The app, the window (hidden-inset title bar), the `term` stream handler, and a menu without ⌘R Reload (it would drop every terminal). |
| `debug.go` | Tests only (`WAILSGUI_DEBUG_SOCK`): evaluates JS in the window from the shell. |
| `frontend/src/term/` | `widget.ts` puts both widgets behind one interface, with key fix-ups. `conn.ts` handles both transports. `host.ts` holds both switching models. |
| `frontend/src/App.tsx` | React 19, Tailwind 4 and shadcn/ui. Sidebar (agents grouped by host, state dots, unseen "done", "N need you" badge), Resizable split, Tabs for windows, "+ shell", ⌘K Command palette, Context Menu on an agent, Sonner toasts, status line, settings menu (widget, transport, switching, notifications), dark and light themes. |
| `frontend/src/bench.ts` | The in-app bench (`WAILSGUI_BENCH`). |
| `tools/` | Key poster (`CGEventPostToPid` to the app's pid only), window-id lookup for `screencapture -l`, key logger program, 5 MB stress file, samplers, key and cold-start tests. |

shadcn note: this was initialised with the **Radix** primitives (`shadcn init -b radix -p nova`). The CLI's default is now Base UI. It was not redone, because the components used are the same set.

**One change to production code.** `internal/rexattach` gets `Options.NoDetach` (5 lines plus a test, `TestNoDetach`). A GUI must type every key, including `ctrl-\`. Before this, `Attach` always installed a detach key, and an empty `DetachKey` would have matched NUL bytes (ctrl-space). A GUI detaches by closing the view (ctx), so it needs no detach key.

## Setup

```sh
cd spikes/15-wails-gui
GOBIN=$PWD/.bin go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0   # spike-local CLI (latest stable; v3.0.0 also has Streams)
(cd frontend && npm install)
./p15.sh build          # wails3 package → bin/wailsgui.app
./p15.sh rex            # throwaway Rex at ~/.agentyard-spike/p15/rx.sock: sm-p15-a/b/bench sessions, 5 MB stress file
./p15.sh run WAILSGUI_DEMO=1            # the app on it (WAILSGUI_WIDGET=xterm, WAILSGUI_TRANSPORT=events, WAILSGUI_SWITCH=repaint…)
tools/keytest.sh ghostty; tools/keytest.sh xterm          # key delivery
./p15.sh run WAILSGUI_BENCH=all:$HOME/.agentyard-spike/p15/big.txt WAILSGUI_ONTOP=1   # bench → report.jsonl
tools/coldstart.sh ghostty 5
./p15.sh stop
```

Claude Code: `make host guest`, `e2e/setup.sh`, then a one-project `mesh.yaml` (the `_fixtures/frontend` copy, Haiku, no layers), `bin/agentyard open frontend`, and the app run with `WAILSGUI_REX=unix:///tmp/e2e-rex/rx.sock WAILSGUI_AGENTYARD=bin/agentyard`. The template build took 62 s. Claude was given three tiny prompts. Then `e2e/down.sh`, the `/tmp/e2e-*` directories removed, and the one pack seed it made deleted (together with its digest entry and lock).

macOS 27.2 on Apple silicon, Go 1.27.5, Wails v3.1.0, React 19.3, ghostty-web 0.4.0, @xterm/xterm 6.0.0 (WebGL and Unicode 11 addons).

## Results

### Transport and widget (in-app bench, `results/bench.jsonl`; WKWebView's `performance.now()` has 1 ms resolution)

Key-to-echo: the window runs `stty raw -echo; exec cat`, a key goes in, and the time is measured until the echo is on the widget (n=200).

| widget / transport | bytes back in JS, p50 / p99 | on screen, p50 / p99 |
|---|---|---|
| ghostty-web / stream | 1 / 3 ms | 11 / 16 ms |
| ghostty-web / events | 1 / 2 ms | 11 / 13 ms |
| xterm.js / stream | 1 / 3 ms | 11 / 13 ms |
| xterm.js / events | 1 / 2 ms | 11 / 13 ms |

"On screen" is the next animation frame. ghostty-web parses synchronously but fires the write callback in `requestAnimationFrame`; for xterm.js it is the parse plus one frame. Both transports are a millisecond end to end; the frame dominates.

Throughput, `cat` of 5 MB (SGR, truecolour, box drawing, CJK, emoji) through Rex into the widget:

| | ghostty-web | xterm.js |
|---|---|---|
| **stream** | 143 ms, **35.5 MB/s** | 121 ms, **41.9 MB/s** |
| events (base64 through `evaluateJavaScript`) | 238 ms, 21.3 MB/s | 216 ms, 23.5 MB/s |
| `yes \| head -n 200000` (600 KB, shell-bound) | 253–286 ms | 226–227 ms |

Switching (20 switches between two shells holding 3,000 and 200 lines, and separately 14 between Claude and a shell):

| | first open | switch, p50 (max) | Claude ↔ shell |
|---|---|---|---|
| ghostty-web, kept alive | 49–64 ms | 15 ms (17) | 2–3 ms (first 32) |
| ghostty-web, repaint from snapshot | 59 ms | 33 ms (50) | 35–36 ms |
| xterm.js, kept alive | 96–133 ms (WebGL init) | 2 ms (5) | 2–6 ms (first 114) |
| xterm.js, repaint from snapshot | 124 ms | 22 ms (27) | 21–27 ms |

Two bugs found and fixed on the way:
- **Events lose the first screen.** An event emitted before the page subscribed is dropped, so Go now waits for `Ready(id)`. With streams this can't happen.
- **Overlapping switches race.** Two `show()` calls on one host can close each other's attach; production must serialise switches.

### Keys (`tools/keytest.sh`: real key events posted to the app's pid; the programs are `tools/keylog.py`, first legacy, then with the kitty protocol on)

App shortcuts, all caught in the capture phase with **0 bytes reaching the program**: ⌘K, ⌘J, ⌘1–9, ⌘[ ⌘] ⌘⇧[ ⌘⇧], ⌘↑/↓, ⌘T (it opened a shell). The ⌘ chords also reach JS inside WKWebView; only the menu's own accelerators (⌘C/⌘V/⌘Q…) are taken first.

What the program received for ordinary keys:

| key | ghostty-web 0.4.0 as shipped | xterm.js 6.0 | both, after the spike's fix-ups |
|---|---|---|---|
| ctrl-c, ctrl-b, esc, arrows, tab, ctrl-\\, é | correct | correct | correct |
| alt-x, alt-b (Option) | **nothing sent** | `ESC x` (macOptionIsMeta) | `ESC x` |
| ctrl-[ | **`CSI 91;5u`** (should be ESC) | `ESC` | `ESC` |
| ctrl-i | **`CSI 105;5u`** (should be tab) | `\t` | `\t` |
| shift-enter | `\r` (same as enter) | `\r` | `ESC CR` (Claude: newline) |
| kitty protocol on (`CSI > 1 u`) | **ignored**: esc is still `\x1b`, enter `\r` | not supported in 6.0 | legacy encoding |
| bracketed paste (mode 2004) | `ESC[200~one\ntwo ESC[201~` | `ESC[200~one\rtwo ESC[201~` | |

ghostty-web's source confirms the kitty gap. Enter, Tab and Esc are hard-coded before its key encoder runs, and the WASM API has no way to read the terminal's kitty flags, so `setKittyFlags` is never called. xterm.js 6.0 has no kitty keyboard support either. **Neither widget speaks the kitty keyboard protocol.** Claude still works: Shift+Enter as `ESC CR` gave a real two-line prompt, and Enter submitted it.

### Claude Code (real, Haiku, in a agentyard VM; screenshots in `screenshots/`)

| check | ghostty-web | xterm.js |
|---|---|---|
| Welcome screen, colours, input box, footer | ✅ | ✅ |
| Logo (block elements) | rows have gaps | seamless (custom glyphs) |
| `/` menu | ✅ | ✅ (same stream) |
| AskUserQuestion dialog: arrows, enter; daemon `blocked` → amber dot, "N need you" | ✅ | ✅ |
| Two-line prompt (Shift+Enter fix-up), then Enter | ✅ | ✅ |
| Bracketed paste into Claude (two lines in the box) | ✅ | (same bytes, CR; shells fine) |
| CJK, ✓ → │ | ✅ | ✅ |
| Emoji with skin tone, flag, ZWJ family | ✅ joined, right width | ❌ split (👍 + 🟫, "IN", three faces); width wrong |
| Truecolour fg/bg, SGR, underline | ✅ | ✅ |
| Resize (window 1240×780 → 900×620): 120×46 → 86×36, Claude reflows | ✅ | same path |
| Scroll up while output arrives | ❌ **jumps to the bottom on every write** | ✅ stays |
| Light theme | terminal ✅; Claude keeps its dark theme (dark highlight bars) | same |
| Spinner | seen briefly (1–2 s turns); not studied | same |
| Mouse | untested (Claude doesn't turn on mouse reporting) | |
| IME (Japanese) | **untested**: needs switching the user's input source | |
| Selection, copy | `selectAll` gave 45 chars where xterm.js gave 2,803; ⌘C not tried (it writes the user's clipboard) | ✅ API |

Cosmetic: ghostty-web's 1 px input textarea showed as a line over column 0 (hidden with `opacity: 0`). A thin line remains at column 0 while the terminal is focused.

### Resources and build

| | ghostty-web | xterm.js |
|---|---|---|
| Cold start, exec → first terminal on screen | 395–420 ms (829 the first time after a build) | 450–504 ms |
| Idle CPU, 3 terminals kept alive, all processes | 2.9 % p50 (46 % peaks while a window prints) | **0.4 %** p50 (6 % peaks) |
| Idle RSS: app + WebContent + GPU + Networking | 365 MB (133 + 177 + 45 + 10) | 404 MB (133 + 194 + 67 + 10) |
| Streaming (bench) | CPU 25 % p50, ≤ 1 core; RSS up to 845 MB with 5 MB of scrollback in several terminals | |

Build and size:
- `.app`: 14 MB (13 MB Go binary; frontend 2.1 MB, of which ghostty-web's WASM is inlined into the 1.66 MB JS).
- First `wails3 package`: 27.6 s. An incremental Go + TS change: 2.8 s. Regenerating bindings, when the Go API changes: ~7 s.

Rendering stops while the window is hidden or occluded (`visibilityState` "hidden", both widgets) and catches up when shown; output keeps flowing meanwhile.

## Answers

- **Can Wails v3 do it? Yes.** Sidebar, tabs, palette, toasts and a live terminal feel native and fast:
  - switching a kept-alive window is a frame or less (2–15 ms);
  - key-to-screen is one frame (11 ms);
  - cold start is under half a second.
- **Every app shortcut can win over the terminal without a prefix key.** A capture-phase `keydown` listener catches ⌘ chords before the widget does, on both widgets, and ordinary keys pass through untouched.
- **Transport: Wails Streams.** Latency is the same (1 ms either way), but a stream carries 1.6–1.8× the throughput. It also has backpressure (`Send` blocks, 8 MB per window), binary frames and ordered input on the same channel, and no first-screen race. Events go through `evaluateJavaScript` as base64. Wails' own notes warn that this retains host memory under sustained large payloads, and an event emitted before the page subscribed is lost. Streams are in v3.0.0 and later.
- **Switching: keep each opened window alive.**
  - It is 2–15 ms against 22–36 ms for a repaint, and it keeps scrollback and selection.
  - Cost per kept terminal: xterm.js ~0 % idle CPU, ghostty-web ~1 % (it redraws every frame).
  - Use a repaint only to open a window for the first time, or to bring back one evicted under a cap (e.g. the last 8).
- **Widget: xterm.js now, ghostty-web as the one to watch.**
  - ghostty-web renders Unicode better: graphemes, emoji, flags.
  - Its input and viewport are not ready:
    - no kitty keyboard protocol;
    - Option keys dropped;
    - ctrl-[ and ctrl-i sent as CSI-u in legacy mode;
    - the view jumps to the bottom on every write, so you can't read back while Claude works;
    - a weak selection API;
    - continuous redraw CPU;
    - focus-line artefacts.
  - The first three are patched in this spike's `keyFix`, but the scroll jump and the missing kitty flags live inside the library.
  - xterm.js is mature: keys, scrollback, selection, the WebGL renderer, 0.4 % idle. It needs the same Shift+Enter fix-up and the grapheme addon (`@xterm/addon-unicode-graphemes`, not tried here) for emoji widths.
  - The widget sits behind a 10-method interface (`widget.ts`), so switching later is a contained change.

## Recommendation (what the production app needs)

**Stack:** Wails v3 (≥ 3.0.0, built here with 3.1.0), React + TypeScript + Tailwind + shadcn/ui, **xterm.js 6 with WebGL**, a **Wails Stream per terminal**, **keep-alive panes** (capped, with LRU repaint), and `rexattach.Attach` with `NoDetach` on the Go side. It is one Go module under `cmd/agentyard-gui` or similar; the frontend builds into `embed`.

**Go side (production):**
- Take agents and state from the daemon, not `rex ls` or the heuristic: follow its progress events (or `list --watch`), which already have blocked, working, idle, starting, error, stopped and inbox counts.
- Make "+ shell" the daemon's `agentyard shell` (a VM shell as `agent`), not a host `rex window new`.
- Do actions (start, stop, restart, accept, approve, pause, kill) through the same control client `uiBackend` uses. `tui.Backend` already has the right shape, so a `guiBackend` can share it.
- For remote agents, attach through the link (P7), not ssh in a terminal.

**Frontend (herdr-inspired, own look):**
1. **Hierarchy:** agent > windows as tabs > panes. Splits come later; keep-alive panes make them cheap, since each pane is a widget plus an attach.
2. **Sidebar roll-up:**
   - colours: blocked amber (pulsing), working green, idle grey, starting/building blue, error red, stopped hollow;
   - a violet **done** marker for "finished since you last looked", cleared when the agent is on screen (built here, driven by real output);
   - agents grouped by host (a mock group here).
3. **Jump to attention:** ⌘J plus a clickable "N need you" badge goes to the next blocked agent, or one holding a task for you (built here).
4. **⌘K palette** (shadcn Command): agents, windows and actions, fuzzy (built here). Give each item a search value that contains its label: cmdk matches on `value`.
5. **Mouse-first, keyboard optional, ⌘ chords only.** On Linux and Windows use **Ctrl+Shift** chords (plain Ctrl+[ is Esc, and Ctrl+letters belong to the program). Ctrl+Tab and Ctrl+PgUp/PgDn are alternatives for tabs. `appAction()` already switches on the platform.
6. **Toasts** for blocked, done and messages, with a setting for in-app, system or off. System notifications come from Wails v3's `pkg/services/notifications` (`New()`, `RequestNotificationAuthorization`, `SendNotification[WithActions]`). It uses UNUserNotificationCenter on macOS (it needs a real bundle id and a signed app), D-Bus on Linux, and toasts on Windows. The spike shows in-app toasts only.
7. **Key fix-ups in one place:** Shift+Enter → `ESC CR`. Later, the kitty keyboard protocol in our own encoder, by tracking the program's `CSI > u` / `CSI < u` / `CSI = u` and answering `CSI ? u`. Neither widget does this, and Claude would then get true Shift+Enter and Esc disambiguation.
8. **Theme:** tell Claude the terminal is light (its `theme` setting) when the app is light, or answer OSC 10/11 colour queries, which Rex's `theme` messages make possible. Otherwise Claude's highlight bars stay dark.
9. **Housekeeping:** serialise switches; remove Reload from the menu; leave `body` unselectable outside the terminal.

**Linux (WebKitGTK) and Windows (WebView2): what they'd need, untested here.**
- Linux:
  - packages to build and run: `libgtk-3-dev` (or gtk4) and `libwebkit2gtk-4.1-dev`;
  - Wails also has a purego build (`-tags purego`, CGO-free) for cross-compiling;
  - WebKitGTK's WebGL varies with drivers: xterm.js falls back to its DOM renderer if `WebglAddon` throws (handled in `widget.ts`);
  - fonts: add DejaVu Sans Mono / Noto Color Emoji (in the font stack);
  - check Streams' held-poll latency on WebKitGTK (Wails measured the event-eval memory knee at 6.2 GB there).
- Windows:
  - WebView2 (Chromium) ships with Windows 11; the Wails installer bootstraps it on 10;
  - the Rex server address would be `host:port` or a named pipe: `rexattach` today takes unix sockets and host:port, and Windows has AF_UNIX too;
  - Ctrl+Shift chords; Cascadia Mono font; NSIS/MSIX packaging is in `build/windows`.
- Both: the Go side and the frontend are unchanged. Cross-builds go through `wails3 build GOOS=…` (Docker for cgo, or purego).

## Open questions

- **IME** (Japanese composition) in both widgets inside WKWebView, WebKitGTK and WebView2: not driven here.
- **Mouse selection and ⌘C/⌘V** through the Edit menu: not exercised, to keep the user's clipboard untouched.
- **ghostty-web's roadmap** for the kitty protocol, viewport stickiness and selection. Re-test at its next release; the swap is one file.
- **Grapheme widths in xterm.js** with `@xterm/addon-unicode-graphemes`: does it match what Rex (Ghostty's VT) thinks a cell is? A mismatch shifts Claude's cursor.
- **Ownership:** every kept-alive pane takes ownership of its block and sets its size, so with Rex.app open on the same agent, the last to attach wins (as in P12). Should hidden panes go read-only and take ownership only when shown?
- **Many agents:** the spike's activity heuristic keeps one read-only stream per session. With daemon state that goes away, but the cap on kept-alive panes still needs a number (WebGL contexts are limited to ~16 per page).
