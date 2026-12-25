package app

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Before a start: the login the agent would have.
//
// With none that it can use, the user chooses: sign in on the machine whose
// login agents reuse, with the harness's own program in a terminal here, or
// in the agent's own window, for it alone. It's the same whatever isolates
// the agent, and wherever it runs. Only the user gets here.

// SignInEvery is how often a sign-in, or the places a login is looked for,
// are asked about while the question is open.
var SignInEvery = 1500 * time.Millisecond

// SignIn is that question, open.
type SignIn struct {
	Agent string // "": a machine's login by itself, for no agent
	host  string // of a login by itself
	again bool   // it's there, and was refused
	Need  *ui.Signal[core.SignInNeed]
	Pick  *ui.Signal[string] // the provider, when there's one to choose
	// Run is the sign-in under way or over, nil before it; Term its terminal.
	Run  *ui.Signal[*core.SignInRun]
	Term *Term
	// Said is what came of the last one, when it wasn't a login.
	Said *ui.Signal[string]
	Call *Call
	// Began is when the sign-in under way was asked for, zero before: its
	// program may have to be installed first.
	Began *ui.Signal[time.Time]
	// Fresh: it came on screen this moment, so Enter may have been meant for
	// what was there before.
	Fresh *ui.Signal[bool]

	a    *App
	n    int     // of the poll that counts
	seen *string // LoginSeen's last
	bad  int     // how often in a row it couldn't be followed
	then func(start bool)
}

func (a *App) askLogin(agent string, restart bool, then func(bool, error)) {
	if x := a.PeekAgent(agent); x != nil && x.Running && !restart {
		then(true, nil)
		return
	}
	Go(a, func() (*core.SignInNeed, error) { return a.Core.LoginNeed(agent, "", "", false) }, func(n *core.SignInNeed, err error) {
		if n == nil || err != nil { // or it can't be told: the start says what's wrong
			then(true, nil)
			return
		}
		q := a.newSignIn(agent, "", *n, func(start bool) { then(start, nil) })
		if a.SignIn.Peek() != nil {
			a.showSignIn(q) // after that one
			return
		}
		a.question(nil, "signin:"+agent, agent+" needs a login to start", func() { a.showSignIn(q) }, func() { then(false, nil) })
	})
}

// SignInFor asks about the login agent starts with, then starts it.
func (a *App) SignInFor(agent string) { a.ShowAgent(agent); a.Open(agent) }

// SignInTo asks about a harness's own login on a machine ("" this one); then
// runs once there's one.
func (a *App) SignInTo(harness, host string, then func()) { a.signInTo(harness, host, false, then) }

// SignInAgain is SignInTo for a login that was refused, or that the user
// wants another in place of.
func (a *App) SignInAgain(harness, host string, then func()) { a.signInTo(harness, host, true, then) }

func (a *App) signInTo(harness, host string, again bool, then func()) {
	over := kit.TopDialog()
	Go(a, func() (*core.SignInNeed, error) { return a.Core.LoginNeed("", harness, host, again) }, func(n *core.SignInNeed, err error) {
		switch {
		case err != nil:
			a.Fail("Looking for the login", err)
		case n == nil:
			a.Hint("There's a login already", "Agents reuse it.")
			then()
		default:
			q := a.newSignIn("", host, *n, func(ok bool) {
				if ok {
					then()
				}
			})
			q.again = again
			a.question(over, "signin:"+host+"/"+harness, "Sign in to "+n.Label, func() { a.showSignIn(q) }, func() {})
		}
	})
}

func (a *App) newSignIn(agent, host string, n core.SignInNeed, then func(bool)) *SignIn {
	pick := ""
	if len(n.Pick) > 0 {
		pick = n.Pick[0].ID
	}
	return &SignIn{Agent: agent, host: host, Need: ui.NewSignalFunc(n, nil), Pick: ui.NewSignal(pick), Run: ui.NewSignal[*core.SignInRun](nil),
		Said: ui.NewSignal(""), Fresh: ui.NewSignal(false), Call: a.NewCall(), Began: ui.NewSignal(time.Time{}), a: a, then: then}
}

func (a *App) showSignIn(q *SignIn) {
	if a.SignIn.Peek() != nil {
		a.signNext = append(a.signNext, q) // one at a time
		return
	}
	a.Fresh(q.Fresh)
	a.SignIn.Set(q)
	q.watch()
}

// every runs fn after a while, unless the question went on to something
// else.
func (q *SignIn) every(fn func()) {
	q.n++
	n := q.n
	time.AfterFunc(SignInEvery, func() {
		q.a.Post(func() {
			if n == q.n && q.a.SignIn.Peek() == q {
				fn()
			}
		})
	})
}

// watch looks again as something is written where the login is looked for:
// the user signed in somewhere else.
func (q *SignIn) watch() {
	a, need := q.a, q.Need.Peek()
	Go(a, func() (string, error) { return a.Core.LoginSeen(need.Harness, need.Host) }, func(seen string, err error) {
		if a.SignIn.Peek() != q || q.Run.Peek() != nil {
			return
		}
		was := q.seen
		if err == nil {
			q.seen = &seen
		}
		if err == nil && was != nil && seen != *was {
			q.look(false, false)
			return
		}
		q.every(q.watch)
	})
}

// LookAgain looks for the login now.
func (q *SignIn) LookAgain() {
	q.Began.Set(time.Time{})
	q.Said.Set("")
	q.look(true, q.again)
}

func (q *SignIn) look(asked, again bool) { q.lookOr(asked, again, func(error) {}) }

// lookOr is look, where failed hears why it couldn't, unless the user asked:
// then the dialog says so. It goes on looking.
func (q *SignIn) lookOr(asked, again bool, failed func(error)) {
	a, was := q.a, q.Need.Peek()
	var n *core.SignInNeed
	work := func() (err error) {
		if q.Agent != "" {
			n, err = a.Core.LoginNeed(q.Agent, "", "", false)
		} else {
			n, err = a.Core.LoginNeed("", was.Harness, q.host, again)
		}
		return err
	}
	done := func() {
		if a.SignIn.Peek() != q {
			return
		}
		if n == nil {
			q.found("")
			return
		}
		q.Need.Set(*n)
		if asked {
			q.Said.Set("There's still no login that agents can use.")
		}
		q.every(q.watch)
	}
	if asked {
		q.Call.Run(work, done)
		return
	}
	Go(a, func() (struct{}, error) { return struct{}{}, work() }, func(_ struct{}, err error) {
		if err != nil {
			if a.SignIn.Peek() == q {
				failed(err)
				q.every(q.watch)
			}
			return
		}
		done()
	})
}

// Here signs in on the machine whose login agents reuse.
func (q *SignIn) Here() {
	a, need, pick := q.a, q.Need.Peek(), q.Pick.Peek()
	if q.Run.Peek() != nil || q.Fresh.Peek() {
		return
	}
	q.Said.Set("")
	q.Began.Set(time.Now())
	var run *core.SignInRun
	q.Call.Run(func() (err error) { run, err = a.Core.SignIn(need.Harness, need.Host, pick); return err }, func() {
		if a.SignIn.Peek() != q { // closed meanwhile
			q.drop()
			return
		}
		q.Term = a.SignInTerminal(*run)
		q.Run.Set(run)
		q.every(q.follow)
	})
}

func (q *SignIn) follow() {
	a, need, run := q.a, q.Need.Peek(), q.Run.Peek()
	if run == nil {
		return
	}
	Go(a, func() (*core.SignInRun, error) { return a.Core.SignInStatus(need.Harness, need.Host) }, func(now *core.SignInRun, err error) {
		if a.SignIn.Peek() != q || q.Run.Peek() != run {
			return
		}
		if err == nil {
			q.bad = 0
		} else {
			q.bad++
		}
		switch {
		case err != nil && q.bad < 8:
			q.every(q.follow) // the daemon restarts, or the machine is away for a moment
		case err != nil:
			q.stop()
			q.Said.Set("The sign-in ended: " + err.Error())
			q.watch()
		case now.Found != "":
			q.found(now.Found)
		case now.Exited:
			q.Run.Set(now)
			q.Said.Set(ended(now.Code))
		default:
			q.every(q.follow)
		}
	})
}

func ended(code int) string {
	if code != 0 {
		return "The sign-in stopped before it was done. What it said last is above."
	}
	return "The sign-in ended, and there's still no login that agents can use."
}

// found: there's a login. What waited starts.
func (q *SignIn) found(what string) {
	n := q.Need.Peek()
	text := "Agents that reuse it have it now."
	if what != "" {
		text = "Found: " + what + ". " + text
	}
	q.a.Toast(ui.Toast{ID: "signin", Type: "success", Title: "Signed in to " + n.Label + " on " + n.Where(), Description: text})
	q.end(true)
}

// Again goes back from a sign-in that made no login to the choices.
func (q *SignIn) Again() {
	q.stop()
	q.Said.Set("")
	q.lookOr(false, q.again, func(err error) { q.Said.Set("Couldn't look for the login again: " + err.Error()) })
}

// Failed says that the sign-in on screen ended without a login.
func (q *SignIn) Failed() bool { r := q.Run.Get(); return r != nil && r.Exited }

// ForAgent has the agent sign in itself, in its window, from now on.
func (q *SignIn) ForAgent() {
	n := q.Need.Peek()
	if q.Fresh.Peek() || !n.CanAgent() {
		return
	}
	q.Call.Run(func() error { return q.a.Core.OwnLogin(q.Agent, n.Harness) }, func() {
		q.a.Toast(ui.Toast{ID: "signin", Title: q.Agent + " signs in by itself from now on", Description: n.AgentHow + " No other agent gets that login."})
		q.end(true)
	})
}

// Cancel closes it: nothing starts, and a sign-in under way ends.
func (q *SignIn) Cancel() {
	q.a.noLogin = q.Need.Peek().Harness
	q.end(false)
}

// stop ends the sign-in and its terminal.
func (q *SignIn) stop() {
	q.n++
	if q.Run.Peek() == nil {
		return
	}
	q.close()
	q.Run.Set(nil)
	q.drop()
}

// close lets go of the sign-in's terminal.
func (q *SignIn) close() {
	if q.Term != nil {
		q.Term.Close()
		q.Term = nil
	}
}

// askedSignIn is SignIn's Request. A sign-in under way ends with the dialog
// that shows it, which opens again at the choices.
func (a *App) askedSignIn() Request {
	return Request{func() bool { return a.SignIn.Get() != nil }, func() func() {
		q := a.SignIn.Peek()
		if q == nil {
			return nil
		}
		q.stop()
		a.SignIn.Set(nil)
		return func() { a.showSignIn(q) }
	}}
}

func (q *SignIn) drop() {
	n := q.Need.Peek()
	Go(q.a, func() (struct{}, error) { return struct{}{}, q.a.Core.EndSignIn(n.Harness, n.Host) }, func(struct{}, error) {})
}

func (q *SignIn) end(ok bool) {
	a := q.a
	if a.SignIn.Peek() != q {
		return
	}
	q.stop()
	a.SignIn.Set(nil)
	if !q.Call.Busy.Peek() {
		q.Call.Reset()
	}
	q.then(ok)
	if len(a.signNext) == 0 || a.SignIn.Peek() != nil {
		return
	}
	next := a.signNext[0]
	a.signNext = a.signNext[1:]
	if ok && next.Need.Peek().Harness == q.Need.Peek().Harness { // the same login may do for it too
		a.SignIn.Set(next)
		next.look(false, false)
		return
	}
	a.Fresh(next.Fresh)
	a.SignIn.Set(next)
	next.watch()
}
