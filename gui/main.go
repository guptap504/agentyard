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
	"sync"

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
		// frameGuard: the canvas's sandboxed frame reaches the app's files,
		// never the runtime (frameguard.go).
		Assets: application.AssetOptions{Handler: withFonts(application.AssetFileServerFS(assets)), Middleware: frameGuard},
		Mac:    application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	svc.app = app
	app.HandleStream("term", svc.streamHandler)
	menu, updateMenu := appMenu(app)
	app.Menu.SetApplicationMenu(menu)
	svc.onUpdate = updateMenu
	svc.run()

	// The theme the page last had (appearance.go), so the window doesn't
	// open dark and then turn light, or the other way.
	theme := savedTheme()
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "agentyard",
		Width:            1320,
		Height:           840,
		MinWidth:         760,
		MinHeight:        460,
		BackgroundColour: windowBackground(themeIsDark(theme, app.Env.IsDarkMode())),
		URL:              "/",
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 38,
			TitleBar:                application.MacTitleBarHiddenInset,
			Appearance:              macAppearance(theme),
			// A frosted sidebar, as native apps have: the window's backdrop
			// is the sidebar material, and the page lets it show behind the
			// sidebar only (index.css, data-platform="mac"); the main pane
			// paints its own background. The frost follows the appearance
			// SetTheme gives the window.
			Backdrop:            application.MacBackdropTranslucent,
			TranslucentMaterial: application.NSVisualEffectMaterialSidebar,
		},
	})
	watchTitleBar(win)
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
// the terminal, on every platform. The func it returns keeps the Check for
// Updates item in step with the updater (Restart to Update, once one is
// downloaded).
func appMenu(app *application.App) (*application.Menu, func(UpdateInfo)) {
	m := application.NewMenu()
	checkUpdates := func(*application.Context) { app.Event.Emit("nav", "check-updates") }
	// Stop agentyard… (not Quit, which leaves agents and the daemon
	// running) asks in the app, which lists what stops.
	stopAll := func(*application.Context) { app.Event.Emit("nav", "stop-agentyard") }
	var upd *application.MenuItem
	if runtime.GOOS == "darwin" {
		// The standard app menu, with Check for Updates under About.
		am := m.AddSubmenu("agentyard")
		am.AddRole(application.About)
		upd = am.Add(updateMenuLabel(UpdateInfo{})).OnClick(checkUpdates)
		am.AddSeparator()
		am.AddRole(application.ServicesMenu)
		am.AddSeparator()
		am.AddRole(application.Hide)
		am.AddRole(application.HideOthers)
		am.AddRole(application.UnHide)
		am.AddSeparator()
		am.Add("Stop agentyard…").OnClick(stopAll)
		am.AddRole(application.Quit)
	} else {
		// Linux and Windows have no app menu: File has Stop agentyard…
		// beside Quit. Not the Quit role, whose Ctrl+Q a shell would lose
		// (as the Window menu leaves Ctrl+W).
		file := m.AddSubmenu("File")
		file.Add("Stop agentyard…").OnClick(stopAll)
		file.AddSeparator()
		file.Add("Quit (agents keep running)").OnClick(func(*application.Context) { app.Quit() })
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
		upd = help.Add(updateMenuLabel(UpdateInfo{})).OnClick(checkUpdates)
		help.AddSeparator()
		help.AddRole(application.About)
	}
	var mu sync.Mutex
	shown := updateMenuLabel(UpdateInfo{})
	return m, func(u UpdateInfo) {
		l := updateMenuLabel(u)
		mu.Lock()
		defer mu.Unlock()
		if l != shown {
			upd.SetLabel(l)
			upd.SetEnabled(u.State != "installing")
			shown = l
		}
	}
}

// updateMenuLabel is the menus' update item: Restart to Update once an
// update is downloaded, as in ⌘K (its click does what Check for Updates
// does then: restart into it), Installing while it's swapped in, else
// Check for Updates.
func updateMenuLabel(u UpdateInfo) string {
	switch u.State {
	case "ready":
		return "Restart to Update to " + u.Latest
	case "installing":
		return "Installing " + u.Latest + "…"
	}
	return "Check for Updates…"
}

// aboutText is what About agentyard says, under the name and icon.
func aboutText(version string) string {
	return "Coding agents in their own sandboxes, working together.\n\n" +
		"Version " + version + "\n" +
		"© 2026 Prashant Gupta · MIT License\n" +
		"https://prashgu.pt/agentyard"
}
