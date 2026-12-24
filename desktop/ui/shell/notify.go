package shell

import (
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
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
	title := t.From + " → " + t.To + q
	// The list has only a message's start. A toast approves nothing the user
	// couldn't read: with more than fits in it, it goes to Messages.
	toast := func(full wire.Task, err error) {
		if !n.tasks[t.TaskID] {
			return // settled meanwhile
		}
		x := ui.Toast{ID: id, Title: title, Description: cut(t.Message), Timeout: 30 * time.Second}
		whole := err == nil && fits(full.Message)
		if whole {
			x.Description = full.Message
		}
		yes, fn, no, not := "Accept", a.Core.Accept, "Later", a.Core.Defer
		doing, undoing := "Accepting", "Deferring"
		if approval {
			yes, fn, no, not = "Approve", a.Core.Approve, "Deny", a.Core.Deny
			doing, undoing = "Approving", "Denying"
		}
		x.Action, x.OnAction = yes, func() { a.Act(doing, func() error { return fn(t.TaskID) }) }
		if !whole {
			x.Action, x.OnAction = "Read it", func() { a.Go(TargetOf(id)) }
		}
		a.ToastAsk(x, no, func() { a.Act(undoing, func() error { return not(t.TaskID) }) })
	}
	ask := func() { app.Go(a, func() (wire.Task, error) { return a.Core.Task(t.TaskID) }, toast) }
	if a.Core.Front() {
		ask()
		return
	}
	n.system(native.Notification{ID: id, Group: t.To, Title: title, Body: cut(t.Message)}, ask)
}

const toastText = 160

func cut(text string) string {
	if r := []rune(text); len(r) > toastText {
		return string(r[:toastText]) + "…"
	}
	return text
}

// fits is whether a toast can show all of a message, as it is.
func fits(text string) bool {
	return len([]rune(text)) <= toastText && !strings.Contains(text, "\n") && kit.Visible(text) == text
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
