package shell

import (
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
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
}

func (n *notifier) start(a *app.App) {
	*n = notifier{a: a, agents: map[string]state.State{}, tasks: map[string]bool{}}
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
	toast := func() {
		if a.View.Peek() == (app.View{Kind: app.Agent, Agent: agent}) && a.Window() != nil {
			return // the user is looking at it
		}
		t.ID, t.Action, t.OnAction = id, "Show", func() { a.Go(TargetOf(id)) }
		a.Toast(t)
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
	approval := t.Held == "approval"
	q := ": accept this task?"
	if approval {
		q = ": approve this task?"
	}
	what := t.Summary
	if what == "" {
		what = t.Message
	}
	if r := []rune(what); len(r) > 160 {
		what = string(r[:160]) + "…"
	}
	title := t.From + " → " + t.To + q
	toast := func() {
		x := ui.Toast{ID: id, Title: title, Description: what, Timeout: 30 * time.Second}
		if approval {
			x.Action, x.OnAction = "Approve", func() { a.Act("Approving", func() error { return a.Core.Approve(t.TaskID) }) }
			a.ToastAsk(x, "Deny", func() { a.Act("Denying", func() error { return a.Core.Deny(t.TaskID) }) })
			return
		}
		x.Action, x.OnAction = "Accept", func() { a.Act("Accepting", func() error { return a.Core.Accept(t.TaskID) }) }
		a.ToastAsk(x, "Later", func() { a.Act("Deferring", func() error { return a.Core.Defer(t.TaskID) }) })
	}
	if a.Core.Front() {
		toast()
		return
	}
	n.system(native.Notification{ID: id, Group: t.To, Title: title, Body: what}, toast)
}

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
}

// TargetOf is where a notification goes, from its ID, which also one from
// before a restart has.
func TargetOf(id string) app.Target {
	kind, what, _ := strings.Cut(id, ":")
	switch kind {
	case "task":
		return app.Target{Task: what}
	case "agent":
		return app.Target{Agent: what}
	}
	return app.Target{}
}
