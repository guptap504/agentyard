# Building a feature

Read your package's doc comment first: what it must provide, and the React files it replaces. Keep today's words and behaviour. Then `core/core.go`, `ui/app/feature.go` and `ui/kit`.

## A feature
- One package, one constructor, `New(a *app.App) app.Feature`, listed in `ui/features`. Edit only your package. Features never import each other: they reach each other through the request signals in `app.App` (`AddProject`, `AgentSettings`, `AddMachine`…). A dialog opens on its signal and sets it back as it closes.
- A machine's page (`app.ShowMachine`) is made of entries (`app.MachineViews`), each drawn by the feature that has it in `MachinePages`, for the machine it's given ("" this computer). What one machine has is never another's: keep its state by machine.
- If `core`, `kit`, `app` or `shell` lacks something, add it there small, with a test; others use those files too.
- Forms shared by `add` and `agent` go in `ui/forms`, which `add`'s author makes.

## State and calls
- Read state in a binding (`func() string { return a.Snap.Get()… }`, `app.OfAgent(a, addr, …)`, `a.Tabs(addr)`); in handlers use `Peek`, `PeekAgent`, `PeekTabs`.
- `core` blocks: never call it in a view or handler. `a.Act("Stopping web", func() error {…})` shows a failure as a toast. `a.NewCall()` has `Busy` and `Err` for a form (`kit.BusyButton`, `kit.ErrorBox`). `app.NewLoad(a, fetch)` is a value read off the main thread. `app.Go` is what they're made of; from a goroutine of your own use `a.Post`.
- Toasts float over the view and move nothing. A page that scrolls is `kit.Page` (`kit.ListPadding` for a list), so that its end can be scrolled out from under them; a bar of controls at the window's bottom is marked with `kit.Foot`, and they stay above it.
- Core's events: `app.On(a, func(e core.TaskHeld) {…})` in `Start`.
- An error shows where the user acted. Say what failed and what to do. No harness names: ask `core.Machine`. Isolation and the login's source are always shown.

## Dialogs, commands, keys
- Forms: `kit.Dialog{…}.Show(open)` or `.Sheet(open)`. `Keep` guards what's typed: a click beside a sheet closes it, so one with a form needs it. `Of` says what a sheet is of, where a click in its list may have it be of another.
- Destructive: `a.Confirm(app.Confirm{Title, Body, Action, Danger: true, Run})`, the system's dialog; Cancel is the default.
- Palette: `Feature.Commands`, with stable IDs. Menus: `Feature.AgentMenu`, `el.ContextMenu(kit.Menu(items))`.
- A terminal and the editor keep Tab. The keyboard leaves them by `keys.Controls` (to the sidebar's button, the window's first stop of Tab) and by `keys.Notices` (to the messages in the corner): whatever can be pressed must be reached by Tab from one of those, which the crawler checks (`tabs` in `uitest/monkey/crawl_test.go`). What takes the keyboard takes it once: never after each frame.
- App shortcuts are in `ui/keys` (both platforms, never Ctrl+letter off macOS: shells need them). Do one with `Feature.Keys` or a pane's `Do`. List your own keys in `Sheet`. Whatever takes keys (editor, web view) calls `a.Key(mods, key)` first.
- Notifications are the shell's, for blocked, failed and held tasks only. The rest is in Activity.

## Native first
Use MyGo's own plugins and `docs/ui` components before writing one; name a new plugin in your report. Use native APIs through `a.Sys` (`native.System`), so that tests use its fake:
- Pickers, save and confirmations are the system's; menus too. No tray icon, no start at login. One global shortcut only, the launcher's.
- Links and paths that an agent or a program wrote: `a.Follow(core.Link{Agent, Text, Dir}, core.Click)`, nothing else. It opens web pages, mail, files, folders and the editor, asks before another app's link, and says why when nothing opens. Say whose text it is: a path in a sandbox or on another machine isn't this computer's. A terminal's finds them by itself (`desktop/term`), a web view's go through `a.PageLink`, which asks first. `a.OpenLink` is for addresses of our own.
- Never `OpenPath`, `LaunchApp` or `LaunchExecutable` outside `core/open.go`: it could run a program, which Follow shows in its folder instead.
- `a.Sys` works on this machine only. For an agent elsewhere hide Reveal and the like (`app.Host(x.Card) != ""`); don't guess a local path.
- Trash only where today's app deletes. No `mygo.Secrets`: logins and keys stay with the daemon and each harness.
- Mac permissions: Screen Recording and Accessibility only, guided by `core.GuideMac` on the user's click.
- Markdown from agents loads no remote images; its links, and the paths in its code, go through `a.Markdown`, which completes its options.
- Nothing runs while idle: no timers or animations that go on (`TestIdleDrawsNothing`).

## Examples to start from
In `$(go list -m -f '{{.Dir}}' github.com/egoist/mygo)/examples`; don't rewrite what works.
- shell: `vibrancy` (hidden title bar, sidebar material, sliding), done.
- editor: `code-editor` (DiffBase for change marks, DiffState split and unified, Markdown live preview, soft wrap, status bar), `text-buffer` (large files).
- messages: `markdown-chat` (`markdown.Stream`, a list that follows its end only while the end shows).
- canvas, results: `embed-webview` (menus and dialogs over a web view).
- launcher: `launcher` (a panel that hides instead of closing, except when quitting).

Don't copy: `launcher`'s tray icon and accessory policy; `terminal`'s shell (ours attaches to Rex); `mygo.NewDocuments` from `documents` (it reads and writes local files, ours go through the daemon); DiffState's `HunkActions` in the git pane, unless it stays within today's rule (writes only while the agent is idle, under the git lock).

## Test
```go
r := uitest.New(t)                 // the whole app on a fake daemon and system
r.Go("api")                        // coretest.Sample: lead web api docs billing mobile infra@devbox etl@devbox
r.Click("Restart")
r.Called("Restart api")            // what the daemon was asked
r.Press(keys.Palette); r.Has("Keyboard shortcuts")
r.Shots("restart")                 // AGENTYARD_SHOTS=<folder>: light and dark. Look at them.
```
- Put tests in `package <name>_test`. `r.Daemon.Fail("Stop", err)`, `.Hold("Add")`, `.Update(func(m) …)` then `r.Refresh()`; `r.Sys` has what was asked, opened and notified.
- Tests open nothing real: no dialog, notification, browser, shortcut or sleep hold.
- `uitest.New` fails a test that reads a signal outside a binding or writes one while a view is made.
- `make desktop-check` before you commit. `make desktop-run` for the real app on its own mesh. `go build -tags e2e` adds MyGo's automation plugin (`MYGO_AUTOMATION=<socket>`), and a window that never takes focus.

## Bugs and unsaved text
- A panic ends its part, not the app: it goes to `bugs.log` in the app's folder and the user is told. `App.Part` shows a fallback in a part's place, `App.Overlay` closes a dialog; the shell puts them around all of a feature's parts. `uitest` fails a test on any panic unless it asks for `CatchBugs`.
- A failure or a panic can be reported from its message (`a.ReportProblem`, package `problem`): `a.Fail` and `App.Part` do so by themselves. Word an error so that it can be found in the source by its fixed part.
- Start goroutines with `app.Go` or `app.Act`; in `core` and below with `crash.Go`, `crash.AfterFunc` or, for a loop that must go on, `crash.Keep`. A plain `go` that panics ends the app. Unlock with `defer` where a panic could come between.
- A dialog's request signal belongs in `App.Requests`, or it can't be opened again after a bug. One that's the feature's own (the question before an agent is removed) goes in the feature's `Asks`: left out, a dialog that breaks leaves it asked for, and it shows over the next dialog (`TestBrokenRemoveIsntAskedStill`).
- Text the user could lose has a copy in `recovery` (the editor's does). Never log text.

## MyGo pitfalls
- A view function runs once. What changes is a `func()` value, `ui.Show`, `ui.For`, `ui.DynamicOn` (made again when its key changes) or `s.Dynamic`. Elements can't be made in handlers.
- Never write a signal in a view's body, `NewMemo` or `Effect`: use `ui.Watch`, a handler or `a.Post`.
- `ui.AfterFrame` runs after every frame, for as long as what made it lasts; made in a handler, which belongs to nothing, for as long as the window does, and each click adds one. MyGo has no form of it that runs once. To scroll to, or do anything else to, what a handler or a `Watch` just changed, once it's laid out: `kit.NextFrame(fn)`. To give a new view the keyboard: `a.TakeFocus`. Nothing else calls `ui.AfterFrame` (`TestAfterFrameIsNextFrames`). The same holds for a `ui.Watch`, `ui.Effect` or `ui.OnFrame` loop made in a handler: nothing ends it.
- An element (`ui.Element`, a `*ui.Context`) kept in a field of something that outlives the window (a form, a feature, the shell, `App`) holds the whole window after it closed: its elements, texts and pictures. Let go of it in `ui.OnCleanup`, as `Form.spot` does. `TestClosedWindowIsLetGo` closes a window after each of a list of things done in it: add yours to the list. `TestSoak` (`AGENTYARD_SOAK=20m`, in `uitest/monkey`) is one app through the monkey's steps for as long as you give it, with the heap and the closed windows still held printed as it goes.
- `For` keys: a row is kept while its key is the same, so read what changes in bindings, or put it in the key.
- `ui.NewSignal` skips equal values; a slice or map needs `ui.NewSignalFunc(v, nil)` (always tells) or an equality.
- `Placeholder`, `Label` and `Style` return `ui.Element`: call them as statements to keep a `*ui.TextInputElement`.
- An empty `ui.Text` still takes a line and its gap; use `ui.Show`.
- A modal dialog holds the window's shortcuts; give its panel `OnKey` if one must work there.
- A native menu's accelerator runs before a text field sees the key: `keys.Map.Accelerator` is "" for those a field keeps, and on macOS for those the canvas keeps (`keys.PageKeeps`: Find, and the text's size, which zoom the drawing there).
- `Hidden` keeps contents alive (terminals, editors); `Show` frees them.
- Contents under a shrinking row need `MinWidth(0)`, or they push the rest out.
- `Dialog.*` blocks, and the updater's callbacks are on the main thread: neither belongs in a view.
- The automation plugin's screenshots leave out the sidebar's material; `screencapture -l <window>` has it.
- On macOS a menu item's `Badge` is part of its title: the automation tool finds only items without one.
