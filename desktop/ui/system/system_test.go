package system_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/progress"
)

const up = "daemon running · up 3 h"

func TestDaemonsMenu(t *testing.T) {
	r := uitest.New(t)
	r.Has(up)
	pick := func(item ...string) {
		t.Helper()
		if err := r.Tester.Click("Menu"); err != nil {
			t.Fatal(err)
		}
		if err := r.ChooseMenuItem(item...); err != nil {
			t.Fatal(err)
		}
		r.Settle()
	}
	r.App.Show(app.View{Kind: app.Background})
	r.Settle()
	r.Has("Daemon running · up 3 h.")
	r.Shots("settings-background")
	r.Click("Pause all delivery")
	r.Until("the pause", func() bool { return r.HasText("Delivery paused") })
	r.Shots("system-paused")
	r.Has("Delivery is paused")
	r.Click("Resume all delivery")
	r.Until("the pause to end", func() bool { return !r.HasText("Delivery paused") })
	r.Click("Restart the daemon")
	r.Settle()
	r.Called("Pause", "Resume", "RestartDaemon")
	pick("Settings…")
	r.Until("where they were left", func() bool { return r.App.View.Peek().Kind == app.Background })
	r.Click("General")
	r.Click("Dark")
	if got := r.App.Theme.Peek(); got != "dark" {
		t.Errorf("theme %q", got)
	}
	r.Click("Dark terminal in light mode")
	if !r.App.TermDark.Peek() {
		t.Error("the terminal doesn't stay dark")
	}
	pick("Stop agentyard…")
	r.Has("Stop agentyard?")
}

// Everything of the app's but Home, which the sidebar has, is in one menu, also
// with the sidebar away.
func TestMenu(t *testing.T) {
	r := uitest.New(t)
	pick := func(item ...string) {
		t.Helper()
		if err := r.Tester.Click("Menu"); err != nil {
			t.Fatal(err)
		}
		if err := r.ChooseMenuItem(item...); err != nil {
			t.Fatal(err)
		}
		r.Settle()
	}
	r.Click("Menu")
	if items := fmt.Sprint(r.MenuPaths()); strings.Contains(items, "Home") {
		t.Errorf("Home is in the menu: %s", items)
	}
	r.Key(0, ui.KeyEscape)
	for _, v := range app.AppViews[1:] {
		for range 2 { // again: it stays there
			title := v.Title
			if n := r.App.NewResults(); v.Kind == app.Results && n > 0 {
				title += fmt.Sprintf(" (%d new)", n)
			} else if v.Kind == app.Messages {
				title += " (2 waiting for you)"
			}
			pick(title)
			if got := r.App.View.Peek().Kind; got != v.Kind {
				t.Errorf("%s shows %s", v.Title, got)
			}
		}
	}
	r.Press(keys.ToggleSidebar)
	r.Advance(time.Second)
	r.Shots("menu-no-sidebar")
	pick("Keyboard shortcuts")
	r.Has("This list")
	r.Key(0, ui.KeyEscape)
	r.Settle()
	pick("Add", "Agent…")
	r.Has("Add a project")
	r.Key(0, ui.KeyEscape)
	r.Settle()
	pick("Add", "Machine…")
	r.Has("Add a machine")
	r.Key(0, ui.KeyEscape)
	r.Settle()
	pick("Stop agentyard…")
	r.Has("Stop agentyard?")
}

// The settings are there while the daemon isn't too.
func TestSettingsWithoutADaemon(t *testing.T) {
	r := uitest.New(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Daemon = nil })
		r.Daemon.Fail("EnsureDaemon", errors.New("no room"))
	}})
	r.Until("the failure", func() bool { return r.App.Snap.Peek().DaemonStartError != "" })
	if err := r.Tester.Click("Menu"); err != nil {
		t.Fatal(err)
	}
	if err := r.ChooseMenuItem("Settings…"); err != nil {
		t.Fatal(err)
	}
	r.Settle()
	r.Has("Keep this computer awake", "Updates")
}

// Each thing wrong with the daemon has its box, and its error stays there.
func TestDaemonsTroubles(t *testing.T) {
	r := uitest.New(t)
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Snap.DaemonOlder = true
		m.Snap.Daemon.MeshError = "line 12: unknown field \"harnes\""
	})
	r.Refresh()
	r.Has("The daemon is another version of agentyard", "mesh.yaml didn't load", "line 12: unknown field \"harnes\"", "The daemon keeps using the last good version.")
	r.Shots("system-troubles")
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Snap.Daemon.MeshError, m.Snap.Daemon.RepoError = "web: .agentyard.yaml: unknown field \"x\" (it runs on its last good spec)", true
	})
	r.Refresh()
	r.Has("An agent's settings didn't load", "unknown field \"x\"")
	r.Hasnt("mesh.yaml didn't load")
	r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Daemon.StoreError = "database or disk is full" })
	r.Refresh()
	r.Has("Tasks and the log can't be saved", "database or disk is full")
	r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Daemon.StoreError = "" })
	r.Refresh()
	r.Hasnt("Tasks and the log can't be saved")
	r.Daemon.Fail("RestartDaemon", errors.New("the old one doesn't answer"))
	r.Click("Restart the daemon")
	r.Has("the old one doesn't answer")
	r.Daemon.Fail("RestartDaemon", nil)
	r.Click("Restart the daemon")
	r.Until("the box to go", func() bool { return !r.HasText("The daemon is another version of agentyard") })
	r.Hasnt("the old one doesn't answer")
}

func TestSetupProgress(t *testing.T) {
	var release func()
	r := uitest.New(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Daemon = nil })
		release = r.Daemon.Hold("EnsureDaemon")
	}})
	defer release()
	r.Until("the daemon to start", func() bool { return r.App.Snap.Peek().DaemonStarting })
	now := time.Now()
	say := func(e progress.Event) {
		e.Agent, e.Op, e.Step = core.SetupAgent, progress.OpSetup, "smolvm"
		r.Daemon.Push(e)
		time.Sleep(20 * time.Millisecond)
		r.App.Drain()
		r.Frame()
	}
	say(progress.Event{Status: progress.Start, Msg: "checking smolvm"})
	r.Has("Setting up: Checking smolvm")
	say(progress.Event{Time: now, Status: progress.Info, Msg: "downloading smolvm", Bytes: &progress.Bytes{Done: 10e6, Total: 61e6}})
	say(progress.Event{Time: now.Add(2 * time.Second), Status: progress.Info, Msg: "downloading smolvm", Bytes: &progress.Bytes{Done: 20e6, Total: 61e6}})
	r.Has("Downloading smolvm", "20.0 MB of 61.0 MB · 5.0 MB/s · 8.2s left")
	r.Shots("system-setup")

	// A later start, after the daemon was killed say, has none of it.
	starting := func(on bool) {
		m := r.App.Snap.Peek()
		m.DaemonStarting = on
		r.App.Snap.Set(m)
		r.Frame()
	}
	starting(false)
	starting(true)
	r.Hasnt("Downloading smolvm")
	say(progress.Event{Status: progress.Start, Msg: "checking smolvm"})
	r.Has("Setting up: Checking smolvm")
}

func TestDaemonThatDoesntStart(t *testing.T) {
	r := uitest.New(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Daemon = nil })
		r.Daemon.Fail("EnsureDaemon", errors.New("smolvm: the download failed"))
		r.Daemon.Fail("RestartDaemon", errors.New("smolvm: it failed again"))
	}})
	r.Until("the failure", func() bool { return r.App.Snap.Peek().DaemonStartError != "" })
	r.Has("The daemon didn't start", "smolvm: the download failed", "daemon not running")
	r.Shots("system-not-started")
	r.Click("Try again")
	r.Has("smolvm: it failed again")
	r.Daemon.Fail("RestartDaemon", nil)
	r.Click("Try again")
	r.Until("the box to go", func() bool { return !r.HasText("The daemon didn't start") })
}

func TestStopAgentyard(t *testing.T) {
	r := uitest.New(t)
	r.App.StopAgentyard.Set(true)
	r.Settle()
	r.Has("Stop agentyard?", "Stopping:", "Agents on other machines keep running: infra on devbox.")
	r.Shots("system-stop")
	r.Click("Cancel")
	if r.App.StopAgentyard.Peek() || r.Daemon.Called("Down") {
		t.Fatal("Cancel stopped it")
	}
	r.App.StopAgentyard.Set(true)
	r.Settle()

	// It fails, says why, and may be tried again.
	r.Daemon.Fail("Down", errors.New("web's VM doesn't stop"))
	r.Click("Stop agentyard")
	r.Has("Not everything stopped: web's VM doesn't stop")
	r.Shots("system-stop-failed")
	r.Daemon.Fail("Down", nil)

	release := r.Daemon.Hold("Down")
	if err := r.Tester.Click("Try again"); err != nil {
		t.Fatal(err)
	}
	r.Frame()
	r.App.StopAgentyard.Set(false) // Escape, or a click beside it
	r.Frame()
	r.Frame()
	if !r.App.StopAgentyard.Peek() {
		t.Error("the dialog closed while agentyard stops")
	}
	release()
	r.Until("the stop", func() bool { return r.HasText("agentyard stopped. The app quits now.") })
	r.Has("stopped web")
	r.Shots("system-stopped")
	r.Until("the quit", func() bool { return r.Quits == 1 })
}

// Files that aren't saved are asked about before anything stops.
func TestStopAsksAboutUnsavedFiles(t *testing.T) {
	r := uitest.New(t)
	r.App.Features = append(r.App.Features, app.Feature{Unsaved: func() map[string][]string { return map[string][]string{"web": {"main.go"}} }})
	r.App.StopAgentyard.Set(true)
	r.Settle()
	r.Sys.Answer = func(native.Question) int { return 1 } // Cancel
	r.Click("Stop agentyard")
	if r.Daemon.Called("Down") || len(r.Sys.Asked()) != 1 {
		t.Fatalf("stopped without a yes; asked %v", r.Sys.Asked())
	}
	r.Has("Stopping:")
	r.Sys.Answer = func(native.Question) int { return 0 }
	r.Daemon.Fail("Down", errors.New("no"))
	r.Click("Stop agentyard")
	r.Has("Not everything stopped: no")
	// That yes was for this stop, not for a later quit.
	r.Sys.Answer = func(native.Question) int { return 1 }
	if r.App.MayQuit(func() {}) {
		t.Error("a later quit isn't asked about")
	}
	r.Settle()
}

func TestCommands(t *testing.T) {
	r := uitest.New(t)
	ids := func() map[string]bool {
		out := map[string]bool{}
		for _, f := range r.App.Features {
			if f.Name == "system" {
				for _, c := range f.Commands() {
					out[c.ID] = true
				}
			}
		}
		return out
	}
	if got := ids(); !got["pause"] || got["resume"] || !got["restart-daemon"] || !got["stop"] || !got["start-residents"] {
		t.Errorf("commands %v", got)
	}
	r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Paused = &control.PauseInfo{All: true} })
	r.Refresh()
	if got := ids(); got["pause"] || !got["resume"] {
		t.Errorf("paused: commands %v", got)
	}
}

// agentyard down in a terminal: whatever is on screen, and whatever opens by
// itself, the daemon stays stopped, the app says so, and the user starts it.
func TestDownInATerminalSticks(t *testing.T) {
	views := []app.View{{Kind: app.Home}, {Kind: app.Agent, Agent: "web"}, {Kind: app.Agent, Agent: "api"}, {Kind: app.Results}, {Kind: app.Messages}, {Kind: app.Peers}, {Kind: app.Activity}, {Kind: app.Machines}}
	for _, from := range views {
		for _, pane := range []app.Pane{"", app.Editor, app.Canvas, app.Works} {
			if pane != "" && from.Agent == "" {
				continue
			}
			r := uitest.New(t)
			show := func(v app.View) {
				if v.Agent == "" {
					r.App.Show(v)
				} else {
					r.App.ShowAgent(v.Agent)
					if pane != "" {
						r.App.ShowPane(v.Agent, pane)
					}
				}
				r.Settle()
			}
			show(from)
			n := len(r.Daemon.Calls())
			r.Daemon.DownOutside() // the app's snapshot still says they run
			for _, v := range views {
				show(v)
			}
			show(from)
			r.App.Ended("web", "w-web") // a terminal of it went
			r.Core.Wake()
			r.Until("the news", func() bool { return r.App.Snap.Peek().Daemon == nil })
			for _, v := range views {
				show(v)
			}
			for _, c := range r.Daemon.Calls()[n:] {
				t.Errorf("from %v %q: %s", from, pane, c)
			}
			if r.App.Snap.Peek().Daemon != nil {
				t.Fatalf("from %v %q: a daemon runs again", from, pane)
			}
			r.Has("agentyard is stopped")
			r.Click("Start agentyard")
			r.Until("the daemon", func() bool { return r.App.Snap.Peek().Daemon != nil && !r.HasText("agentyard is stopped") })
		}
	}
}

// One that died is started again, without being asked.
func TestDeadDaemonIsStartedAgain(t *testing.T) {
	r := uitest.New(t)
	r.App.ShowAgent("web")
	r.Settle()
	r.Daemon.Die()
	r.Refresh()
	r.Until("the daemon", func() bool { return r.App.Snap.Peek().Daemon != nil })
	if x := r.App.PeekAgent("web"); x == nil || !x.Running {
		t.Errorf("web: %+v", x)
	}
	if r.HasText("agentyard is stopped") {
		t.Error("says it was stopped")
	}
}

// A stop that hangs has a way out.
func TestStopWaiting(t *testing.T) {
	r := uitest.New(t)
	r.App.StopAgentyard.Set(true)
	r.Settle()
	release := r.Daemon.Hold("Down")
	defer release()
	if err := r.Tester.Click("Stop agentyard"); err != nil {
		t.Fatal(err)
	}
	r.Frame()
	r.Frame()
	r.Until("the end", func() bool {
		_ = r.Tester.Click("Stop waiting") // again, on a slow machine: the first may come before the stop has begun
		return r.HasText("Not everything stopped: you stopped waiting")
	})
	r.App.StopAgentyard.Set(false)
	r.Settle()
	if r.App.StopAgentyard.Peek() || r.Quits != 0 {
		t.Error("the dialog stays")
	}
	if err := r.App.Core.StartDaemon(); err != nil { // the app works on
		t.Error(err)
	}
}

// The Microsoft Store's uninstall asks nothing, so the app itself deletes its
// data, and only where the Store installed it.
func TestDeleteData(t *testing.T) {
	r := uitest.New(t)
	r.App.StopAgentyard.Set(true)
	r.Settle()
	if r.HasText("Also delete agentyard's data") {
		t.Error("offered where the uninstaller does it")
	}
	r = uitest.New(t, uitest.Options{Before: func(r *uitest.Rig) { r.Sys.Store = true }})
	r.App.Show(app.View{Kind: app.General})
	r.Settle()
	r.Has("Removing agentyard")
	r.App.Show(app.View{Kind: app.Updates})
	r.Settle()
	r.Has("from the Microsoft Store, which updates it")
	if r.HasText("Install them without asking") {
		t.Error("offers its own updates")
	}
	r.Shots("settings-store")
	r.App.DeleteData.Set(true)
	r.App.StopAgentyard.Set(true)
	r.Settle()
	r.Has("Also delete agentyard's data", "Unless you delete it below")
	r.Shots("system-delete-data")
	r.Click("Cancel")
	if r.App.DeleteData.Peek() || r.Daemon.Called("Purge") {
		t.Fatal("Cancel left it on")
	}
	r.App.DeleteData.Set(true)
	r.App.StopAgentyard.Set(true)
	r.Settle()
	r.Click("Stop and delete its data")
	r.Until("the quit", func() bool { return r.Quits == 1 })
	if !r.Daemon.Called("Purge") || r.Daemon.Called("Down") {
		t.Error("it wasn't deleted")
	}
	if !r.Engine.Closed {
		t.Error("the browser still had its files open")
	}
	if o := r.Sys.Opened(); len(o) != 1 || o[0] != "ms-settings:appsfeatures" {
		t.Errorf("opened %v", o)
	}
}
