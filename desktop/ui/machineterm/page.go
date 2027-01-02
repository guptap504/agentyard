package machineterm

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
)

// Page draws host's terminal ("" is this computer), filling its parent: its
// tabs, and the one on screen. A machine with no shell gets one as the user
// comes here.
func (v *View) Page(host func() string) {
	ui.DynamicOn(host, func(h string) { v.machine(h).page() })
}

// maxTerms is how many terminals a visit keeps. One let go attaches again,
// with its history, when it's shown next.
const maxTerms = 8

func (m *machine) page() {
	a, v := m.a, &visit{terms: map[string]*app.Term{}, first: true, wait: func() {}}
	made := ui.NewSignalFunc[[]string](nil, slices.Equal) // those with a terminal, the one on screen last
	ui.OnCleanup(func() {
		v.wait()
		for _, t := range v.terms {
			t.Close()
		}
		v.terms = map[string]*app.Term{}
		if m.visit == v {
			m.visit = nil
		}
	})
	m.visit = v

	focus := func(window string) {
		a.TakeFocus(func() bool { return ui.Untrack(m.at.Get) == window }, func() bool {
			if t := v.terms[window]; t != nil {
				t.Focus()
				return true
			}
			return false
		})
	}
	// keep has a terminal for the one on screen, and lets go of those that are
	// gone or were on screen long ago.
	keep := func() {
		if m.visit != v {
			return
		}
		at, all := m.at.Peek(), m.list.Peek()
		now := slices.DeleteFunc(slices.Clone(made.Peek()), func(w string) bool { return w == at || index(all, w) < 0 })
		if at != "" {
			now = append(now, at)
		}
		now = now[max(0, len(now)-maxTerms):]
		for w, t := range v.terms {
			if !slices.Contains(now, w) {
				t.Close()
				delete(v.terms, w)
			}
		}
		if at != "" && v.terms[at] == nil {
			v.terms[at] = m.newTerm(at)
		}
		for w, t := range v.terms {
			t.SetShown(w == at)
		}
		made.Set(now)
	}
	type now struct {
		at  string
		all []core.MachineShell
	}
	ui.WatchFunc(func() now { return now{m.at.Get(), m.list.Get()} }, func(x, was now) {
		keep()
		if x.at != was.at { // at first too
			focus(x.at)
		}
	}, func(a, b now) bool { return a.at == b.at && slices.Equal(a.all, b.all) })
	m.look()
	first := true
	ui.Watch(m.there, func(on, _ bool) {
		if on && !first {
			m.back()
		}
		first = false
	})
	a.Take(app.OnPage{Do: m.do,
		Focus: func() bool {
			t := m.term()
			if t != nil {
				t.Focus()
			}
			return t != nil
		},
		Front: func(on bool) {
			for _, t := range v.terms {
				t.SetFront(on)
			}
		}})
	ui.Watch(func() bool { return a.Dark.Get() || a.TermDark.Get() }, func(on, _ bool) {
		for _, t := range v.terms {
			t.SetDark(on)
		}
	})
	ui.Watch(a.TermSize.Get, func(n, _ float32) {
		for _, t := range v.terms {
			t.SetSize(n)
		}
	})
	term := func() *app.Term { at := m.at.Get(); made.Get(); return v.terms[at] }
	m.v.find.Follow(term)

	some := func() bool { return len(m.list.Get()) > 0 }
	ui.Column().Role(ui.RoleGroup).Label("Terminal of "+m.name()).Style(kit.Fill, s.Gap(8)).Children(func() {
		ui.Show(some, func() {
			ui.Row().Style(kit.Row, kit.Wide, s.NoShrink(true), s.Gap(4)).Children(m.tabs)
			kit.ErrorBox(m.failed.Get)
		})
		ui.ZStack().Style(kit.Wide, s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Show(some, func() {
				ui.ZStack().Style(kit.Fill, s.Radius(10), s.BorderWidth(1), s.BorderColor(kit.Ring), s.Overflow(s.Clip), s.Padding(6), s.Dynamic(func() s.Attr {
					return s.Background(kit.Terminal(a.Dark.Get() || a.TermDark.Get()).Background)
				})).Children(func() {
					ui.For(made, func(w string) string { return w }, func(w string) {
						ui.Column().Style(kit.Fill).Hidden(func() bool { return m.at.Get() != w }).Children(func() {
							a.Part("The terminal", app.RoomFill, func() {
								if t := v.terms[w]; t != nil {
									t.View()
								}
							})
						})
					})
					ui.DynamicOn(term, func(t *app.Term) {
						if t != nil {
							m.v.find.Over(a, t, "A program on "+m.name())
						}
					})
				})
			})
			ui.Show(func() bool { return !some() }, m.empty)
		})
	})
}

// there says whether the machine can be asked: its link is up, and the daemon
// runs here.
func (m *machine) there() bool {
	snap := m.a.Snap.Get()
	if snap.Daemon == nil {
		return false
	}
	return m.host == "" || slices.ContainsFunc(snap.Links, func(l control.LinkInfo) bool { return l.Host == m.host && l.Up })
}

// empty is the page of a machine with no shell to show: why, and what to do.
func (m *machine) empty() {
	a := m.a
	type state struct{ what, why string }
	ui.DynamicOn(func() state {
		switch failed := m.failed.Get(); {
		case m.opening.Get() > 0:
			return state{what: "opening"}
		case a.Snap.Get().Daemon == nil:
			return state{what: "no daemon"}
		case !m.there():
			return state{what: "away"}
		case failed != "":
			return state{"failed", failed}
		case m.unheard.Get() != "":
			return state{"failed", m.unheard.Get()}
		case !m.known.Get():
			return state{what: "looking"}
		}
		return state{"none", m.early.Get()}
	}, func(st state) {
		switch st.what {
		case "opening", "looking":
			say := map[string]string{"opening": "Opening a shell on " + m.name() + "…", "looking": "Looking for your shells on " + m.name() + "…"}[st.what]
			ui.Row().Role(ui.RoleStatus).Label(say).Style(kit.Fill, kit.Row, s.Justify(s.Center), s.Gap(8), kit.Small).Children(func() {
				kit.Spinner(14)
				ui.Text(say)
			})
		case "no daemon":
			kit.Empty("machines", "agentyard's background process isn't running", "The terminal opens once it does.",
				func() {
					kit.Button(kit.Outline, kit.SM, icon.Play, "Start agentyard", func() { a.Act("Starting agentyard", a.Core.StartDaemon) })
				})
		case "away":
			kit.Empty("machines", m.name()+" isn't connected", "Its terminal opens by itself once it is. Shells that are open there go on.")
		case "failed":
			ui.Column().Style(kit.Fill, s.Align(s.Center), s.Justify(s.Center), s.Padding(24)).Children(func() {
				ui.Column().Style(kit.Wide, s.MaxWidth(520)).Children(func() {
					kit.Note(kit.Bad, icon.TriangleAlert, "The terminal can't open", st.why, func() {
						kit.Button(kit.Outline, kit.SM, icon.RefreshCw, "Try again", m.again).Style(s.AlignSelf(s.Start), s.Margin(4, 0, 0, 0))
					})
				})
			})
		default:
			body := "Open one to work on " + m.name() + " itself, in your home folder. It goes on when you close agentyard, and no agent is shown it."
			if st.why != "" {
				body = "The last one ended as soon as it began: " + st.why + ". See that your account's login shell works there."
			}
			kit.Empty("resting", "No shell is open", body, func() {
				kit.KeyButton(kit.Outline, kit.SM, icon.Plus, "New shell", a.Keys.Label(keys.NewShell), m.open)
			})
		}
	})
}

// tabs are in a row with what opens one more.
func (m *machine) tabs() {
	a := m.a
	at := func() int { return index(m.list.Get(), m.at.Get()) }
	sel := ui.NewSignal(ui.Untrack(at))
	els := map[string]ui.Element{}
	ui.Watch(at, func(i, _ int) {
		sel.Set(i) // the tabs of the list as it is by now
		window := m.at.Peek()
		kit.NextFrame(func() {
			if el := els[window]; el.Valid() {
				el.ScrollIntoView(ui.ScrollIntoViewOptions{})
			}
		})
	})
	closing := false
	ui.Watch(sel.Get, func(i, _ int) {
		if all := m.list.Peek(); !closing && i >= 0 && i < len(all) {
			m.show(all[i].Window)
		}
	})
	tabs := ui.TabsBase(sel)
	tabs.OnClose(func(i int) {
		// The control chooses the next one itself, as if this one was gone.
		closing = true
		kit.NextFrame(func() {
			closing = false
			sel.Set(ui.Untrack(at))
		})
		if all := m.list.Peek(); i < len(all) {
			m.close(all[i].Window)
		}
	})
	tabs.List.Label("Shells").Style(kit.Row, s.Shrink(1), s.MinWidth(72), s.Gap(4), s.Overflow(s.ScrollX)).Scrollbars(false).Children(func() {
		ui.For(func() []string {
			var out []string
			for _, x := range m.list.Get() {
				out = append(out, x.Window)
			}
			return out
		}, func(w string) string { return w }, func(w string) { els[w] = m.tab(w, tabs) })
	})
	kit.IconButton(kit.SM, icon.Plus, "New shell on "+m.name(), a.Keys.Label(keys.NewShell), m.open)
	ui.Show(func() bool { return m.opening.Get() > 0 }, func() { kit.Spinner(14).Label("Opening a shell") })
}

func (m *machine) tab(window string, tabs *ui.TabsParts) ui.Element {
	a := m.a
	shell := func() core.MachineShell {
		all := m.list.Get()
		if i := index(all, window); i >= 0 {
			return all[i]
		}
		return core.MachineShell{} // on its way out
	}
	name := func() string { return title(shell()) }
	shown := func() bool { return m.at.Get() == window }
	el := tabs.Tab().Group().Label(name).Style(kit.TabLook, s.PaddingRight(6))
	el.OnPointer(func(e ui.PointerEvent) {
		switch {
		case e.Kind != ui.PointerRelease:
		case e.Button == 2: // a middle click, as in a browser
			m.close(window)
		case e.Button == 0 && ui.Untrack(shown):
			kit.NextFrame(func() { a.ToView() }) // what's typed next is for it
		}
	})
	el.Children(func() {
		ui.Icon(icon.Shell).Style(kit.I14)
		ui.Text(name).Style(s.SingleLine(true), s.MaxWidth(200))
		ui.Text(func() string {
			if i := index(m.list.Get(), window); i >= 0 && i < 9 {
				return a.Keys.Label(keys.WindowAt(i))
			}
			return ""
		}).Style(s.FontSize(10), s.SingleLine(true), s.TextColor(kit.Muted70))
		tabs.CloseButton().Label("Close "+ui.Untrack(name)).Style(kit.Row, s.Justify(s.Center), s.Size(16, 16), s.Radius(4), s.GroupHover(s.Opacity(1)), s.Hover(s.Background(kit.Faint)), s.Dynamic(func() s.Attr {
			if shown() {
				return s.Opacity(1)
			}
			return s.Opacity(0)
		})).Children(func() { ui.Icon(icon.X).Style(kit.I12) })
	})
	el.Tooltip(func() string {
		x := shell()
		text := x.Label + " on " + m.name()
		if x.Program != "" {
			text += ", running " + kit.Visible(x.Program)
		}
		if x.Dir != "" {
			text += ", in " + kit.Visible(x.Dir)
		}
		return text
	})
	return el
}
