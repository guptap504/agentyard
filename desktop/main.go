// Command agentyard-desktop is agentyard's desktop app: every agent in a
// sidebar, each one's windows as tabs, and the mesh around them.
//
// It's a client like the CLI. It drives the daemon through package core, and
// closing it stops nothing: agents and the daemon run on.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/browser"
	"github.com/guptap504/agentyard/desktop/bugs"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/recovery"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/features"
	"github.com/guptap504/agentyard/desktop/ui/shell"
	"github.com/guptap504/agentyard/desktop/web"
	"github.com/guptap504/agentyard/internal/browsercheck"
	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/store"
)

// quiet is set by the end-to-end tests' build (e2e.go).
var quiet bool

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "agentyard:", err)
		if !quiet { // started from a launcher, nobody sees the line above
			say("agentyard can't start: " + err.Error())
		}
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) == 2 && os.Args[1] == native.HoldLidArg {
		return native.HoldLid()
	}
	mygo.App.SetName("agentyard")
	mygo.App.SetVersion(cli.Version)
	// Another folder for the app's own state (window, preferences, the
	// updater's), for a second copy beside the installed app. The mesh's is
	// AGENTYARD_HOME.
	if dir := os.Getenv("AGENTYARD_APP_DIR"); dir != "" {
		mygo.App.SetPath(mygo.PathUserData, dir)
		logs := filepath.Join(dir, "logs")
		if err := os.MkdirAll(logs, 0o700); err != nil {
			return err
		}
		mygo.App.SetPath(mygo.PathLogs, logs)
	}
	if ran, err := runInstalled(); ran || err != nil {
		return err
	}
	// Now, not in App.Run: a version that fails before it is undone too.
	mygo.Updater.JudgeStart()
	if !mygo.App.RequestSingleInstanceLock() {
		return nil // the running one comes to the front
	}
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return err
	}
	host := &shell.Host{Quiet: quiet}
	c, err := core.NewHost(native.New(host.Window), dir, func() { mygo.App.Quit() })
	if err != nil {
		return err
	}
	defer c.Close()
	pages, err := web.Maker(host.Window)
	if err != nil {
		return err
	}
	log := bugs.Open(dir, cli.Version)
	var a *app.App
	engine := browser.New(browser.Options{
		Program: browsercheck.Program, Framework: func() (string, bool) {
			dir, _, ok := c.BrowserInstalled()
			return filepath.Join(dir, browsercheck.Framework), ok
		},
		Ads:     func() (string, []string) { return c.AdBlocker(), c.Ads().Allowed },
		Install: c.InstallBrowser, Data: c.BrowserDir(), Window: host.Window,
		Post: func(fn func()) { a.Post(fn) },
	})
	a = app.New(app.Options{Core: c, Engine: engine, Bugs: log, Recovery: recovery.Open(dir), Terminal: newTerminal, Web: pages, Wake: host.Wake, ToFront: host.ToFront, Quit: func() { mygo.App.Quit() }})
	a.Features = features.All(a)
	sh := shell.New(a)
	defer sh.Close()
	defer a.Close()
	if engine != nil {
		defer engine.Close()
	}
	defer a.Quitting(true) // however it ends; a quit dropped what may go

	native.UseUpdater()
	store.RestartAfterUpdate()
	mygo.App.OnSecondInstance(func([]string, string) {
		host.ToFront()
		go c.StartedAgain()
	})
	mygo.App.OnNotificationClick(func(id string) { a.Post(func() { a.Go(shell.TargetOf(id)) }) })
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		again := mygo.App.Quit
		if e.Relaunching { // into an update
			again = func() { mygo.App.Relaunch() }
		}
		how := "quit"
		if e.Relaunching {
			how = "quit, to start again"
		}
		if e.SessionEnding { // no time to ask as the system shuts down
			log.Ended("the system shut down or logged out")
			a.Quitting(true)
			return
		}
		may := false
		if ui.Catch(func() { may = a.MayQuit(again) }) != nil {
			log.Ended(how)
			a.Quitting(true) // it can't ask: the text is kept for the next start
		} else if may {
			log.Ended(how)
			a.Quitting(false)
		} else {
			e.PreventDefault()
		}
	})
	if runtime.GOOS == "darwin" {
		// As Mac apps do, it stays without a window: the Dock icon, a
		// notification and the launcher bring one back. Elsewhere nothing
		// would show that it still runs.
		mygo.App.OnWindowAllClosed(func() {})
		mygo.App.OnActivate(func(visible bool) {
			if !visible {
				host.Reopen()
			}
		})
	}
	mygo.App.WhenReady(func() {
		last := log.Fatal()
		log.Began(last != "")
		host.Ready(a, sh)
		a.LastCrash(last)
		a.Start()
		c.Run()
	})
	if err := mygo.App.Run(); err != nil {
		log.Ended(err.Error())
		return err
	}
	log.Ended("quit")
	return nil
}
