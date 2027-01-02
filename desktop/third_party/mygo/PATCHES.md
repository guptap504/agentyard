# agentyard's copy of MyGo

[MyGo](https://github.com/egoist/mygo) v1.0.0-beta.20 (MIT, `LICENSE`), the parts `keep.txt` lists, with the patches below. Our lines say `(agentyard)`; every patch as a diff: `./import.sh v1.0.0-beta.20 -diff`. The app and `go tool mygo` both build from here.

`keep.txt` keeps the packages the app uses, the terminal's tests, and the CLI with its packaging and update code. One line there adds a package or plugin back; run `import.sh` as in "A new version".

## The patches

| | Why | Where | Drop it when |
|---|---|---|---|
| Restore | Rex starts an attach with a Ghostty snapshot, which has the images, scrollback and modes that a repaint as text lacks. Adds `Restore`, `EncodeSnapshot` (for tests) | `plugins/terminal`: `terminal.go`, `internal/vt/{agentyard,terminal,lib}.go` | MyGo restores snapshots |
| Animations, relative images | libghostty-vt leaves an animation's clock to its host; an image relative to a placeholder cell wasn't drawn | `plugins/terminal`: `images.go`, `view.go`, `internal/vt/agentyard.go` | the kitty cases `animation` and `relative` pass without it |
| Same z | Of two images at one z, the lower id is below, by the protocol | `plugins/terminal/images.go` | the case `the same z` passes without it |
| `NoReplies` | Rex answers programs' queries; a second answer would reach the program as typed. It covers every query we know, so there is no filter of the bytes | `plugins/terminal`: `terminal.go`, `paste.go` | MyGo has such an option |
| `Hold`, `SetNoClipboardWrite`, `KittyKeyboardFlags` | The view waits for the redraw of a resize; a hidden terminal writes no clipboard; Shift+Enter depends on the keyboard protocol | `plugins/terminal/terminal.go` | MyGo has them |
| The library | A newer libghostty-vt (below); found beside the app only, never downloaded by it, refused when its hash isn't the manifest's | `plugins/terminal`: `mygo-plugin.json`, `library.go`, `internal/library`, `docs/plugins/terminal.md` | MyGo ships a Ghostty with the functions of `internal/vt/agentyard.go` (the hash check is worth keeping) |
| F10 (Windows) | F10 opened the window's menu after the program took it, and the menu ate the next key | `internal/windows/surface.go` | F10, then a letter, reach a program |
| Dead keys (Windows) | An AltGr dead key sent ESC and the base key before it composed | `internal/windows/surface.go`, `internal/platform/surface.go`, `ui/textinput.go` | AltGr+dead key, then a letter, gives one character |
| A page's keyboard | A page (the canvas) that had the keyboard kept it under a dialog over it: the palette took no letter, and not Escape. The keyboard now follows the focus, there and back. A page given the focus while it was still out of the window (a tab shown again) left the keyboard with nothing on macOS: it's given once the page is on screen | `ui/webview.go`, `ui/tester_platform.go`, `internal/darwin/window.go` (`Focus`), `internal/platform/surface.go`, `internal/{linux,darwin,windows}/webview*.go` | the test in `apptest/agentyard_test.go` passes without it |
| A press on a hosted view | The content heard of a press on a page, not of one on a native module's view (`ui.NativeView`, the browser's pages): a popover stayed open over it, and the focus where it was | `internal/darwin/webview.go` (`foreignPressed`) | a press on a `NativeView` closes a popover |
| `executable` | MyGo names the app's program after the app; ours is `agentyard-gui`, as `agentyard` beside it is the command. On Linux the window's class stays the app's name, `agentyard`, which the desktop entry says | `cmd/mygo`: `config.go`, `build.go`, `bundle.go`, `updates.go`, `resources.go`, `winres.go`, `installps1.go`; `docs/configuration.md` | MyGo has such an option |
| `customCloseApp`, `customUnCloseApp` | The Windows installer ended every program of the app's folder, the daemon and agents' too | `cmd/mygo/nsis.go`, `docs/distribution.md` | MyGo has such hooks |
| `QuitEvent.Relaunching` | "Relaunch Now" after an update, held back to ask about unsaved files, then only quit | `events.go`, `app.go` | MyGo says so |
| `ui.OnPanic`, `ui.Catch` | A panic of an event handler, a timer, a drawing or a menu ended the app; `Errored` takes only the reactive graph's. With `OnPanic` set the app hears of it and goes on, and one in drawing or laying out shows the fallback of the `Errored` around it. Not set, nothing changes. A terminal's locks aren't left held (`caught.Mutex`) | `ui`: `onpanic.go`, and where it's called: `engine.go` (`handle`, `frame`), `window.go`, `afterframe.go`, `frameclock.go`, `hooks.go`, `custom.go`, `layout.go`, `table.go`, `paint.go`, `boundary.go`; `internal/caught`; `internal/reactive`: `reactive.go` (`flush`), `owner.go` (`Bounded`); `loop.go`, `events.go`, `menu.go`, `modules.go`, `window.go`; `plugins/terminal/terminal.go` (`read`, the mutexes' type) | MyGo has such a hook |
| A layer that breaks | A dialog whose contents panicked as it opened stayed, modal and empty, for good: it closes now. With `OnPanic` set, a layer hidden with an `Errored`'s content isn't laid out, and one on its way out that panics goes at once | `ui`: `layer.go` (`pushLayer`, `layersDirty`, `needsLayout`), `layout.go`, `onpanic.go` (`rests`, `throw`) | the first: MyGo closes it itself; the rest: with `OnPanic` |
| A program that runs in the previous version (Windows) | An `agentyard.exe` from before the last update refused the next one | `updater_rollback.go` | an update installs while one runs in `.mygo-previous` |
| A version undone is remembered (all) | With the app's folder read-only or full, a version that was rolled back was offered again, and nobody was told | `updater_rollback.go` | the mark has a second place |
| Resizing mid-slide | A window resized while the sidebar slid left what's beside it where the slide had been, over the sidebar | `ui/layout.go` | `TestSidebarSlidesThroughAResize` passes without it |
| Tooltips under a dialog | The tooltip of what the pointer rested on came up as a palette opened over it by its keys, over the palette | `ui/tooltip.go` | a palette opened over a resting pointer shows no tooltip without it (`TestTooltipUnderThePalette` passes either way: it no longer gets there) |
| Find of what isn't UTF-8 | It panicked, with such text selected in a file | `ui/editor/find.go` | `TestFindWhatIsNoText` passes without it |
| Long tooltips | One of a long text cut short (`TooltipTruncated`) ran off the window | `ui/tooltip.go` | `TestLongTooltip` passes without it |
| Quitting under a file dialog (Linux) | SIGTERM or a quit with the folder chooser open ended in a crash: its window went first, then GTK's dialog was cancelled. The older chooser, for GTK before 4.10, goes the same way | `internal/linux`: `app.go` (`modal.parent`, `dismissOver`, `runModalFor`), `dialog.go`, `window.go` | `TestQuitUnderAFileDialog` passes without it |
| The portal gone under a file dialog (Linux) | When the desktop portal, which shows GTK's file dialogs on most desktops, ended with one open, the dialog got no answer, and the app no input until it was quit | `internal/linux`: `app.go` (`portalGone`, `ownChooserShown`), `portal.go`, `dialog.go` | `TestPortalGoneUnderItsFileDialog` passes without it |
| Lists of a control scrolled away | A drop-down's list ran past the window's edge as the control that opened it was scrolled out of view | `ui/layer.go` | `TestDropDownStaysInWindow` passes without it |
| A window behind another | A terminal's program that asked for focus events never heard that the window lost the keyboard, and its cursor stayed solid and blinking. MyGo's tester hid it: its `SetFocused` took the focus off the element, and gave it back under a dialog opened meanwhile, as no real window does | `plugins/terminal/view.go`, `ui/tester.go` | `TestWindowFocusTold` and `TestFocusOfAWindowAway` pass without it |
| A tip that moves as a view is made | A dialog whose field takes the focus moved the tooltip on screen, which was reported as a signal written while a view is made | `ui/tooltip.go` | `TestTipOfAViewMade` passes without it |
| A dialog hidden with a tooltip up | Hiding an `Errored`'s content walked the list of layers while one that goes by the focus, a tooltip or a list, closed: a nil dereference on top of the bug that hid it | `ui/boundary.go` (`syncLayers`) | `TestBreaksWithATooltipUp` passes without it |
| Find and go to line | The editor's two bars were drawn over each other. The one that opens closes the other | `ui/editor/find.go` | `TestFindAndGoToLine` (`desktop/uitest/monkey`) passes without it |
| A text outlives its window | A text not on screen kept the closed window it was last in: the editor let go of some of its elements only | `ui/editor/mount.go` | `TestClosedWindowIsLetGo` (`desktop/uitest/monkey`) passes without it |
| A bar of unknown length | It repainted at the display's rate, 60 or 120 times a second, for all the minutes a template builds. 30 now | `ui/widgets.go` (`ProgressBar`) | `TestUnknownProgressRate` passes without it |
| `MenuLink` | A context menu couldn't tell which link was clicked, but with Command held | `plugins/terminal`: `terminal.go`, `view.go` | MyGo's menu tells its app the link |
| `LinkScreen.Hyperlink` | An app's `LinkAt` is asked before the terminal looks for a hyperlink (OSC 8), and couldn't tell one: a link whose text looks like a path opened the text, not its address | `plugins/terminal/links_provider.go` | `LinkAt` is told of hyperlinks, or asked after them |
| One read of the screen a frame | Every piece of a program's output had the view read the whole screen on the main thread: 2100 times a second for 60 frames under a burst. What comes after the first read waits for the frame, which starts with it | `plugins/terminal/view.go` (`View`, `lateRefresh`), `ui/tester_agentyard.go` (`Between`) | `TestOneRefreshAFrame` passes without it |
| `Rest` | The view of a tab hidden with `Hidden` read its screen for every output too, for nobody | `plugins/terminal`: `terminal.go`, `view.go` | MyGo's view rests by itself while hidden |
| `Boxes`, `PressAt`, `MenuPaths` | The monkey (`desktop/uitest/monkey`) presses everything there is, and checks what covers or cuts what | `ui/tester_agentyard.go`, a new file | MyGo's tester tells as much |
| Keys before the input method (Linux) | GTK's input method has a key first, and gives its text later or not at all. A page in the browser is to hear of the key too, before its text: a text client may have `KeyComes` | `internal/platform/surface.go` (`KeyComes`, `KeyGoes`), `internal/linux/surface.go` (`comes`), `ui/input.go`, `ui/page_agentyard.go` | MyGo tells a text client of a key before its text |
| `Context.RefreshRate` | The browser keeps its pages in step with the window's screen, whose rate only the frame clock knew | `ui/page_agentyard.go` | MyGo tells it |
| `Bitmap.UpdateBuffer`, `BufferLayouts` (Linux) | The browser's pages, drawn by another process, stay in the GPU: a DMA-BUF of BGRA is imported as MyGo does a video decoder's NV12. An app hears which GPU and layouts that takes | `ui/buffer_agentyard.go`, `ui/gpu_linux.go`; `internal/gpu/vulkan`: `buffer_agentyard.go`, `video.go` (`dmabufTexture`), `vulkan.go` (`imageTexture`) | `native.Texture` takes a DMA-BUF, as it does a texture of Direct3D |

`agentyard_test.go`, `agentyard_linux_test.go`, `ui/agentyard_test.go`, `ui/agentyard_linux_test.go`, `internal/gpu/vulkan/agentyard_test.go`, `apptest/agentyard_test.go`, `cmd/mygo/agentyard_test.go`, `internal/update/agentyard_test.go`,`plugins/terminal/agentyard_test.go` and `internal/library/library_test.go` test them; the kitty cases are in `desktop/term/kitty`.

### Left out

- What is Ghostty's or Rex's to fix, below: patching Ghostty means a fork of it.
- Windows' win32 keyboard mode after a restore: the snapshot doesn't have it, and keys fall back to the usual encoding.
- The rest of Linux's pipelines: MyGo compiles most in the background already, and none of them stopped a window in our runs.

### What stays wrong

The list in `desktop/term/kitty/cases_test.go`: Ghostty has no `f=8`, `f=16` and `e=` queries (protocol 0.50), stretches an image given both `c` and `r`, and leaves a deleted parent's children; Rex takes only PNG from files (`t=f`). MyGo opens no file a program names, and that must stay: through Rex, its server opens them, on the machine it runs on.

## libghostty-vt

Ghostty commit `22f100c6367045bb5fc86172f837047dee2f7670` (main, MIT), built on a Mac with Zig 0.17.0 by `desktop/term/natives`, which holds the commands, Zig's hashes and the commit:

    cd desktop && go run ./term/natives -record -target all -assets DIR

| | SHA-256 |
|---|---|
| darwin-amd64 | `9a65e8883e7a2c436091e6437015bd5e777b215ad8b61126f6cf50f5cd046502` |
| darwin-arm64 | `3b8f1b9bd634ae4a45d6855ce6bad74699c96cad3f0306999033ac90dcecd125` |
| linux-amd64 | `5ba5c5db6c081524062664763a8354e1f62e14e637e0a3e5a951ddf2ffc33edd` |
| linux-arm64 | `b533637d5214e3fec5617131809b7967d989436fbfe40ea2a117b241c1b31171` |
| windows-amd64 | `6494eb65a5f7be8c59da3d77ef1658a6b94e47e29c771dca4ddb069b2a4a9b55` |

A macOS library also has a hash without its signature (`unsigned`), as signing the app changes the file. There is no Windows arm64 build.

MyGo's own build of Ghostty adds fixes for five crashes. This commit has three of them; it lacks the one for a scroll that clears a full scrollback (`e257bb45`) and the one for a reflow of a row across pages (`9f5ca911`). Take a commit with both at the next build.

Two builds of the same source differ in a few bytes, so a build is recorded once and its files are published: DIR's go to the release `libghostty-vt-22f100c63670` of guptap504/agentyard, which the manifest names. `mygo build` and `go run ./term/natives` download them from there and check them; `-from DIR` does without the release. The tests need the library in the cache: run `go run ./term/natives` first.

## A new version

1. Save the patches: `./import.sh v1.0.0-beta.20 -diff > /tmp/patches.diff`.
2. `./import.sh vNEW` puts the new version here, without them. Commit it on its own.
3. `git apply -p2 --directory=desktop/third_party/mygo --reject /tmp/patches.diff`, from the repo's root; leave out what the table says can go.
4. If the new version binds a newer Ghostty (`source` in its `mygo-plugin.json`), set `commit` and Zig's version in `desktop/term/natives`, build with `-record`, and publish.
5. `go test ./plugins/terminal/...` here, `go test ./term/...` in `desktop`, and the checks below.

## To check by hand

Windows, in a terminal on a Rex window running a program that prints its keys (`cat -v` in WSL or over SSH):

- F10, then `a`: `^[[21~a`, and no menu.
- A layout with AltGr dead keys (Spanish: AltGr+4, then `n`): `ñ` alone; and a plain dead key.
- Ctrl+Shift+C and V, Shift+Insert, Ctrl+C with and without a selection; ⏺ and ✔ in the text's color; Nerd Font icons.
- An agent on a Rex on Windows (`npipe`): resize the window; the prompt stays in place. A reconnect after `wsl --shutdown` or sleep.
- `go test ./term/...` with a rex on PATH.

Linux, with cold caches (move `~/.cache/mesa_shader_cache*` and `~/.cache/mygo/vulkan` away): start the app with `MYGO_FRAME_STATS=all`; it must take keys at once, and no frame may last over 200 ms. Then open a second window, and start again with the caches warm. `go test ./term/...` with a rex on PATH.
