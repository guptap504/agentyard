package shell

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// notifier tells the user what needs them, and only that: an agent that's
// blocked or failed, and a task held for them. (The rest is in Activity.)
// With the app in front it's a toast; behind, a notification of the
// system's, whose click goes there. Each goes once it's settled.
type notifier struct {
	a      *app.App
	agents map[string]state.State // the state each agent's notice is about
	tasks  map[string]bool
	many   bool // the user was told that there are many
	told   map[string][]time.Time
}

// often says that an agent was announced perMinute times in the last minute:
// one can go in and out of a prompt as it likes. The sidebar has its state.
func (n *notifier) often(agent string) bool {
	now := time.Now()
	last := slices.DeleteFunc(n.told[agent], func(t time.Time) bool { return now.Sub(t) > time.Minute })
	if len(last) < perMinute {
		last = append(last, now)
		n.told[agent] = last
		return false
	}
	n.told[agent] = last
	return true
}

func (n *notifier) start(a *app.App) {
	*n = notifier{a: a, agents: map[string]state.State{}, tasks: map[string]bool{}, told: map[string][]time.Time{}}
	app.On(a, func(e core.AgentBlocked) {
		n.agents[e.Agent] = state.Blocked
		n.tell("agent:"+e.Agent, e.Agent, ui.Toast{Type: "warning", Title: e.Agent + " needs you", Description: "It's waiting at a prompt or dialog.", Timeout: 15 * time.Second})
	})
	app.On(a, func(e core.AgentFailed) {
		n.agents[e.Agent] = state.Error
		why := e.Why
		if why == "" {
			why = "Its page says why."
		}
		n.tell("agent:"+e.Agent, e.Agent, ui.Toast{Type: "error", Title: e.Agent + " failed", Description: why, Timeout: -1})
	})
	app.On(a, func(e core.ChecksFailed) {
		why, _, _ := strings.Cut(e.Why, "\n")
		for line := range strings.Lines(e.Why) {
			if strings.Contains(line, " failed (") {
				why = strings.TrimSpace(line)
				break
			}
		}
		n.tell("task:"+e.Task, e.Agent, ui.Toast{Type: "error", Title: "The checks of " + e.Agent + "'s work still fail", Description: cut(why), Timeout: -1})
	})
	app.On(a, func(e core.Progress) {
		if e.Step != progress.StepScheduleOff {
			return
		}
		n.tell("schedule:"+e.Agent, e.Agent, ui.Toast{Type: "error", Title: "A scheduled task of " + e.Agent + " was paused", Description: cut(e.Msg), Timeout: -1})
	})
	// Looking at the agent is what the toast asks for.
	ui.Watch(a.View.Get, func(v, _ app.View) {
		if v.Kind == app.Agent {
			a.CloseToast("agent:" + v.Agent)
		}
	})
	app.On(a, func(e core.TaskHeld) { n.held(e.Task) })
	app.On(a, func(e core.SnapshotChanged) { n.settled(e.Snapshot) })
	// One note after an update, or after one that was undone: the core knows
	// once it runs, which is after this.
	shown := false
	app.On(a, func(e core.UpdateChanged) {
		u := e.Update
		if shown || u.RolledBack == "" && u.Updated == "" {
			return
		}
		shown = true
		if u.RolledBack != "" {
			a.Toast(ui.Toast{ID: "update", Type: "warning", Title: "agentyard " + u.RolledBack + " didn't start", Description: "It was undone: this is " + u.Current + " again.", Timeout: -1, OnClose: a.Core.DismissUpdateNote})
			return
		}
		a.Toast(ui.Toast{ID: "update", Type: "success", Title: "agentyard is now " + u.Current, Description: "Updated from " + u.Updated + ".", Timeout: 15 * time.Second, OnClose: a.Core.DismissUpdateNote})
	})
}

func (n *notifier) tell(id, agent string, t ui.Toast) {
	a := n.a
	if n.often(agent) {
		return
	}
	toast := func() {
		if a.View.Peek() == (app.View{Kind: app.Agent, Agent: agent}) && a.Window() != nil {
			return // the user is looking at it
		}
		t.ID, t.Action, t.OnAction = id, "Show", func() { a.Go(TargetOf(id)) }
		a.ToastGo(t)
	}
	if a.Core.Front() {
		toast()
		return
	}
	n.system(native.Notification{ID: id, Group: agent, Title: t.Title, Body: t.Description}, toast)
}

// system shows a notification, or the toast where the system shows none.
func (n *notifier) system(x native.Notification, toast func()) {
	app.Go(n.a, func() (struct{}, error) { return struct{}{}, n.a.Sys.Notify(x) }, func(_ struct{}, err error) {
		if errors.Is(err, native.ErrDenied) || err != nil {
			toast()
		}
	})
}

func (n *notifier) held(t wire.Task) {
	a, id := n.a, "task:"+t.TaskID
	n.tasks[t.TaskID] = true
	if len(n.tasks) > manyTasks { // an agent can send any number of them
		if !n.many {
			n.many = true
			x := ui.Toast{Type: "warning", Title: "Many tasks wait for you", Description: "Messages has them all. The next ones aren't announced until some are settled.", Timeout: 30 * time.Second}
			toast := func() {
				x.ID, x.Action, x.OnAction = manyID, "Show", func() { a.Go(TargetOf(manyID)) }
				a.ToastGo(x)
			}
			if a.Core.Front() {
				toast()
			} else {
				n.system(native.Notification{ID: manyID, Title: x.Title, Body: x.Description}, toast)
			}
		}
		return
	}
	approval := t.Held == "approval"
	q := ": accept this task?"
	if approval {
		q = ": approve this task?"
	}
	title := t.From + " → " + t.To + q
	// The list has only a message's start. The toast has all of it, scrolling,
	// and a press of its text goes to it in Messages. It approves nothing the
	// user couldn't read: with only the start, it goes there too.
	toast := func(full wire.Task, err error) {
		if !n.tasks[t.TaskID] {
			return // settled meanwhile
		}
		x := ui.Toast{ID: id, Title: title, Description: cut(t.Message), Timeout: 30 * time.Second}
		if err == nil {
			x.Description = all(full.Message)
		}
		yes, fn, no, not := "Accept", a.Core.Accept, "Later", a.Core.Defer
		doing, undoing := "Accepting", "Deferring"
		if approval {
			yes, fn, no, not = "Approve", a.Core.Approve, "Deny", a.Core.Deny
			doing, undoing = "Approving", "Denying"
		}
		x.Action, x.OnAction = yes, func() { a.Act(doing, func() error { return fn(t.TaskID) }) }
		open := a.AfterDialogs(x, func() { a.Go(TargetOf(id)) })
		if err != nil {
			x.Action, x.OnAction = "Read it", open
		}
		a.ToastAsk(x, no, func() { a.Act(undoing, func() error { return not(t.TaskID) }) }, open)
	}
	ask := func() { app.Go(a, func() (wire.Task, error) { return a.Core.Task(t.TaskID) }, toast) }
	if a.Core.Front() {
		ask()
		return
	}
	n.system(native.Notification{ID: id, Group: t.To, Title: title, Body: cut(t.Message)}, ask)
}

const (
	toastText = 160  // of a message only announced
	toastMost = 1500 // of one that's asked about
	// manyTasks is how many waiting tasks are announced one by one.
	manyTasks = 5
	manyID    = "tasks:many"
	// perMinute is how often an agent that needs the user is announced.
	perMinute = 4
)

func cut(text string) string {
	text = kit.Visible(text)
	if r := []rune(text); len(r) > toastText {
		return string(r[:toastText]) + "…"
	}
	return text
}

// all is a whole message for a toast, with nothing in it hidden. One too long
// for that says how much is missing.
func all(text string) string {
	text = blank.ReplaceAllString(kit.Visible(strings.TrimSpace(text)), "\n")
	if r := []rune(text); len(r) > toastMost {
		return string(r[:toastMost]) + "…\n\nThere's more, " + strconv.Itoa(len(r)-toastMost) + " characters: click to read it all."
	}
	return text
}

var blank = regexp.MustCompile(`\n\s*\n`)

// settled takes away what no longer needs the user.
func (n *notifier) settled(s core.Snapshot) {
	if s.Error != "" {
		return // nobody is listed while the mesh can't be read
	}
	gone := func(id string) {
		n.a.CloseToast(id)
		n.a.Sys.CloseNotification(id)
	}
	for agent, st := range n.agents {
		if x := s.Agent(agent); x == nil || x.State != st {
			delete(n.agents, agent)
			gone("agent:" + agent)
		}
	}
	held := map[string]bool{}
	for _, t := range app.Held(s) {
		held[t.TaskID] = true
	}
	for id := range n.tasks {
		if !held[id] {
			delete(n.tasks, id)
			gone("task:" + id)
		}
	}
	if n.many && len(n.tasks) <= manyTasks {
		n.many = false
		gone(manyID)
	}
}

// TargetOf is where a notification goes, from its ID, which also one from
// before a restart has.
func TargetOf(id string) app.Target {
	if id == manyID {
		return app.Target{Messages: true}
	}
	kind, what, _ := strings.Cut(id, ":")
	switch kind {
	case "task":
		return app.Target{Task: what}
	case "agent":
		return app.Target{Agent: what}
	case "schedule":
		return app.Target{Scheduled: true}
	}
	return app.Target{}
}
