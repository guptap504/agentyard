package system_test

import (
	"errors"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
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
		if err := r.Tester.Click(up); err != nil {
			t.Fatal(err)
		}
		if err := r.ChooseMenuItem(item...); err != nil {
			t.Fatal(err)
		}
		r.Settle()
	}
	pick("Pause all delivery")
	r.Until("the pause", func() bool { return r.HasText("Delivery paused") })
	r.Shots("system-paused")
	r.Click("Resume")
	r.Until("the pause to end", func() bool { return !r.HasText("Delivery paused") })
	pick("Restart the daemon (agents keep running)")
	r.Called("Pause", "Resume", "RestartDaemon")
	pick("Appearance", "Dark")
	if got := r.App.Theme.Peek(); got != "dark" {
		t.Errorf("theme %q", got)
	}
	pick("Appearance", "Dark terminal in light mode")
	if !r.App.TermDark.Peek() {
		t.Error("the terminal doesn't stay dark")
	}
	pick("Stop agentyard…")
	r.Has("Stop agentyard?")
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
