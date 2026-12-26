package activity_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	gui "github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/ui"
)

func open(t *testing.T, o ...uitest.Options) *uitest.Rig {
	t.Helper()
	r := uitest.New(t, o...)
	r.App.Show(app.View{Kind: app.Activity})
	r.Settle()
	return r
}

func push(r *uitest.Rig, agent, msg string, st progress.Status) {
	n := len(r.App.Progress.Peek())
	r.Daemon.Push(progress.Event{Agent: agent, Op: "start", Step: "boot", Status: st, Msg: msg})
	r.Until("the step", func() bool { return len(r.App.Progress.Peek()) > n })
}

func TestLive(t *testing.T) {
	r := open(t)
	r.Has("Nothing yet", "The daemon's steps show here as they happen")
	r.Shots("activity-empty")
	push(r, "web", "starting the VM", progress.Start)
	push(r, "web", "ready in 2.1 s", progress.OK)
	push(r, "mobile", "its folder isn't there", progress.Fail)
	r.Daemon.Push(progress.Event{Agent: "web", Step: progress.StepTemplateOutput, Msg: "apt noise"})
	push(r, "api", "delivered t-12", progress.Info)
	r.Has("starting the VM", "✓", "✗", "›", "·")
	r.Hasnt("apt noise")
	r.Shots("activity-live")

	r.Click("Agent")
	r.Click("mobile")
	r.Has("its folder isn't there")
	r.Hasnt("ready in 2.1 s")
}

func TestLiveFollowsItsEnd(t *testing.T) {
	r := open(t)
	for i := range 100 {
		push(r, "web", fmt.Sprintf("step %d.", i), progress.Info)
	}
	r.Has("step 99.")
	at := gui.Point{X: 800, Y: 400}
	r.Scroll(at, 0, -900)
	r.Settle()
	r.Hasnt("step 99.")
	push(r, "web", "step 100.", progress.Info)
	r.Hasnt("step 100.") // the user reads further up
	r.Scroll(at, 0, 9000)
	r.Settle()
	push(r, "web", "step 101.", progress.Info)
	r.Has("step 101.")
}

func TestLog(t *testing.T) {
	r := open(t)
	r.App.Show(app.View{Kind: app.Home})
	r.Settle()
	r.Advance(time.Minute) // the toasts go
	before := r.Timers()   // the sidebar's clock stays
	r.App.Show(app.View{Kind: app.Activity})
	r.Settle()
	r.Click("Log")
	r.Until("the log", func() bool { return !r.HasText("Reading the audit log…") })
	r.Shots("activity-log")
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Lines = append(m.Lines, ui.LogLine{ID: 9001, At: time.Now(), Agent: "docs", Who: "docs → web", What: "something new", Task: "t-77"})
	})
	r.Advance(3 * time.Second)
	r.Settle()
	r.Has("something new", "t-77", "docs → web")
	r.Click("Agent")
	r.Click("billing")
	r.Has("Nothing about billing")

	r.Daemon.Fail("Log", errors.New("the daemon isn't running"))
	r.Advance(3 * time.Second)
	r.Settle()
	r.Has("the daemon isn't running")

	// Elsewhere, it isn't read.
	r.App.Show(app.View{Kind: app.Home})
	r.Settle()
	r.Advance(time.Minute) // the toasts go too
	if n := r.Timers(); n != before {
		t.Errorf("%d timers left, %d before", n, before)
	}
}

func TestEmptyLog(t *testing.T) {
	m := coretest.Sample()
	m.Lines = nil
	r := open(t, uitest.Options{Mesh: m})
	r.Click("Log")
	r.Until("the log", func() bool { return r.HasText("The audit log is empty.") })
}

// The log of one agent is that agent's: not a namesake's on another machine,
// nor an agent's whose name only starts the same. Its own workers' lines are
// its own.
func TestLogOfOneNamesake(t *testing.T) {
	m := coretest.Sample()
	host := "devbox"
	web := m.Snap.Cards[1]
	web.Address, web.Host = "web@devbox", &host
	webapp := m.Snap.Cards[1]
	webapp.Address, webapp.Name = "webapp", "webapp"
	m.Snap.Cards = append(m.Snap.Cards, web, webapp)
	now := time.Now()
	m.Lines = []ui.LogLine{
		{ID: 1, At: now, Agent: "web", Who: "web", What: "started here"},
		{ID: 2, At: now, Agent: "web@devbox", Who: "web@devbox", What: "started on devbox"},
		{ID: 3, At: now, Agent: "webapp", Who: "webapp", What: "started the app"},
		{ID: 4, At: now, Agent: "docs", Who: "docs → web", What: "asked this one", Task: "t-1"},
		{ID: 5, At: now, Agent: "docs", Who: "docs → web@devbox", What: "asked that one", Task: "t-2"},
		{ID: 6, At: now, Agent: "web@devbox", Who: "web@devbox → web", What: "the far one wrote back", Task: "t-3"},
		{ID: 7, At: now, Agent: "docs", Who: "docs → webapp", What: "asked the app", Task: "t-4"},
		{ID: 8, At: now, Agent: "web#t-9", Who: "web#t-9", What: "its worker started"},
	}
	r := open(t, uitest.Options{Mesh: m})
	r.Click("Log")
	r.Until("the log", func() bool { return r.HasText("started here") })
	r.Has("started on devbox", "started the app", "asked that one", "asked the app")
	only := func(agent string, has, hasnt []string) {
		t.Helper()
		r.Click("Agent")
		r.Click(agent)
		r.Has(has...)
		r.Hasnt(hasnt...)
	}
	only("web", []string{"started here", "asked this one", "the far one wrote back", "its worker started"},
		[]string{"started on devbox", "started the app", "asked that one", "asked the app"})
	only("web@devbox", []string{"started on devbox", "asked that one", "the far one wrote back"},
		[]string{"started here", "started the app", "asked this one", "asked the app", "its worker started"})
	only("webapp", []string{"started the app", "asked the app"},
		[]string{"started here", "started on devbox", "asked this one", "asked that one", "its worker started"})
}
