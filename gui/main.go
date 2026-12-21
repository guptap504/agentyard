// Command agentyard-gui is agentyard's desktop app: every agent in a sidebar,
// each agent's windows (its harness, shells) as tabs around a live
// terminal, and the mesh around them: messages between agents, approvals,
// peers, projects and the daemon's progress.
//
// It is a client like the CLI: it drives the daemon through internal/cli
// and shows Rex windows through internal/rexattach. Closing it stops
// nothing. It is its own module so Wails (and cgo) stay out of agentyard.
package main

import (
	"embed"
	"fmt"
	"os"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed all:frontend/dist
var assets embed.FS

// debugHook is set by debug.go (-tags debug only): a socket for tests.
var debugHook func(app *application.App, svc *Service, win func() application.Window)

func main() {
	svc, err := newService()
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentyard-gui:", err)
		os.Exit(1)
	}
	defer svc.close()
	app := application.New(application.Options{
		Name:        "agentyard",
		Description: aboutText(svc.upd.snapshot().Current),
		Services:    []application.Service{application.NewService(svc)},
		Assets:      application.AssetOptions{Handler: withFonts(application.AssetFileServerFS(assets))},
		Mac:         application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	svc.app = app
	app.HandleStream("term", svc.streamHandler)
	app.Menu.SetApplicationMenu(appMenu(app))
	svc.run()

	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "agentyard",
		Width:            1320,
		Height:           840,
		MinWidth:         760,
		MinHeight:        460,
		BackgroundColour: application.NewRGB(11, 11, 14),
		URL:              "/",
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 38,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
	})
	if debugHook != nil {
		debugHook(app, svc, func() application.Window { return win })
	}
	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// appMenu is the standard menu without Reload (⌘R would reload the page
// and drop every open terminal), plus a Go menu that lists the shortcuts.
// The shortcuts themselves are caught by the frontend: they must win over
// the terminal, on every platform.
func appMenu(app *application.App) *application.Menu {
	m := application.NewMenu()
	checkUpdates := func(*application.Context) { app.Event.Emit("nav", "check-updates") }
	if runtime.GOOS == "darwin" {
		// The standard app menu, with Check for Updates under About.
		am := m.AddSubmenu("agentyard")
		am.AddRole(application.About)
		am.Add("Check for Updates…").OnClick(checkUpdates)
		am.AddSeparator()
		am.AddRole(application.ServicesMenu)
		am.AddSeparator()
		am.AddRole(application.Hide)
		am.AddRole(application.HideOthers)
		am.AddRole(application.UnHide)
		am.AddSeparator()
		am.AddRole(application.Quit)
	}
	m.AddRole(application.EditMenu)
	view := m.AddSubmenu("View")
	view.AddRole(application.ResetZoom)
	view.AddRole(application.ZoomIn)
	view.AddRole(application.ZoomOut)
	view.AddSeparator()
	view.AddRole(application.ToggleFullscreen)
	if os.Getenv("AGENTYARD_GUI_DEVTOOLS") != "" {
		view.AddRole(application.OpenDevTools)
	}
	g := m.AddSubmenu("Go")
	for _, it := range []struct{ label, action string }{
		{"Go to Agent…", "agents"},
		{"Commands…", "palette"},
		{"Next Agent Needing You", "attention"},
		{"Next Agent", "next-agent"},
		{"Previous Agent", "prev-agent"},
		{"Next Window", "next-window"},
		{"Previous Window", "prev-window"},
		{"New Shell", "new-shell"},
		{"Close Tab", "close-window"},
		{"Agents", "view-home"},
		{"Messages", "view-messages"},
		{"Activity", "view-activity"},
		{"Peers", "view-peers"},
		{"Machines", "view-machines"},
	} {
		a := it.action
		g.Add(it.label).OnClick(func(*application.Context) { app.Event.Emit("nav", a) })
	}
	if runtime.GOOS == "darwin" {
		// The stock one, which macOS takes as the app's Window menu: it
		// adds Fill, Center, Move & Resize, the tiling items and the
		// window list.
		m.AddRole(application.WindowMenu)
	} else {
		// The stock Window menu binds Ctrl+W to Close on Linux and
		// Windows, which would take delete-word from every shell: this
		// one has none.
		win := m.AddSubmenu("Window")
		win.AddRole(application.Minimise)
		win.AddRole(application.Zoom)
	}
	help := m.AddSubmenu("Help")
	help.Add("Keyboard Shortcuts").OnClick(func(*application.Context) { app.Event.Emit("nav", "shortcuts") })
	if runtime.GOOS != "darwin" { // macOS has these in the app menu
		help.Add("Check for Updates…").OnClick(checkUpdates)
		help.AddSeparator()
		help.AddRole(application.About)
	}
	return m
}

// aboutText is what About agentyard says, under the name and icon.
func aboutText(version string) string {
	return "Coding agents in their own sandboxes, working together.\n\n" +
		"Version " + version + "\n" +
		"© 2026 Prashant Gupta · MIT License\n" +
		"https://prashgu.pt/agentyard"
}
