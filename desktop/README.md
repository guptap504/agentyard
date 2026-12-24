# The desktop app, on MyGo

agentyard's desktop app drawn natively with [MyGo](https://github.com/egoist/mygo). It replaces `gui/` (Wails and React), which stays until this one does everything it does.

- `core/`: the app without a UI: the daemon, snapshots, files, git, canvas, updates. What `gui/`'s Service did.
- `native/`: the system (dialogs, notifications, the updater, permissions) behind an interface, with a fake.
- `ui/kit/`, `ui/icon/`: buttons, fields, menus, dialogs, icons and the theme, in the app's design.
- `ui/app/`: the app's state and what a feature is (`app.Feature`).
- `ui/keys/`: the shortcuts, per platform.
- `ui/shell/`: the window, sidebar, tabs, palette, notifications and menus.
- `ui/switcher/`: the list to go to an agent, for ⌘L and the launcher.
- `ui/<feature>/`: one package per feature, listed in `ui/features`. They import `core`, `app` and `kit`, never each other.
- `uitest/`: the whole app headless, on a fake daemon and system.
- `term/`: the terminal on Ghostty, and its attach to a Rex window.
- `third_party/mygo/`: MyGo with our patches (its PATCHES.md).

Start with `ui/GUIDE.md`. `make desktop-run` runs the app on a mesh of its own; `make desktop-check` vets, tests and builds it for each platform.
