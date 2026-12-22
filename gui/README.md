# agentyard desktop app

A Wails v3 app: a sidebar of agents, each agent's Rex windows as tabs, and a live terminal (wterm with Ghostty's core in WebAssembly; spike P18) per window. It also has Messages (the tasks agents send each other and the ones you send them, each opening to its whole message and reply, with accept/approve and removal), Activity (the daemon's progress and the audit log), Peers, Machines (other computers over ssh: add, update, remove), add-project (here or on a linked machine, with a folder browser for it), add-orchestrator (its projects, agent, model and sandbox) and per-agent settings (read and saved on the agent's own machine). It drives the daemon through the same code as the CLI (`internal/ui` is the contract; `internal/cli/gui.go` and `internal/cli/uibackend.go` implement it), so it adds no second way of doing anything.

This is its own Go module (`replace github.com/guptap504/agentyard => ../`), so cgo and Wails stay out of the CLI. `go test ./...` at the root doesn't build it.

## Build

```sh
make gui        # from the repo root: bin/agentyard.app on macOS (the CLI inside), bin/agentyard-gui elsewhere
```

It needs Node (npm) for the frontend. `make gui` installs `wails3` v3.1.0 into `gui/.bin` the first time (never globally), generates the TypeScript bindings, builds the frontend and the binary, and on macOS assembles and ad-hoc signs the bundle.

The app starts the daemon with the agentyard CLI. It looks for it in this order: `$AGENTYARD_BIN`, then beside its own executable (the bundle's `Contents/MacOS/agentyard`), then `../../bin/agentyard` (a dev build in `gui/bin`), then `PATH`. It compares the daemon's build with that CLI's, and offers a restart when the daemon is older (agents keep running). `AGENTYARD_HOME` and `AGENTYARD_REX_SERVER` work as they do for the CLI.

## Layout

- `main.go`: the app, the window, the menu (whose shortcuts send `nav` events to the page), and the `term` stream handler.
- `service.go`: the bound service. It polls a snapshot once a second and pushes it as `snapshot` when it changed, along with `agent-done`, `agent-blocked` and `task-held`, and forwards the daemon's progress as `progress`. It also exposes every action (start, stop, accept, peer, add, settings…) and the terminals.
- `titlebar.go`: the room the window's own buttons take at the top of the page (macOS's, read from the window: none in full screen, nor under Windows' and Linux's system title bars). The page asks for it on load and resize and gets `titlebar` on full screen and the like, and lays its top bar out with it (`lib/titlebar.ts`, `index.css`: `--titlebar-*`, `--topbar-*`).
- `term.go`: one Rex window shown in the app. It's a `rexattach.Attach` with `NoDetach` (every key goes to the program) whose output reaches the page over a Wails stream, coalesced up to 256 KB a frame. The page types into the same stream. It holds the block (`Options.Own`) only while its pane is on screen: holding is what tells the daemon you're at that pane (inbound `auto` / `ask`), and a terminal kept alive off screen shouldn't hold back an agent's tasks.
- `frontend/src`:
  - `lib/store.ts`: the state and navigation.
  - `term/host.ts`: the panes. Up to 8 are kept alive, least recently shown closed first, and only the pane on screen sets the window's size.
  - `lib/keys.ts`: shortcuts. ⌘ chords on macOS, Ctrl+Shift elsewhere, so no Ctrl key is taken from the terminal.
  - `components/`, `views/`: shadcn on Base UI.

## Shortcuts

| macOS | Linux, Windows | |
|---|---|---|
| (menu) | (menu) | **Check for Updates…**: agentyard › Check for Updates on macOS, Help › Check for Updates elsewhere, and in ⌘K; restarts into a downloaded update when one is ready |
| ⌘/ | Ctrl+Shift+/ | every shortcut, in one sheet (also Help › Keyboard Shortcuts) |
| ⌘L | Ctrl+Shift+L | go to an agent (type to find a window too) |
| ⌘K | Ctrl+Shift+K | commands: the agent in view's actions, views, add a project or machine, delivery, the daemon |
| ⌘J | Ctrl+Shift+J | the next agent that needs you |
| ⌘↓ / ⌘↑ | Ctrl+Shift+↓ / ↑ | next / previous agent |
| ⌘1–9, ⌘→ / ⌘← (or ⌘⇧] / ⌘⇧[) | Ctrl+Shift+1–9, → / ← (or ] / [) | window N; next / previous tab (the agent, its canvas and editor when open, its shells) |
| ⌘T | Ctrl+Shift+T | a new shell in the agent's VM |
| ⌘W | Ctrl+Shift+W | close the shell tab on screen (not the agent's own window), the canvas (its drawing stays), or the editor's file on screen |
| ⌘S | Ctrl+S | save the file in the editor |
| ⌘⌫ | Ctrl+Shift+` | back to where you were |
| ⌘⇧A, ⌘⇧M, ⌘⇧E, ⌘⇧P, ⌘⇧H | Ctrl+Shift+A, M, E, P, H | the top bar's views: Agents, Messages, Activity, Peers, Machines (again: back to Agents) |
| ⌘N | Ctrl+Shift+N | add a project |
| ⌘B | Ctrl+Shift+B | the sidebar |

## Developing

```sh
cd gui/frontend && npm run build:dev && cd .. && go build -tags debug -o bin/agentyard-gui-debug .
AGENTYARD_HOME=/tmp/e2e-sm AGENTYARD_REX_SERVER=unix:///tmp/e2e-rex/rx.sock AGENTYARD_GUI_DEBUG_SOCK=/tmp/sm-gui.sock bin/agentyard-gui-debug
curl -s --unix-socket /tmp/sm-gui.sock -X POST --data-binary '__sm.getState().snap.agents.map(a=>a.state)' http://x/eval
```

The debug build (`-tags debug`, `debug.go`) serves a socket where POST `/eval` runs a JS expression in the window and answers with its JSON value. Non-production frontend builds expose these to it (`src/debug.ts`):
- `__sm`, the store;
- `__smSvc`, the service;
- `__smTerms()`, each pane's state and on-screen text;
- `__smErrors`;
- `__smFocusLog`.

On macOS it also serves:
- POST `/snap` with a file path: writes the page as WebKit renders it, a PNG, or a JPEG 1600 px wide for a path ending in `.jpg` (video frames). It needs no Screen Recording permission. The first call also keeps the page drawing while the window is behind others, so terminals and animations don't pause.
- GET `/lights`: where macOS draws the window's buttons.

To record, run the debug binary inside an app bundle with its own identifier (copy `build/darwin/Info.dev.plist` and change `CFBundleIdentifier`), so it isn't mistaken for your installed app.

Production builds contain none of this. Use `e2e/setup.sh` for a throwaway home and Rex server, never your own. `AGENTYARD_GUI_DEVTOOLS=1` opens the inspector.

After changing a bound method: `.bin/wails3 generate bindings -clean=true -ts -i`.
