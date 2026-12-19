// Command wailsgui is spike P15: a Wails v3 desktop GUI for agentyard agents
// (Rex sessions), with an agents sidebar, window tabs and a live terminal
// (ghostty-web or xterm.js) attached through internal/rexattach.
package main

import (
	"embed"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

var mainWin application.Window

//go:embed all:frontend/dist
var assets embed.FS

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	cfg := Config{
		Rex:       os.Getenv("WAILSGUI_REX"),
		Widget:    env("WAILSGUI_WIDGET", "ghostty"),
		Transport: env("WAILSGUI_TRANSPORT", "stream"),
		Switch:    env("WAILSGUI_SWITCH", "keep"),
		Theme:     env("WAILSGUI_THEME", "dark"),
		Bench:     os.Getenv("WAILSGUI_BENCH"),
		Demo:      os.Getenv("WAILSGUI_DEMO") != "",
	}
	if cfg.Rex == "" {
		// Never the user's default Rex server: the spike only runs on a
		// throwaway one it's told about.
		log.Fatal("set WAILSGUI_REX to a throwaway Rex server (unix:///…/rx.sock)")
	}
	mesh := newMesh(cfg)
	app := application.New(application.Options{
		Name:        "agentyard",
		Description: "agentyard agents (spike P15)",
		Services:    []application.Service{application.NewService(mesh)},
		Assets:      application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		Mac:         application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	mesh.app = app
	app.HandleStream("term", mesh.streamHandler)
	app.Menu.SetApplicationMenu(appMenu(app))
	go mesh.settle()
	if p := os.Getenv("WAILSGUI_DEBUG_SOCK"); p != "" {
		go serveDebug(func() application.Window { return mainWin }, p)
	}
	if bin := os.Getenv("WAILSGUI_AGENTYARD"); bin != "" {
		go mesh.followDaemon(bin)
	}

	w, h := 1280, 800
	if s := os.Getenv("WAILSGUI_SIZE"); s != "" {
		if a, b, ok := strings.Cut(s, "x"); ok {
			w, _ = strconv.Atoi(a)
			h, _ = strconv.Atoi(b)
		}
	}
	bg := application.NewRGB(10, 10, 12)
	if cfg.Theme == "light" {
		bg = application.NewRGB(255, 255, 255)
	}
	mainWin = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "agentyard",
		Width:            w,
		Height:           h,
		MinWidth:         720,
		MinHeight:        420,
		AlwaysOnTop:      os.Getenv("WAILSGUI_ONTOP") != "",
		BackgroundColour: bg,
		URL:              "/",
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 38,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
	})
	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// appMenu is the default menu without Reload (⌘R reloads the page, which
// would drop every open terminal) and with the app's own Go menu, so its
// shortcuts are discoverable. The shortcuts themselves are caught by the
// frontend (they must win over the terminal, and work on every platform).
func appMenu(app *application.App) *application.Menu {
	m := application.NewMenu()
	m.AddRole(application.AppMenu)
	m.AddRole(application.EditMenu)
	view := m.AddSubmenu("View")
	view.AddRole(application.ResetZoom)
	view.AddRole(application.ZoomIn)
	view.AddRole(application.ZoomOut)
	view.AddSeparator()
	view.AddRole(application.ToggleFullscreen)
	if os.Getenv("WAILSGUI_DEVTOOLS") != "" {
		view.AddRole(application.OpenDevTools)
	}
	g := m.AddSubmenu("Go")
	for _, it := range []struct{ label, action string }{
		{"Command Palette  ⌘K", "palette"},
		{"Next Agent Needing You  ⌘J", "attention"},
		{"Next Agent  ⌘↓", "next-agent"},
		{"Previous Agent  ⌘↑", "prev-agent"},
		{"Next Window  ⌘⇧]", "next-window"},
		{"Previous Window  ⌘⇧[", "prev-window"},
		{"New Shell  ⌘T", "new-shell"},
	} {
		a := it.action
		g.Add(it.label).OnClick(func(*application.Context) { app.Event.Emit("nav", a) })
	}
	m.AddRole(application.WindowMenu)
	return m
}
