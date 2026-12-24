// Package launcher is a panel over every app that goes to an agent: its
// shortcut shows it, wherever the user is, while agentyard runs.
//
// STUB. It must provide, from Start: the global shortcut
// (App.Sys.GlobalShortcut) as App.Launcher says, let go while App.Recording,
// with App.LauncherError saying why it couldn't be had; and the panel, made of
// switcher.Pick(…).Show, whose Choose is App.Go.
//
//   - Start from MyGo's examples/launcher: Panel, Hidden, Frameless, a panel
//     that hides instead of closing but when the app quits, on Escape and when
//     the user goes elsewhere. Not its tray icon and accessory policy: agentyard
//     is an ordinary app, with no start at login.
//   - Put the panel behind an interface: tests make no window, and
//     nativetest.Fake.Press presses the shortcut.
//   - No InstalledApps, no LaunchApp.
package launcher

import (
	"github.com/guptap504/agentyard/desktop/ui/app"
)

// New is the feature.
func New(a *app.App) app.Feature { return app.Feature{Name: "launcher"} }
