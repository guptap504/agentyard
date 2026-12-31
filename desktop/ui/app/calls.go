package app

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/report"
)

// Every call to core that may take time runs off the main thread, through
// one of these:
//
//	a.Act("Stopping web", func() error { return a.Core.Stop("web") })   // a click: only a failure says anything
//	call := a.NewCall()                                                // a form: its own busy state and error
//	res := app.NewLoad(a, func() (T, error) { … })                      // something shown: its value, error, busy

// Go runs work off the main thread, then done on it with what it gave.
func Go[T any](a *App, work func() (T, error), done func(T, error)) {
	a.pending.Add(1)
	go func() {
		var v T
		err := crash.Do(func() (err error) { v, err = work(); return err })
		a.Post(func() {
			done(v, err)
		})
		a.pending.Add(-1)
	}()
}

// Act runs work for a click on something with no place of its own for an
// error: a failure shows as a toast, "<what> failed", until it's closed.
// then, on the main thread, follows a success.
func (a *App) Act(what string, work func() error, then ...func()) {
	Go(a, func() (struct{}, error) { return struct{}{}, work() }, func(_ struct{}, err error) {
		if err != nil {
			a.Fail(what, err)
			return
		}
		a.CloseToast("act:" + what)
		for _, fn := range then {
			fn()
		}
	})
}

// Fail shows that something failed.
func (a *App) Fail(what string, err error) {
	c := a.ctx
	t := ui.Toast{ID: "act:" + what, Type: "error", Title: what + " failed", Description: err.Error(), Timeout: -1, Action: "Copy",
		OnAction: func() {
			if c != nil {
				c.WriteClipboard(what + " failed: " + err.Error())
			}
		}}
	a.ToastAsk(t, "Report…", a.AfterDialogs(t, func() { a.ReportProblem(&report.Problem{Part: what, Error: err.Error()}) }), nil)
}

// Hint says briefly why what was just asked for did nothing.
func (a *App) Hint(title, text string) {
	a.Toast(ui.Toast{ID: "hint", Title: title, Description: text})
}

// Toast shows a message at the window's corner; one with the ID of another
// takes its place. Types: "error", "warning", "success". Use it for what
// has no place on screen, not to say that a click worked.
func (a *App) Toast(t ui.Toast) {
	// An agent's words may be in it, or git's about its files.
	t.Title, t.Description = kit.Calm(cut(t.Title, 300)), kit.Calm(cut(t.Description, 2000))
	if a.ctx == nil {
		a.toasts = append(a.toasts, t) // until there is a window
		return
	}
	id, closed := t.ID, t.OnClose
	t.OnClose = func() {
		kit.ToastCloses(id)
		if closed != nil {
			closed()
		}
	}
	a.ctx.AddToast(t)
}

func cut(text string, n int) string {
	if r := []rune(text); len(r) > n {
		return string(r[:n]) + "…"
	}
	return text
}

// ToastAsk is Toast with a second button beside its action, for a question
// that can wait. t needs an ID. open, if there is one, is what a press of its
// text does.
func (a *App) ToastAsk(t ui.Toast, second string, fn, open func()) {
	a.seconds[t.ID] = Second{second, fn, open}
	a.Toast(t)
}

// ToastGo is Toast for one whose button goes somewhere or opens something.
// It never does so over a dialog that's open: then it waits for that to close,
// and the toast says so.
func (a *App) ToastGo(t ui.Toast) {
	t.OnAction = a.AfterDialogs(t, t.OnAction)
	a.Toast(t)
}

// waiting is what a toast's button asked for while a dialog was open, or a
// question that came then. drop runs instead if the user closes its toast.
type waiting struct {
	toast     string
	run, drop func()
}

func (a *App) dialogOpen() bool { return kit.DialogOpen() || ui.Untrack(a.Picking) }

// Modal says that something is open over the window that takes it over: a
// dialog, a sheet or one of the lists. In a view it follows them.
func (a *App) Modal() bool {
	dialogs, picking := kit.Dialogs(), a.Picking() // both are followed
	return dialogs || picking
}

// Picking says that one of the lists over the window is open: commands,
// agents, files or a text in them. In a view it follows them.
func (a *App) Picking() bool {
	return a.Palette.Get() || a.Switcher.Get() || a.Files.Get() || a.FindInFiles.Get()
}

// AfterDialogs is run for a button of t, as ToastGo has it.
func (a *App) AfterDialogs(t ui.Toast, run func()) func() {
	return func() {
		if !a.dialogOpen() {
			run()
			return
		}
		a.wait(t, run, func() {})
	}
}

func (a *App) wait(t ui.Toast, run, drop func()) {
	a.CloseToast(t.ID) // which may tell of its end: the next one is another
	delete(a.seconds, t.ID)
	w := &waiting{t.ID, run, drop}
	a.waiting = append(a.waiting, w)
	a.Toast(ui.Toast{ID: t.ID, Type: t.Type, Title: t.Title, Description: "Next, once you close what's open here.", Timeout: -1, OnClose: func() {
		if i := slices.Index(a.waiting, w); i >= 0 {
			a.waiting = slices.Delete(a.waiting, i, i+1)
			drop()
		}
	}})
}

// question shows a dialog that a call's answer calls for, which may come when
// the user is in another one by now: then it waits for that to close, and a
// toast says so. It may go over the dialog it was asked for in, over (as
// kit.TopDialog had it then), or nil. drop is for a user who doesn't want it.
func (a *App) question(over any, id, title string, show, drop func()) {
	if a.ctx == nil || !a.dialogOpen() || over != nil && over == kit.TopDialog() {
		show()
		return
	}
	a.wait(ui.Toast{ID: id, Type: "warning", Title: title}, show, drop)
}

// DialogsClosed does what waits for it, up to what opens the next dialog. The
// shell calls it as the last one closes.
func (a *App) DialogsClosed() {
	if len(a.waiting) == 0 || a.dialogOpen() {
		return
	}
	w := a.waiting[0]
	a.waiting = a.waiting[1:]
	a.CloseToast(w.toast)
	w.run()
	if a.ctx != nil { // the next once it shows whether that opened one
		a.ctx.After(50*time.Millisecond, a.DialogsClosed)
	}
}

// Second is a toast's second button.
type Second struct {
	Label string
	Run   func()
	Open  func() // what a press of the toast's text does, nil for nothing
}

// SecondOf is that of the toast with an ID, for the shell, which draws them.
func (a *App) SecondOf(id string) Second { return a.seconds[id] }

// CloseToast takes a toast away.
func (a *App) CloseToast(id string) {
	if a.ctx != nil {
		a.ctx.CloseToast(id)
	}
}

// Call is an operation of a form or a dialog: whether it's under way, and
// what went wrong the last time, which the form shows in its place.
type Call struct {
	a    *App
	n    int
	Busy *ui.Signal[bool]
	Err  *ui.Signal[string]
}

func (a *App) NewCall() *Call {
	return &Call{a: a, Busy: ui.NewSignal(false), Err: ui.NewSignal("")}
}

// Run starts work unless it's already under way; then follows a success, on
// the main thread.
func (c *Call) Run(work func() error, then func()) {
	if c.Busy.Peek() {
		return
	}
	c.n++
	n := c.n
	c.Busy.Set(true)
	c.Err.Set("")
	Go(c.a, func() (struct{}, error) { return struct{}{}, work() }, func(_ struct{}, err error) {
		if n != c.n {
			return
		}
		c.Busy.Set(false)
		if err != nil {
			c.Err.Set(err.Error())
		} else if then != nil {
			then()
		}
	})
}

// Reset forgets the call under way and the last error, as a dialog opens
// anew.
func (c *Call) Reset() {
	c.n++
	c.Busy.Set(false)
	c.Err.Set("")
}

// Load is something read from core and shown. The last value stays while a
// new one is read, and when that fails.
type Load[T any] struct {
	a     *App
	fetch func() (T, error)
	n     int
	again bool
	// Value is the last one read; Ready is false until the first.
	Value *ui.Signal[T]
	Ready *ui.Signal[bool]
	Busy  *ui.Signal[bool]
	Err   *ui.Signal[string]
}

// NewLoad makes one; nothing is read before the first Reload.
func NewLoad[T any](a *App, fetch func() (T, error)) *Load[T] {
	var zero T
	return &Load[T]{a: a, fetch: fetch, Value: always(zero), Ready: ui.NewSignal(false), Busy: ui.NewSignal(false), Err: ui.NewSignal("")}
}

// Reload reads it again. While a read is under way, one more follows it,
// however often it's asked for.
func (l *Load[T]) Reload() {
	if l.Busy.Peek() {
		l.again = true
		return
	}
	l.Busy.Set(true)
	n := l.n
	Go(l.a, l.fetch, func(v T, err error) {
		if n != l.n {
			return
		}
		l.Busy.Set(false)
		if err != nil {
			l.Err.Set(err.Error())
		} else {
			l.Err.Set("")
			l.Value.Set(v)
			l.Ready.Set(true)
		}
		if l.again {
			l.again = false
			l.Reload()
		}
	})
}

// Set changes the value, as with the state a change answers with; a read
// under way, which may be older, is dropped.
func (l *Load[T]) Set(v T) {
	l.drop()
	l.Value.Set(v)
	l.Ready.Set(true)
}

// Fetch changes what is read, forgets the value, and reads the new one.
func (l *Load[T]) Fetch(fetch func() (T, error)) {
	var zero T
	l.drop()
	l.fetch = fetch
	l.Err.Set("")
	l.Value.Set(zero)
	l.Ready.Set(false)
	l.Reload()
}

func (l *Load[T]) drop() {
	l.n++
	l.again = false
	l.Busy.Set(false)
}

// Confirm asks a question that needs a yes, with the system's dialog, and
// then runs yes on the main thread. The button that has the keyboard is the
// safe one.
type Confirm struct {
	Title, Body string
	Action      string // the button that does it: "Remove", never "OK"
	Danger      bool   // it takes something away
	Run         func()
}

// Confirm shows it.
func (a *App) Confirm(q Confirm) {
	n := native.Question{Message: q.Title, Detail: q.Body, Buttons: []string{q.Action, "Cancel"}, Cancel: 1, Destructive: -1, Warning: q.Danger}
	if q.Danger {
		n.Destructive = 0
	}
	Go(a, func() (int, error) { return a.Sys.Ask(n) }, func(i int, err error) {
		if err != nil {
			a.Fail(q.Action, err)
		} else if i == 0 {
			q.Run()
		}
	})
}

// after runs fn on the main thread after d, whether a window is there or not.
func (a *App) after(d time.Duration, fn func()) {
	a.pending.Add(1)
	time.AfterFunc(d, func() {
		a.Post(fn)
		a.pending.Add(-1)
	})
}
