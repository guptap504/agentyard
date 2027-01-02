// Package shell is the app's window: its sidebar, headers and tabs, the
// views and dialogs the features plug in, the palette, toasts, notifications
// and menus. It draws app.App's state and has little of its own.
package shell

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/bugs"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/switcher"
)

const (
	barHeight = 44
)

// Shell draws an app. It outlives the window, as terminals do: View makes
// the window's content, again if the window is opened anew.
type Shell struct {
	a     *app.App
	live  *ui.Signal[[]tab] // the tabs made: they stay, hidden, while others show
	terms map[tab]*app.Term
	last  map[tab]int // when each terminal last showed, by turns
	turn  int
	note  notifier
	files *files // the project last gone through by name
	text  *texts // and the one last searched for a text
	// The window's own parts, for the keyboard (toControls).
	side, edge, head, toggle ui.Element
	wide                     *ui.Memo[float32] // the sidebar, while it shows
}

// tab is one of an agent's tabs that has a view: a window or a pane.
type tab struct {
	agent, id string
	pane      app.Pane
}

// New is the shell of an app with its features.
func New(a *app.App) *Shell {
	sh := &Shell{a: a, live: ui.NewSignalFunc[[]tab](nil, slices.Equal), terms: map[tab]*app.Term{}, last: map[tab]int{}}
	sh.note.start(a)
	app.On(a, func(e core.HostBack) {
		for t, term := range sh.terms {
			if strings.HasSuffix(t.agent, "@"+e.Host) {
				term.Retry()
			}
		}
	})
	return sh
}

// Close lets go of the terminals; the agents' windows go on.
func (sh *Shell) Close() {
	for t, term := range sh.terms {
		term.Close()
		delete(sh.terms, t)
	}
	sh.a.Term.Set(nil)
}

// View is the window's content. Each part of it that a feature draws, or that
// has much in it, breaks alone (app.Part).
func (sh *Shell) View() {
	a, c := sh.a, ui.Current()
	a.Attach(c)
	ui.OnCleanup(func() { a.Attach(nil) })
	a.Whole(sh.window)
	a.Part("The messages in the corner", app.RoomCorner, func() {
		kit.Toaster(func(id string) (string, func(), func()) {
			x := a.SecondOf(id)
			return x.Label, x.Run, x.Open
		}, func() bool { k := a.View.Get().Kind; return k == app.Messages || k == app.Home }, func() { a.ToView() })
	})
	idle := func() { a.Post(a.DialogsClosed) }
	kit.OnDialogs(func(open bool) {
		if !open {
			idle()
		}
	})
	ui.Watch(func() bool { return a.Picking() }, func(open, _ bool) {
		if !open {
			idle()
		}
	})
}

// behind is how blurred the window's content is: under a dialog, a sheet or a
// list it's there, but not to be read.
func (sh *Shell) behind() float64 {
	if sh.a.Modal() {
		return 5
	}
	return 0
}

func (sh *Shell) window() {
	a, c := sh.a, ui.Current()
	c.SetThemes(kit.Light, kit.Dark)
	dark := func() bool { return c.Theme().Dark }
	ui.Watch(dark, func(on, _ bool) {
		a.Dark.Set(on)
		a.Engine().SetDark(on)
	})
	a.Post(func() { a.Dark.Set(ui.Untrack(dark)) }) // a view's body writes no signal
	// The window's material shows behind the sidebar alone, where there is
	// one (macOS, Windows 11).
	vibrant := c.Vibrancy()
	c.Root().Style(s.Dynamic(func() s.Attr {
		if vibrant.Get() {
			return s.Background(s.Transparent)
		}
		return s.Background(kit.Sidebar)
	}))
	a.Keys.Each(func(act keys.Action, mods ui.Modifiers, key ui.Key) {
		ui.Shortcut(mods, key, func() { a.Do(act) })
	})
	bar := c.TitleBar()
	a.ToControls = sh.toControls
	sh.wide = ui.NewMemo(a.SidebarAt)
	sh.sidebarToggle(bar) // the first stop of Tab, and of the keyboard's way out of a terminal (toControls)
	view := ui.Row()
	kit.SheetsIn(view)
	view.Style(kit.Fill, s.Align(s.Stretch)).Children(func() {
		a.Part("The sidebar", app.RoomSection, func() { sh.sidebar(bar) })
		sh.sidebarEdge()
		ui.Column().Style(kit.Grow, s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
			a.Part("The window's header", app.RoomLine, func() { sh.header(bar) })
			a.Part("The view", app.RoomFill, sh.main)
		})
	}).Blur(sh.behind)

	for _, f := range a.Features {
		if f.Overlay != nil {
			a.Overlay(f.Name, f.Overlay, append(a.Requests(f.Name), f.Asks...)...)
		}
	}
	a.Overlay("palette", sh.palette, app.Asked(a.Palette))
	a.Overlay("switcher", sh.switcher, app.Asked(a.Switcher))
	a.Overlay("files", sh.goFile, app.Asked(a.Files))
	a.Overlay("find in files", sh.findInFiles, app.Asked(a.FindInFiles))
}

// switcher is every agent and window, over the window.
func (sh *Shell) switcher() {
	a := sh.a
	pick := switcher.Pick(switcher.Options{
		Mesh: a.Snap.Get, Windows: func(agent string) []windowT { return a.Tabs(agent).Windows },
		Here: func() string { return a.View.Get().Agent }, Choose: a.Go,
		Footer: func() { ui.Text(a.Keys.Label(keys.Palette) + " commands") },
	})
	pick.Key = sh.pickKey
	pick.Dialog(a.Switcher)
}

// main is what's under the header: the tabs made, of which the one on
// screen shows, and the view otherwise.
func (sh *Shell) main() {
	a := sh.a
	shown := func() tab { return shownTab(a.View.Get(), a.Tabs(a.View.Get().Agent)) }
	ui.WatchFunc(func() []tab { return sh.wanted(shown()) }, func(now, _ []tab) { sh.keep(now, ui.Untrack(shown)) }, slices.Equal)
	ui.Watch(shown, func(t, _ tab) { sh.show(t) })
	a.Post(func() { sh.keep(ui.Untrack(func() []tab { return sh.wanted(shown()) }), ui.Untrack(shown)) })

	dark := func() bool { return a.Dark.Get() || a.TermDark.Get() }
	ui.Watch(dark, func(on, _ bool) {
		for _, t := range sh.terms {
			t.SetDark(on)
		}
	})
	ui.Watch(a.TermSize.Get, func(n, _ float32) {
		for _, t := range sh.terms {
			t.SetSize(n)
		}
	})
	take := func(t tab) bool {
		if term := sh.terms[t]; term != nil {
			term.Focus()
			return true
		}
		if t.id == "" {
			return a.FocusPage()
		}
		p := a.PaneOf(t.pane)
		if t.pane == "" || p == nil || p.Focus == nil {
			return false
		}
		p.Focus(t.agent)
		return true
	}
	focus := func(t tab) {
		a.TakeFocus(func() bool { return t == ui.Untrack(shown) }, func() bool { return take(t) })
	}
	a.ToView = func() {
		if !kit.DialogOpen() && !ui.Untrack(a.Picking) {
			take(ui.Untrack(shown))
		}
	}
	ui.Watch(shown, func(t, _ tab) { focus(t) })
	focus(ui.Untrack(shown))

	agent := func(room app.Room, show func(app.Feature) func(string)) {
		ui.DynamicOn(func() string { return a.View.Get().Agent }, func(name string) {
			for _, f := range a.Features {
				if fn := show(f); fn != nil && name != "" {
					a.Part(bugs.Part(f.Name), room, func() { fn(name) })
				}
			}
		})
	}
	agent(app.RoomLine, func(f app.Feature) func(string) { return f.AgentStrip })
	ui.ZStack().Style(s.Grow(1), kit.Wide, s.MinHeight(0)).Children(func() {
		ui.For(sh.live, func(t tab) tab { return t }, func(t tab) {
			ui.Column().Style(kit.Fill).Hidden(func() bool { return shown() != t }).Children(func() {
				if t.pane != "" {
					if p := a.PaneOf(t.pane); p != nil {
						a.Part("The "+strings.ToLower(p.Title), app.RoomFill, func() { p.View(t.agent) })
					}
					return
				}
				a.Part("The terminal", app.RoomFill, func() {
					if term := sh.terms[t]; term != nil {
						term.View()
					}
				})
			})
		})
		// The agent's page, or another view.
		page := ui.Row()
		page.Style(kit.Fill, s.Align(s.Stretch)).Hidden(func() bool { return shown().id != "" }).Children(func() {
			ui.Show(func() bool { return a.View.Get().Kind.Setting() }, func() { sh.settings(page.Size()) })
			ui.Column().Style(s.Grow(1), s.Width(0), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				ui.DynamicOn(sh.place, func(v app.View) {
					for _, f := range a.Features {
						if v.Kind == app.Agent && f.AgentPage != nil {
							a.Part("The agent's page", app.RoomFill, func() { f.AgentPage(v.Agent) })
						} else if sc, ok := f.Screens[v.Kind]; ok && v.Kind != app.Agent {
							a.Part(bugs.Part(f.Name), app.RoomFill, sc.Body)
						}
					}
				})
			})
		})
		ui.Show(func() bool { t := shown(); return t.id != "" && t.pane == "" }, func() {
			agent(app.RoomCorner, func(f app.Feature) func(string) { return f.AgentOver })
		})
	})
}

// place is the view on screen, without where on its page a machine is: that
// has a list of its own, which stays.
func (sh *Shell) place() app.View {
	v := sh.a.View.Get()
	v.Entry = ""
	return v
}

// settings is the list of the settings' sections, beside the one on screen.
func (sh *Shell) settings(room ui.Reader[ui.Size]) {
	var all []kit.SideItem
	for _, v := range app.SettingViews {
		all = append(all, kit.SideItem{Title: v.Title, Icon: v.Icon, On: func() bool { return sh.a.View.Get().Kind == v.Kind }, Go: func() { sh.a.Show(app.View{Kind: v.Kind}) }})
	}
	kit.SideList("Settings", room, all)
}

// shownTab is the tab on screen, with no id when that's a page or a view.
func shownTab(v app.View, o app.Open) tab {
	if v.Kind != app.Agent {
		return tab{}
	}
	return tab{v.Agent, o.Shown(), o.Pane}
}

// wanted are the tabs to have made: those there that still exist, and the
// one on screen.
func (sh *Shell) wanted(shown tab) []tab {
	out := slices.DeleteFunc(slices.Clone(sh.live.Peek()), func(t tab) bool {
		o := sh.a.Tabs(t.agent)
		return !slices.ContainsFunc(o.Tabs(), func(x app.Tab) bool { return x.ID == t.id })
	})
	if shown.id != "" && !slices.Contains(out, shown) {
		out = append(out, shown)
	}
	return out
}

// maxTerms is how many terminals are kept. One let go attaches again, with
// its history, when it's shown next.
const maxTerms = 8

func (sh *Shell) keep(now []tab, shown tab) {
	n := 0
	for _, t := range now {
		if t.pane == "" {
			n++
		}
	}
	for ; n > maxTerms; n-- {
		old := -1
		for i, t := range now {
			if t.pane == "" && t != shown && (old < 0 || sh.last[t] < sh.last[now[old]]) {
				old = i
			}
		}
		now = slices.Delete(slices.Clone(now), old, old+1)
	}
	for t, term := range sh.terms {
		if !slices.Contains(now, t) {
			term.Close()
			delete(sh.terms, t)
			delete(sh.last, t)
		}
	}
	for _, t := range now {
		if t.pane == "" && sh.terms[t] == nil {
			sh.terms[t] = sh.a.NewTerminal(t.agent, t.id)
		}
	}
	sh.show(shown)
	sh.live.Set(now)
}

// show has the terminal on screen hold its window, and the others not.
func (sh *Shell) show(shown tab) {
	for t, term := range sh.terms {
		if t != shown {
			term.SetShown(false)
		}
	}
	term := sh.terms[shown]
	if term != nil {
		sh.turn++
		sh.last[shown] = sh.turn
		term.SetShown(true)
	}
	sh.a.Term.Set(term)
}

// SetFront says whether the window shows and is the one in front.
func (sh *Shell) SetFront(on bool) {
	sh.a.Core.SetFront(on)
	for _, t := range sh.terms {
		t.SetFront(on)
	}
	sh.a.PageFront(on)
}

// Term is the terminal on screen, or nil.
func (sh *Shell) Term() *app.Term {
	v := sh.a.View.Peek()
	return sh.terms[shownTab(v, sh.a.PeekTabs(v.Agent))]
}

// toControls is the way out of a view that keeps Tab, a terminal or an
// editor: the keyboard goes to the sidebar's button, which is there with the
// sidebar hidden too, and Tab goes on from it through the sidebar and the
// header. From any of those it goes back to the view.
func (sh *Shell) toControls() {
	a := sh.a
	out := ui.Untrack(func() bool {
		return sh.side.FocusWithin() || sh.edge.FocusWithin() || sh.head.FocusWithin() || sh.toggle.Focused()
	})
	switch {
	case kit.DialogOpen() || ui.Untrack(a.Picking): // it has the keyboard, and Tab
	case out:
		a.ToView()
	case sh.toggle.Valid():
		sh.toggle.Focus(ui.FocusOptions{FocusVisible: true})
	}
}

func (sh *Shell) sidebarToggle(bar ui.Reader[ui.TitleBar]) {
	a := sh.a
	at := func(wide float32) s.Attr {
		if a.Sidebar.Get() {
			return s.X(wide - 36)
		}
		return s.X(barStart(bar.Get()))
	}
	ui.Dynamic(func() {
		label := "Show the sidebar"
		if a.Sidebar.Get() {
			label = "Hide the sidebar"
		}
		sh.toggle = kit.IconButton(kit.SM, icon.PanelLeft, label, a.Keys.Label(keys.ToggleSidebar), a.ToggleSidebar).
			Style(s.Position(s.Absolute), s.ZIndex(1), s.Left(0), s.Top((barHeight-28)/2), sh.slides(at)).Blur(sh.behind) // made first, drawn over the rest
	})
}

// barStart is where the header may start: after the window's own buttons
// where they're on the left.
func barStart(b ui.TitleBar) float32 { return max(8, b.Left+8) }
