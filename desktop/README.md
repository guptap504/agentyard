# The desktop app, on MyGo

agentyard's desktop app, drawn natively with [MyGo](https://github.com/egoist/mygo). Since 0.9.0 it is the only one: the app before it (`gui/`, on Wails and React) was removed from the repository with that release.

- `core/`: the app without a UI: the daemon, snapshots, files, git, canvas, updates.
- `native/`: the system (dialogs, notifications, the updater, permissions) behind an interface, with a fake.
- `ui/kit/`, `ui/icon/`: buttons, fields, menus, dialogs, icons and the theme, in the app's design.
- `ui/app/`: the app's state and what a feature is (`app.Feature`).
- `ui/keys/`: the shortcuts, per platform.
- `ui/shell/`: the window, sidebar, tabs, palette, notifications and menus.
- `ui/switcher/`: the list to go to an agent, for ⌘L and the launcher.
- `ui/<feature>/`: one package per feature, listed in `ui/features`. They import `core`, `app` and `kit`, never each other.
- `uitest/`: the whole app headless, on a fake daemon and system. `uitest/monkey` tries to break it: random steps from a seed (`AGENTYARD_MONKEY=10m go test ./uitest/monkey -run 'Monkey$' -v`; `-seed N` replays one), everything there is to press on every screen (`AGENTYARD_CRAWL=30m … -run Crawl`), and the real app and daemon (`-run Real`, see `real_test.go`).
- `web/`: a page in a web view, shut in: what agents publish (`ui/results`, `make results-check`), and the canvas: `ui/canvas/page/` (Excalidraw, built by Node with `make canvas`) goes into `ui/canvas/built/`, which the app embeds; `make canvas-check` runs it in the real web view.
- `term/`: the terminal on Ghostty, and its attach to a Rex window.
- `packaging/`, `mygo.json`: the installers and updates, below.
- `third_party/mygo/`: MyGo with our patches (its PATCHES.md).

Start with `ui/GUIDE.md`. `make desktop-run` runs the app on a mesh of its own; `make desktop-check` vets, tests and builds it for each platform.

## Installers and updates

```sh
cd desktop
go run ./packaging build -version 0.9.0 -platform darwin/arm64   # or all
```

leaves the installers in `dist/release` (macOS needs a Mac, Windows `makensis`). With `AGENTYARD_SIGNING_KEY`, a base64 ed25519 seed, it signs the updates too; `.github/workflows/release.yml` does so for a tag `v<version>` and publishes the release.

For Windows it also builds the browser's engine, the one part with cgo, and downloads Zig (pinned, 54 MB, into the user's cache) as its C compiler. `ZIG=<path>` uses one that's there.

- The app reads `update-<platform>.json` of the repository's latest release, and takes only what the release key signed. Every other release there (the terminal's libraries) must be a pre-release, so that the latest is always the app's. Checking for pre-releases sees tags `v<number>…` alone.
- The app's program is `agentyard-gui` and the command `agentyard` beside it, at the paths the app before 0.9.0 had: the daemon, agents and people's PATH use them. `agentyard-browser` (`.dll` on Windows) is there too, which runs the browser pane's engine; the engine itself (Chromium, 105 MB on macOS, 145 on Windows, 260 to 320 on Linux) is downloaded when the browser is first used, into the agentyard home.
- An update leaves the daemon and agents running; the new app's first start replaces the daemon. A version that ends before its window shows is undone at the next start.
- macOS: without a Developer ID the signature is ad hoc, new with each version, so macOS asks again for Screen Recording and Accessibility after each update. `AGENTYARD_CODESIGN_IDENTITY` signs with a certificate instead; one that stays the same keeps them.
- Windows: `packaging/windows/test.ps1` tests the setup and updates on a real PC, with what `test-build.sh` makes.
- Microsoft Store: `go run ./packaging store -version 0.9.0` makes the package's folder in `dist/store`, and on Windows `packaging/windows/store/pack.ps1` the `.msix`; `test.ps1` beside it tests one. `.github/workflows/store.yml` does all of it for a tag. [docs/microsoft-store.md](../docs/microsoft-store.md) has the rest.
- Linux: the AppImage installs itself in `~/.local/share/agentyard/app` and runs from there. It needs glibc, so it doesn't run on Alpine.
- Linux: Chromium's sandbox needs user namespaces, which Ubuntu gives only programs that an AppArmor profile names. The browser pane then says what an administrator can run, and shows no page without the sandbox. `make browser-check FRAMEWORK=<home>/runtime/browser/<version>/Chromium` tests the engine and the pane on a computer.
