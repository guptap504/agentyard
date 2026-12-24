# The desktop app, on MyGo

agentyard's desktop app drawn natively with [MyGo](https://github.com/egoist/mygo). It replaces `gui/` (Wails and React), which stays until this one does everything it does.

- `core/`: the app without a UI: the daemon, snapshots, files, git, canvas, updates. What `gui/`'s Service did.
- `ui/kit/`: buttons, fields, menus, dialogs, icons and the theme, in the app's design.
- `ui/shell/`: the window, sidebar, tabs, routes, shortcuts and toasts.
- `ui/<feature>/`: one package per feature. They import `core` and `kit`, never each other: the shell joins them.
- `term/`: the terminal on Ghostty, and its attach to a Rex window.
- `third_party/mygo/`: MyGo with our patches (its PATCHES.md).
