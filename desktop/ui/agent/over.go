package agent

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// finder is the find bar's state. The text stays for the next time.
type finder struct {
	open  *ui.Signal[bool]
	text  *ui.Signal[string]
	again *ui.Signal[int] // ⌘F while it's open: back to its field
}

func (f *finder) show(a *app.App) bool {
	t := a.Term.Peek()
	if t == nil {
		return false
	}
	if f.open.Peek() {
		f.again.Set(f.again.Peek() + 1)
		return true
	}
	f.open.Set(true)
	return true
}

// follow closes the bar as another terminal shows: its matches were this
// one's.
func (f *finder) follow(a *app.App) {
	ui.Watch(a.Term.Get, func(_, was *app.Term) {
		if was != nil && f.open.Peek() {
			was.Find("")
		}
		f.open.Set(false)
	})
}

func (f *finder) close(t *app.Term) {
	f.open.Set(false)
	t.Find("")
	t.Focus()
}

// over is what lies on the terminal on screen: the find bar, how its
// connection is when it isn't there, and that a program in it copied.
func (v *view) over(agent string) {
	a := v.a
	ui.DynamicOn(a.Term.Get, func(t *app.Term) {
		if t == nil {
			return
		}
		ui.Show(v.find.open, func() { v.find.bar(a, t) })
		v.connection(t)
		unsent(t)
		copied(a, t)
		ui.DynamicOn(t.Link.Get, func(link string) {
			if link == "" {
				return
			}
			app.LinkNote(link)
		})
	})
}

// bar searches the terminal: the next match is the one before it, toward
// older output.
func (f *finder) bar(a *app.App, t *app.Term) {
	a.FindBar(app.FindBar{Label: "Find in the terminal", Text: f.text, Again: f.again, Found: t.Found.Get, Up: true, Search: t.Find,
		Next: t.FindNext, Previous: t.FindPrevious, Close: func() { f.close(t) }})
}

// lostFor is how long a connection may be away before it's said: most are
// back at once.
const lostFor = 700 * time.Millisecond

// connection says that nothing shows yet, which takes a while on another
// machine, or that what shows is old: the terminal lost its window and tries
// again by itself, or the window is over. What's typed then goes nowhere, but
// for text in the first seconds, which waits for the window.
func (v *view) connection(t *app.Term) {
	c, lost, slow := ui.Current(), ui.NewSignal(false), ui.NewSignal(false)
	cancel := func() {}
	look := func(st app.TermState) {
		cancel()
		cancel = func() {}
		switch st {
		case app.TermConnecting:
			cancel = c.After(lostFor, func() { slow.Set(true) })
		case app.TermRetrying:
			if !lost.Peek() {
				cancel = c.After(lostFor, func() { lost.Set(true) })
			}
		case app.TermLive:
			for _, x := range []*ui.Signal[bool]{lost, slow} {
				if x.Peek() { // the first look is as this is built, when nothing may be set
					x.Set(false)
				}
			}
		}
	}
	state := func() app.TermState { return t.Status.Get().State }
	ui.Watch(state, func(now, _ app.TermState) { look(now) })
	look(ui.Untrack(state))
	ui.OnCleanup(func() { cancel() })
	ui.DynamicOn(func() string {
		switch {
		case state() == app.TermEnded:
			return "ended"
		case lost.Get():
			return "lost"
		case slow.Get():
			return "slow"
		}
		return ""
	}, func(what string) {
		if what == "" {
			return
		}
		if what == "slow" {
			const say = "Connecting to this window…"
			ui.Row().Role(ui.RoleStatus).Label(say).PassThrough(true).Style(app.Floating, s.Bottom(12), s.Left(12), s.Gap(8), s.Padding(6, 10)).Children(func() {
				kit.Spinner(14)
				ui.Text(say)
			})
			return
		}
		say, ask := "Lost the connection to this window. Trying again…", "Try now"
		if what == "lost" && !t.Shown {
			say = "Can't connect to this window yet. Trying again…"
		}
		if what == "ended" {
			say, ask = "This window's connection ended.", "Open it again"
		}
		ui.Row().Role(ui.RoleStatus).Label(say).Style(app.Floating, s.Bottom(12), s.Left(12), s.Gap(8), s.Padding(6, 6, 6, 10), s.MaxWidth(s.Percent(80))).Children(func() {
			ui.Icon(icon.Unplug).Style(kit.I14, s.TextColor(kit.Amber))
			ui.Column().Style(s.Shrink(1), s.MinWidth(0)).Children(func() {
				ui.Text(say)
				why := func() string { return t.Status.Get().Why }
				ui.Show(func() bool { return why() != "" }, func() { ui.Text(why).Style(kit.Muted, kit.One, s.MaxWidth(420)).TooltipTruncated() })
			})
			kit.Button(kit.Outline, kit.XS, icon.RefreshCw, ask, func() {
				t.Retry()
				t.Focus()
			})
		})
	})
}

// unsentFor is how long the note of lost keys stays with nothing to choose.
const unsentFor = 10 * time.Second

// unsent says that keys typed while it wasn't connected, or had only just
// shown, may not have got to the window, and types them again if the user
// wants that: agentyard doesn't by itself, as it can't tell what they'd do
// now, nor whether the first got there. They aren't shown, as they may be a
// password.
func unsent(t *app.Term) {
	c := ui.Current()
	done := func(again bool) {
		t.Unsent.Set(app.TermUnsent{})
		t.Resend(again)
		t.Focus()
	}
	ui.DynamicOn(func() app.TermUnsent {
		if t.Status.Get().State != app.TermLive {
			return app.TermUnsent{}
		}
		return t.Unsent.Get()
	}, func(u app.TermUnsent) {
		if u.Keys == 0 {
			return
		}
		say := fmt.Sprintf("The last %d keys you typed may not have arrived: this window wasn't ready", u.Keys)
		if u.Keys == 1 {
			say = "The last key you typed may not have arrived: this window wasn't ready"
		}
		ui.Row().Role(ui.RoleStatus).Label(say).Style(app.Floating, s.Bottom(12), s.Left(12), s.Gap(8), s.Padding(6, 6, 6, 10), s.MaxWidth(s.Percent(80))).Children(func() {
			ui.Icon(icon.Unplug).Style(kit.I14, s.TextColor(kit.Amber))
			ui.Text(say).Style(s.Shrink(1), s.MinWidth(0))
			if u.Again {
				kit.Button(kit.Outline, kit.XS, nil, "Type them again", func() { done(true) })
			} else {
				ui.OnCleanup(c.After(unsentFor, func() { t.Unsent.Set(app.TermUnsent{}) }))
			}
			kit.IconButton(kit.XS, icon.X, "Dismiss", "", func() { done(false) })
		})
	})
}

// copiedFor is how long the note of a copy stays.
const copiedFor = 2500 * time.Millisecond

// copied says that a program in the terminal put text on the clipboard. It
// may, so that copying from an agent works; the user should know that what
// they copied before is gone.
func copied(a *app.App, t *app.Term) {
	c, on := ui.Current(), ui.NewSignal(false)
	cancel := func() {}
	changed(t.Copies.Get, func(int) {
		cancel()
		on.Set(true)
		cancel = c.After(copiedFor, func() { on.Set(false) })
	})
	ui.OnCleanup(func() { cancel() })
	who := "A program in " + t.Agent
	for _, w := range a.PeekTabs(t.Agent).Windows {
		if w.ID == t.Window && w.Agent {
			who = t.Agent
		}
	}
	ui.Show(on, func() {
		ui.Row().Role(ui.RoleStatus).Label(who+" copied to the clipboard").PassThrough(true).Style(app.Floating, s.Bottom(12), s.Left(12), s.Gap(6), s.Padding(6, 10), kit.Muted).Children(func() {
			ui.Icon(icon.Copy).Style(kit.I12)
			ui.Text(who + " copied to the clipboard")
		})
	})
}
