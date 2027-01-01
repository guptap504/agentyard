package app

import (
	"slices"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/bugs"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/report"
)

// A bug in one part ends that part, not the app:
//
//   - A part that breaks as it's made, follows its signals or draws shows its
//     fallback in its place (Part), or closes with a toast (Overlay).
//   - A handler, a shortcut, a menu's item, what's posted or a timer ends
//     there, with a toast; so does a goroutine (package crash), and Go's and
//     the Calls' get the panic as their error.
//
// All of them go to bugs.log. CatchBugs turns the last two on once the window
// has drawn: a version that breaks before that ends, for the updater to put
// the old one back.

// catching is what App keeps of all that.
type catching struct {
	log *bugs.Log

	mu     sync.Mutex
	recent []*panicked // the last few, the newest last

	on   bool                 // main thread, as all below
	told map[string]time.Time // when each was last heard of
}

// panicked is a panic the app heard of, known by its stack.
type panicked struct {
	stack  *byte
	placed bool // a part's fallback says so
}

// CatchBugs has the app go on after a panic, from now until it closes.
func (a *App) CatchBugs() {
	if a.bugs.on { // by the window before
		return
	}
	a.bugs.on = true
	crash.Handle(func(e *crash.Error, told bool) { a.caught(e.Value, e.Stack, told) })
	ui.OnPanic(func(p *ui.PanicError) { a.caught(p.Value, p.Stack, false) })
	a.offs = append(a.offs, func() { crash.Handle(nil); ui.OnPanic(nil) })
}

// caught hears of a panic, on any goroutine and in the middle of anything.
func (a *App) caught(value any, stack []byte, told bool) {
	part := bugs.PartOf(stack)
	a.bugs.log.Note(part, value, stack)
	p := a.bugs.hear(stack)
	if told {
		return
	}
	a.Post(func() {
		if !a.bugs.isPlaced(p) {
			a.bugToast(part+" hit a bug", "The rest of agentyard goes on, but what was just asked for may not have been done.", part, value, stack, nil)
		}
	})
}

func (c *catching) hear(stack []byte) *panicked {
	p := &panicked{}
	if len(stack) > 0 {
		p.stack = &stack[0]
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.recent = append(c.recent, p); len(c.recent) > 16 {
		c.recent = slices.Delete(c.recent, 0, 1)
	}
	return p
}

func (c *catching) isPlaced(p *panicked) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return p.placed
}

// place says that a part shows this one, and whether it was heard of before.
func (c *catching) place(stack []byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range c.recent {
		if len(stack) > 0 && p.stack == &stack[0] {
			p.placed = true
			return true
		}
	}
	return false
}

// broke takes an error a part broke on, and says it in one line.
func (a *App) broke(part string, err error) (value any, stack []byte) {
	p, ok := err.(*ui.PanicError)
	if !ok { // a fetch's
		return err, nil
	}
	if a.opts.OnBroken != nil {
		a.opts.OnBroken(part, p)
	}
	if !a.bugs.place(p.Stack) {
		a.bugs.log.Note(part, p.Value, p.Stack)
	}
	return p.Value, p.Stack
}

// details is what Copy details copies.
func (a *App) copyDetails(part string, value any, stack []byte) {
	a.Copy(bugs.Text(a.Core.Info().Version, part, value, stack, time.Now()))
}

// ReportAsk is a report to write: of an error, or of what the user saw.
type ReportAsk struct {
	Agent   string // the one it may be about
	Problem *report.Problem
}

// ReportProblem opens the report of a problem, nil for one that only the user
// knows of. Nothing is sent from there but by them.
func (a *App) ReportProblem(p *report.Problem) {
	ask := &ReportAsk{Problem: p}
	if v := a.View.Peek(); v.Kind == Agent {
		ask.Agent = v.Agent
	}
	a.Settings.Set(false) // one dialog at a time
	a.Report.Set(ask)
}

// reports is a toast's button that reports p, or for a bug in that very
// dialog copies it.
func (a *App) reports(t *ui.Toast, p *report.Problem, copied func()) {
	if p.Part == bugs.Part("problem") {
		t.Action, t.OnAction = "Copy details", copied
		return
	}
	t.Action, t.OnAction = "Report…", a.AfterDialogs(*t, func() { a.ReportProblem(p) })
}

// Copy puts text on the clipboard, window or not.
func (a *App) Copy(text string) {
	if a.ctx != nil {
		a.ctx.WriteClipboard(text)
		return
	}
	a.Sys.Copy(text) // from the launcher, the window closed
}

// where says where the log is.
func (a *App) where() string {
	if f := a.bugs.log.File(); f != "" {
		return "It's written down in " + f + " and sent nowhere."
	}
	return ""
}

// bugToast tells of a bug with no place on screen. again, unless nil, tries
// what broke anew.
func (a *App) bugToast(title, text, part string, value any, stack []byte, again func()) {
	id := "bug:" + title
	if again == nil {
		key := title + crash.Line(value)
		last := a.bugs.told[key]
		if len(a.bugs.told) > 200 { // an agent may word them
			clear(a.bugs.told)
		}
		if a.bugs.told[key] = time.Now(); time.Since(last) < time.Second {
			return // a pointer moving over what's broken, say
		}
	}
	t := ui.Toast{ID: id, Type: "error", Title: title, Description: text + "\n" + crash.Line(value) + "\n" + a.where(), Timeout: -1}
	a.reports(&t, report.Panicked(part, value, stack), func() { a.copyDetails(part, value, stack) })
	if again == nil {
		delete(a.seconds, id)
		a.Toast(t)
		return
	}
	a.ToastAsk(t, "Try again", a.AfterDialogs(t, again), nil)
}

// LastCrash tells of what ended the app the last time, as the runtime wrote
// it down (bugs.Log.Fatal).
func (a *App) LastCrash(trace string) {
	if trace == "" {
		return
	}
	t := ui.Toast{ID: "crashed", Type: "warning", Title: "agentyard stopped the last time because of a bug", Description: "Agents went on. " + a.where(), Timeout: -1}
	a.reports(&t, report.Crashed("The app", trace), nil)
	a.Toast(t)
}

// Guard runs fn, a part of something shared by several (one feature's
// commands in the palette): if it panics the others go on, and a toast tells.
func Guard[T any](fn func() T) (v T) {
	ui.Catch(func() { v = fn() })
	return v
}

// Room is the place a part has, for what's shown there when it breaks.
type Room int

const (
	RoomFill    Room = iota // a whole pane or view
	RoomSection             // as high as it needs, among others
	RoomLine                // a bar's height, and maybe little width
	RoomIcons               // among a bar's buttons: no words, but in a tooltip
	RoomCorner              // over something, at its top right
)

// Part makes content, and if it hits a bug says so in its place: which part
// (name, as "The editor"), with Try again, which makes it anew, and Copy
// details. What's around it goes on.
func (a *App) Part(name string, room Room, content func()) {
	ui.Errored(func(err error, again func()) { a.fallback(name, room, err, again) }, content)
}

// Whole is Part for a window's whole contents. As the app starts it lets the
// panic end the app.
func (a *App) Whole(content func()) {
	ui.Errored(func(err error, again func()) {
		if !a.bugs.on {
			a.broke("The window", err)
			panic(err)
		}
		ui.Row().Style(kit.Wide, s.Height(44), s.NoShrink(true)).DragWindow()
		a.fallback("The window", RoomFill, err, again)
	}, content)
}

func (a *App) fallback(name string, room Room, err error, again func()) {
	value, stack := a.broke(name, err)
	title := name + " hit a bug and stopped."
	copied := func() { a.copyDetails(name, value, stack) }
	reported := func() { a.ReportProblem(report.Panicked(name, value, stack)) }
	note := func() ui.Element {
		return kit.Note(kit.Bad, icon.TriangleAlert, title, crash.Line(value), func() {
			if w := a.where(); w != "" {
				ui.Text(w).Style(s.Opacity(0.9)).Selectable()
			}
			ui.Row().Style(kit.Row, s.Gap(6), s.PaddingTop(4), s.Wrap(true)).Children(func() {
				kit.Button(kit.Outline, kit.SM, icon.RotateCw, "Try again", again)
				kit.Button(kit.Ghost, kit.SM, icon.MessageSquareText, "Report…", reported)
				kit.Button(kit.Ghost, kit.SM, icon.Copy, "Copy details", copied)
			})
		})
	}
	switch room {
	case RoomFill:
		ui.ScrollView().Style(kit.Fill, s.MinHeight(0)).Children(func() {
			ui.Column().Style(kit.Wide, s.Align(s.Center), s.Padding(24)).Children(func() {
				note().Style(s.MaxWidth(560))
			})
		})
	case RoomSection:
		note()
	default:
		box := ui.Row().Role(ui.RoleAlert).Style(kit.Row, s.Gap(4), s.Padding(2, 4, 2, 8), s.Radius(8), s.FontSize(12), s.MinWidth(0), s.Shrink(1), kit.BadLook).Children(func() {
			ui.Icon(icon.TriangleAlert).Style(kit.I14)
			if room != RoomIcons {
				ui.Text(name+" hit a bug").Style(kit.One, s.Shrink(1)).Tooltip(crash.Line(value) + "\n" + a.where())
			}
			kit.IconButton(kit.XS, icon.RotateCw, "Try again", "", again)
			kit.IconButton(kit.XS, icon.MessageSquareText, "Report…", "", reported)
			kit.IconButton(kit.XS, icon.Copy, "Copy details", "", copied)
		})
		if room == RoomIcons {
			box.Label(name+" hit a bug").Tooltip(name+" hit a bug: "+crash.Line(value)+"\n"+a.where()).Style(s.NoShrink(true), s.Padding(0, 2, 0, 6))
		}
		if room == RoomCorner {
			box.Style(s.Position(s.Absolute), s.Top(8), s.Right(8))
		}
	}
}

// Overlay makes dialogs, which have no place for a fallback: one that breaks
// closes, with a toast that opens it again. name is the feature's, and open
// what it opens on.
func (a *App) Overlay(name string, content func(), open ...Request) {
	on := ui.NewSignal(true)
	var tries []time.Time
	var back func() // opens what was asked for last
	off := false    // it broke too often; what's asked of it tries again
	ui.Watch(func() bool { return slices.ContainsFunc(open, func(r Request) bool { return r.Asked() }) }, func(asked, _ bool) {
		if asked && off {
			off = false
			on.Set(true)
		}
	})
	ui.Errored(func(err error, again func()) {
		part := bugs.Part(name)
		value, stack := a.broke(part, err)
		a.Post(func() {
			// What it made goes first, with what would keep a dialog open.
			on.Set(false)
			again()
			now := time.Now()
			tries = append(slices.DeleteFunc(tries, func(t time.Time) bool { return now.Sub(t) > 10*time.Second }), now)
			if len(tries) == 1 {
				back = nil // else it's what broke just before, and closed them
			}
			for _, r := range open {
				if fn := r.Take(); fn != nil {
					back = fn
				}
			}
			off = len(tries) >= 3 // it breaks as it's made, or opens by itself
			on.Set(!off)
			a.bugToast(part+" hit a bug and closed", "The rest of agentyard goes on.", part, value, stack, func() {
				off = false
				on.Set(true)
				if back != nil {
					back()
				}
			})
		})
	}, func() { ui.Show(on, content) })
}

// Request is a signal something opens on.
type Request struct {
	Asked func() bool // that it's to be open; follows the signal
	// Take closes it, and returns what opens it again, nil if it wasn't open.
	Take func() (again func())
}

// Asked is the Request of a signal.
func Asked[T comparable](v *ui.Signal[T]) Request {
	var zero T
	return Request{func() bool { return v.Get() != zero }, func() func() {
		was := v.Peek()
		if was == zero {
			return nil
		}
		v.Set(zero)
		return func() { v.Set(was) }
	}}
}

// Requests are what the dialogs of a feature open on (App's requests).
func (a *App) Requests(feature string) []Request {
	switch feature {
	case "add":
		return []Request{Asked(a.AddProject)}
	case "machines":
		return []Request{Asked(a.AddMachine), Asked(a.HostSheet), Asked(a.RemoveMachine)}
	case "agent":
		return []Request{Asked(a.AgentSettings), Asked(a.AddSubagent), Asked(a.RepoSpec), a.askedSignIn()}
	case "harnesses":
		return []Request{Asked(a.MoreAgents)}
	case "scheduled":
		return []Request{Asked(a.Schedule)}
	case "system":
		return []Request{Asked(a.StopAgentyard), Asked(a.Shortcuts)}
	case "settings":
		return []Request{Asked(a.Settings), Asked(a.ImportSettings)}
	case "problem":
		return []Request{Asked(a.Report)}
	case "editor":
		return []Request{Asked(a.Recovered)}
	}
	return nil
}
