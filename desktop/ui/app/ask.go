package app

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
)

// Before a start: what a project's own .agentyard.yaml asks for.
//
// The agent can write that file, so no start applies what it asks for: the
// daemon runs the agent with what the user allowed before. Every start of
// the user's here goes through Ask, which shows them what's new first, and
// their yes is to exactly that (core.RepoAnswer).

// RepoAsk is that question, open.
type RepoAsk struct {
	Agent   string
	Restart bool // the start that follows is a restart
	// Look: the user opened it to look, so a no starts nothing.
	Look bool
	// Review is what the file asks for. Changed: it asked for something else
	// a moment ago, when the user said yes to that.
	Review  *ui.Signal[core.RepoReview]
	Changed *ui.Signal[bool]
	// Fresh: it came on screen this moment, so a click may have been meant
	// for what was there before.
	Fresh *ui.Signal[bool]
	Call  *Call

	a    *App
	then func(start bool)
}

// Ask runs then(true) if agent may start now: at once if its repo spec asks
// for nothing new, or for what the user said no to, and it has a login to
// start with; else once they answered.
// An error means that nothing may start.
func (a *App) Ask(agent string, restart bool, then func(start bool, err error)) {
	a.ask(agent, restart, false, func(start bool, err error) {
		if !start || err != nil {
			then(start, err)
			return
		}
		a.askLogin(agent, restart, then)
	})
}

// Look shows what agent's repo spec asks for, also what the user said no to;
// allowing it starts the agent, or restarts it.
func (a *App) Look(agent string) {
	x := a.PeekAgent(agent)
	if x == nil {
		return
	}
	restart := x.Running
	a.ask(agent, restart, true, func(start bool, err error) {
		switch {
		case err != nil:
			a.Fail("Reading what "+agent+" asks for", err)
		case !start:
		case restart:
			a.restart(agent)
		default:
			a.ShowAgent(agent)
			a.openNow(agent, "")
		}
	})
}

func (a *App) ask(agent string, restart, look bool, then func(bool, error)) {
	Go(a, func() (core.RepoReview, error) { return a.Core.RepoSpec(agent, restart) }, func(r core.RepoReview, err error) {
		asks := r.Asks()
		switch {
		case err != nil:
			then(false, err)
			return
		case look && len(asks) > 0:
		case look:
			a.Toast(ui.Toast{ID: "asks:" + agent, Title: agent + " asks for nothing you haven't allowed"})
			then(false, nil)
			return
		case len(asks) == 0, r.Refused, r.TooMuch != "", r.Running && !restart:
			then(true, nil)
			return
		}
		q := &RepoAsk{Agent: agent, Restart: restart, Look: look, Review: ui.NewSignalFunc(r, nil), Changed: ui.NewSignal(false), Fresh: ui.NewSignal(false), Call: a.NewCall(),
			a: a, then: func(start bool) { then(start, nil) }}
		if a.RepoSpec.Peek() != nil {
			a.showAsk(q) // after that one
			return
		}
		a.question(nil, "ask:"+agent, agent+" asks for what you haven't allowed", func() { a.showAsk(q) }, func() { then(false, nil) })
	})
}

func (a *App) showAsk(q *RepoAsk) {
	if a.RepoSpec.Peek() != nil { // one at a time
		a.askNext = append(a.askNext, q)
		return
	}
	q.settle()
	a.RepoSpec.Set(q)
}

func (q *RepoAsk) settle() { q.a.Fresh(q.Fresh) }

// Fresh sets on for a moment: a yes that just came on screen can't be pressed
// yet, by a click meant for what was there before.
func (a *App) Fresh(on *ui.Signal[bool]) {
	on.Set(true)
	a.after(700*time.Millisecond, func() { on.Set(false) })
}

// Cancel closes it with no answer: nothing starts, and a start asks again.
func (q *RepoAsk) Cancel() { q.end(false) }

func (q *RepoAsk) end(start bool) {
	a := q.a
	if a.RepoSpec.Peek() != q {
		return
	}
	a.RepoSpec.Set(nil)
	q.Call.Reset()
	q.then(start)
	if len(a.askNext) > 0 && a.RepoSpec.Peek() == nil {
		next := a.askNext[0]
		a.askNext = a.askNext[1:]
		a.showAsk(next)
	}
}

// Answer is the user's yes or no to what's on screen, which the agent then
// starts with, or without. If the file asks for more by now it shows that
// instead, and nothing is allowed.
func (q *RepoAsk) Answer(allow bool) {
	a := q.a
	if allow && q.Fresh.Peek() {
		return
	}
	shown := q.Review.Peek()
	var r core.RepoReview
	q.Call.Run(func() (err error) { r, err = a.Core.RepoAnswer(q.Agent, allow, shown); return err }, func() {
		x := a.PeekAgent(q.Agent)
		switch {
		case r.Changed:
			q.Review.Set(r)
			q.Changed.Set(true)
			q.settle()
		case !allow && q.Look:
			q.end(false)
		case allow && q.Restart && r.NewVM != "" && x != nil && x.NewVM == "": // it needs one for what was allowed
			q.then = func(start bool) {
				if start {
					a.ConfirmNewVM(q.Agent, r.NewVM, func() { a.restart(q.Agent) })
				}
			}
			q.end(true)
		default:
			q.end(true)
		}
	})
}

// ConfirmNewVM asks before a restart that ends what runs in the agent's VM.
func (a *App) ConfirmNewVM(agent, why string, run func()) {
	a.Confirm(Confirm{
		Title: "Restart " + agent + " with a new VM?",
		Body: "Applying its changes needs a new VM, because " + why + ". Its shells close and everything running in the VM stops; " +
			"anything installed in it outside /workspace is lost. The agent comes back with its conversation.",
		Action: "Restart with a new VM", Danger: true, Run: run,
	})
}

// StartResidents starts this computer's resident agents, after asking about
// each whose repo spec asks for something new: one the user cancels stays
// stopped, the others start. An agent that fails says so in its own place.
func (a *App) StartResidents() {
	var names, start []string
	for _, x := range a.Snap.Peek().Agents {
		if x.Host == nil && x.Lifecycle == "resident" && !x.Running {
			names = append(names, x.Address)
		}
	}
	const what = "Starting the always-on agents"
	var next func(i int)
	next = func(i int) {
		if i < len(names) {
			if x := a.PeekAgent(names[i]); x != nil && a.noLogin == x.Harness {
				next(i + 1) // cancelled for the one before: the question is the same
				return
			}
			a.Ask(names[i], false, func(ok bool, err error) {
				if err != nil {
					a.Fail(what, err)
					return
				}
				if ok {
					start = append(start, names[i])
				}
				next(i + 1)
			})
			return
		}
		if len(names) > 0 && len(start) == 0 {
			return
		}
		these := start
		if slices.Equal(start, names) {
			these = nil // all of them
		}
		a.Act(what, func() error { _, err := a.Core.Start(these...); return err })
	}
	a.noLogin = ""
	next(0)
}
