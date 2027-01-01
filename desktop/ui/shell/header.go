package shell

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/bugs"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// header is the bar over a view: an agent's name, tabs and tools, or the
// view's own; then the views. It's clear of the window's buttons on either
// side, and moves the window.
func (sh *Shell) header(bar ui.Reader[ui.TitleBar]) {
	a := sh.a
	sh.head = ui.Row().Style(kit.Row, kit.Wide, s.Height(barHeight), s.NoShrink(true), s.Gap(4), s.BorderWidth(0, 0, 1, 0), s.BorderColor(kit.Hairline), s.PaddingLeft(8), s.Dynamic(func() s.Attr {
		return s.PaddingRight(max(8, bar.Get().Right+4))
	})).DragWindow()
	sh.head.Children(func() {
		// The room of the window's buttons and the sidebar's, while the
		// sidebar is away; it widens as that slides out.
		ui.Box().Style(s.NoShrink(true), ui.Animate(slide), s.Dynamic(func() s.Attr {
			if a.Sidebar.Get() {
				return s.Width(0)
			}
			return s.Width(barStart(bar.Get()) + 28 - 4)
		}))
		// An agent and its subagents have one header, with their tabs.
		ui.DynamicOn(func() app.View { v := a.View.Get(); return app.View{Kind: v.Kind, Agent: app.MainOf(v.Agent)} }, func(v app.View) {
			if v.Kind == app.Agent {
				a.Part("The agent's header", app.RoomLine, func() { sh.agentHeader(v.Agent) })
				return
			}
			for _, f := range a.Features {
				sc, ok := f.Screens[v.Kind]
				switch {
				case !ok:
				case sc.Header != nil:
					ui.Row().Style(kit.Row, kit.Grow, s.Gap(8)).Children(func() { a.Part(bugs.Part(f.Name), app.RoomLine, sc.Header) })
				default:
					ui.Text(sc.Title).Role(ui.RoleHeading).Style(kit.One, kit.Grow, s.FontSize(14), s.FontWeight(s.Semibold))
				}
			}
		})
		sh.views()
	})
}

// views is the app's menu, which has every view. It says how many tasks wait
// for the user, and else, with a dot, that there are new results.
func (sh *Shell) views() {
	a := sh.a
	held := func() int { return len(app.Held(a.Snap.Get())) }
	ui.Row().Role(ui.RoleNavigation).Label("Views").Style(kit.Row, s.NoShrink(true), s.Gap(2)).Children(func() {
		ui.Box().Style(s.Width(1), s.Height(20), s.Margin(0, 4), s.Background(kit.Hairline))
		b := ui.ButtonBase().Label("Menu").Description(func() string {
			switch n := held(); {
			case n > 0:
				return kit.Plural(n, "task") + " waiting for you"
			case a.NewResults() > 0:
				return kit.Plural(a.NewResults(), "new result")
			}
			return ""
		}).Menu(kit.Menu(a.AppMenu)).
			Style(kit.Row, s.Justify(s.Center), s.Height(28), s.MinWidth(28), s.Padding(0, 6), s.Gap(4), s.Radius(8), kit.Muted, s.Hover(s.Background(kit.AccentHalf), s.TextColor(s.Palette.Text))).Children(func() {
			ui.Icon(icon.Menu).Style(kit.I16)
			ui.DynamicOn(held, func(n int) {
				if n > 0 {
					kit.Count(strconv.Itoa(n), true)
				}
			})
			ui.Show(func() bool { return held() == 0 && a.NewResults() > 0 }, func() {
				kit.Dot(7, kit.Sky).Style(s.Position(s.Absolute), s.Top(3), s.Right(3))
			})
		})
		kit.Tip(b, "Menu", "")
	})
}

var tabLook = s.Of(kit.Row, s.Height(28), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Radius(8), s.FontSize(12), kit.Muted,
	s.Hover(s.Background(kit.AccentHalf), s.TextColor(s.Palette.Text)), s.Checked(s.Background(kit.Accent), s.TextColor(s.Palette.Text)))

// agentHeader is main's and its subagents', of the one on screen.
func (sh *Shell) agentHeader(main string) {
	a := sh.a
	at := func() string {
		if v := a.View.Get(); v.Kind == app.Agent && app.MainOf(v.Agent) == main {
			return v.Agent
		}
		return main // on the way out
	}
	ui.DynamicOn(at, func(addr string) {
		// Its address: no machine's heading is beside this one, and another
		// machine may have an agent of the same name.
		name := app.OfAgent(a, addr, func(x *core.Agent) string { return x.Address })
		st := app.OfAgent(a, addr, func(x *core.Agent) state.State { return x.State })
		ui.Row().Style(kit.Row, s.Gap(8), s.Shrink(4), s.MinWidth(48), s.Padding(3, 8, 3, 4), s.Overflow(s.Clip)).Children(func() {
			app.StateDot(8, st)
			a.KindIcon(addr)
			ui.Text(name).Role(ui.RoleHeading).Style(kit.One, s.FontSize(14), s.FontWeight(s.Semibold))
			app.StateText(st, app.OfAgent(a, addr, func(x *core.Agent) string { return app.StateWords(*x) })).Style(kit.One, s.NoShrink(false), s.FontSize(12)).TooltipTruncated()
			a.Folderless(addr)
		})
	})
	ui.Row().Style(kit.Row, kit.Grow, s.MinWidth(102), s.Gap(2)).Children(func() {
		sh.tabs(main, at)
		ui.Show(func() bool {
			x := a.Agent(main)
			return at() == main && x != nil && x.Running && a.Tabs(main).Windows != nil
		}, func() {
			where := ""
			if x := a.PeekAgent(main); x != nil {
				if where = ", where " + x.Name + " runs"; app.Host(x.Card) != "" {
					where += " (on " + app.Host(x.Card) + ")"
				}
			}
			kit.IconButton(kit.SM, icon.Plus, "New shell"+where, a.Keys.Label(keys.NewShell), func() { a.NewShell(main) })
		})
		ui.Spacer()
	})
	ui.DynamicOn(at, func(addr string) {
		ui.Row().Style(kit.Row, s.NoShrink(true), s.Gap(4)).Children(func() {
			for _, f := range a.Features {
				if f.AgentTools != nil {
					a.Part(bugs.Part(f.Name), app.RoomIcons, func() { f.AgentTools(addr) })
				}
			}
			kit.IconButton(kit.SM, icon.MoreHorizontal, "Agent actions", "", func() {}).Menu(kit.Menu(func() []kit.MenuItem { return append(sh.paneMenu(addr), a.AgentMenu(addr)...) }))
		})
	})
}

// paneItem is one of an agent's panes, for a menu or the palette.
type paneItem struct {
	app.PaneOf
	pane   app.Pane
	open   bool
	toggle func()
}

// panes are those an agent can have, for a subagent its main agent's.
func (sh *Shell) panes(addr string) []paneItem {
	a := sh.a
	addr = app.MainOf(addr)
	x := a.PeekAgent(addr)
	if x == nil || x.Kind == "worker" {
		return nil
	}
	var out []paneItem
	for _, p := range app.Panes {
		of := a.PaneOf(p)
		if of == nil || p == app.Editor && !app.CanEdit(x) {
			continue
		}
		it := paneItem{PaneOf: *of, pane: p, open: slices.Contains(a.PeekTabs(addr).Panes, p), toggle: func() { a.ShowPane(addr, p) }}
		if !it.open && of.Missing != nil && of.Missing() {
			continue
		}
		if it.open {
			it.toggle = func() { a.CloseTab(addr, app.Tab{Pane: p}) }
		}
		out = append(out, it)
	}
	return out
}

// paneMenu opens and closes them. A subagent has none of its own.
func (sh *Shell) paneMenu(addr string) []kit.MenuItem {
	var out []kit.MenuItem
	if app.MainOf(addr) != addr {
		return nil
	}
	for _, p := range sh.panes(addr) {
		word := "Open "
		if p.open {
			word = "Close "
		}
		out = append(out, kit.MenuItem{Text: word + strings.ToLower(p.Title), Run: p.toggle})
	}
	if len(out) > 0 {
		out = append(out, kit.MenuItem{})
	}
	return out
}

// tabs are an agent's tabs, which can be dragged to another place, and scroll
// sideways when there's no room; or those of a subagent of its, while on, which
// of them is on screen, is that.
func (sh *Shell) tabs(addr string, on func() string) {
	a := sh.a
	// The page of an agent that isn't running has no tab: with it on screen
	// none is checked (-1).
	bar := func() app.Bar { return a.Bar(on()) }
	list := func() []app.Tab { return bar().Tabs }
	peek := func() []app.Tab { return ui.Untrack(list) }
	at := func() int { return bar().At }
	sel := ui.NewSignal(ui.Untrack(at))
	els := map[string]ui.Element{}
	ui.Watch(at, func(i, _ int) {
		sel.Set(i)
		if ts := peek(); i >= 0 && i < len(ts) {
			kit.NextFrame(func() { // once: the tabs scroll away from it too
				if el := els[ts[i].ID]; el.Valid() {
					el.ScrollIntoView(ui.ScrollIntoViewOptions{})
				}
			})
		}
	})
	closing := false
	ui.Watch(sel.Get, func(i, _ int) {
		if ts := peek(); !closing && i >= 0 && i < len(ts) && i != ui.Untrack(at) {
			a.ShowTab(addr, ts[i])
		}
	})
	tabs := ui.TabsBase(sel)
	tabs.Reorder(func(from, to int) { a.MoveTab(ui.Untrack(on), from, to) })
	tabs.OnClose(func(i int) {
		// The control chooses the tab after it as if this one was gone, but it
		// goes later, or stays: the user may be asked first. The bar says which
		// is on screen.
		closing = true
		kit.NextFrame(func() {
			closing = false
			sel.Set(ui.Untrack(at))
		})
		if ts := peek(); i < len(ts) {
			a.CloseTab(addr, ts[i])
		}
	})
	tabs.List.Label("Windows").Style(kit.Row, s.Shrink(1), s.MinWidth(72), s.Gap(2), s.Overflow(s.ScrollX)).Scrollbars(false).Children(func() {
		ui.For(func() []string {
			var ids []string
			for _, t := range list() {
				ids = append(ids, t.ID)
			}
			return ids
		}, func(id string) string { return id }, func(id string) {
			els[id] = sh.tab(addr, id, tabs, bar)
		})
	})
}

func (sh *Shell) tab(addr, id string, tabs *ui.TabsParts, bar func() app.Bar) ui.Element {
	a := sh.a
	var t app.Tab
	for _, x := range ui.Untrack(bar).Tabs {
		if x.ID == id {
			t = x
		}
	}
	shown := func() bool { b := bar(); return b.At >= 0 && b.Tabs[b.At].ID == id }
	info := func() wire.TabInfo {
		if t.Sub != "" { // it has one window: its own
			o := a.Tabs(t.Sub)
			return o.Info(o.Active)
		}
		return a.Tabs(addr).Info(id)
	}
	title := func() string {
		if t.Sub != "" {
			return app.OfAgent(a, t.Sub, func(x *core.Agent) string { return x.Name })()
		}
		if t.Pane != "" {
			if p := a.PaneOf(t.Pane); p != nil {
				return p.Title
			}
			return string(t.Pane)
		}
		for _, w := range a.Tabs(addr).Windows { // its label may have changed
			if w.ID == id {
				return app.WindowTitle(w, app.OfAgent(a, addr, func(x *core.Agent) string { return x.Harness })(), info())
			}
		}
		return ""
	}
	own := t.Window != nil && t.Window.Agent
	// A subagent's only tab stays too: its menu stops it.
	stays := func() bool { return own || t.Sub != "" && len(bar().Tabs) == 1 }
	bell := func() bool {
		if t.Sub != "" {
			o := a.Tabs(t.Sub)
			return !shown() && o.Bell(o.Active)
		}
		return a.Tabs(addr).Bell(id)
	}
	el := tabs.Tab().Group().Label(title).Style(tabLook, s.Position(s.Relative))
	el.Style(s.Dynamic(func() s.Attr {
		if stays() {
			return s.Attr{}
		}
		return s.PaddingRight(6)
	}))
	el.OnPointer(func(e ui.PointerEvent) {
		switch {
		case e.Kind != ui.PointerRelease:
		case e.Button == 2 && !ui.Untrack(stays): // a middle click, as in a browser
			a.CloseTab(addr, t)
		case e.Button == 0 && ui.Untrack(shown):
			kit.NextFrame(func() { a.ToView() }) // once; it's on screen already: what's typed next is for it
		}
	})
	el.Children(func() {
		ic := icon.Shell
		if t.Sub != "" {
			ic = icon.Subagent
			app.StateDot(6, app.OfAgent(a, t.Sub, func(x *core.Agent) state.State { return x.State }))
		} else if own {
			ic = icon.AgentWindow
		} else if p := a.PaneOf(t.Pane); t.Pane != "" && p != nil {
			ic = p.Icon
		}
		ui.Icon(ic).Style(kit.I14)
		ui.Text(title).Style(s.SingleLine(true), s.MaxWidth(200))
		ui.Show(bell, func() { kit.Dot(6, kit.Sky).Label("rang its bell") })
		if t.Pane == app.Editor {
			ui.Show(func() bool { return a.Tabs(addr).Unsaved > 0 }, func() { kit.Dot(6, kit.Amber).Label("unsaved changes") })
		}
		ui.Text(func() string {
			p := info().Ports
			if len(p) == 0 {
				return ""
			}
			return ":" + strconv.Itoa(p[0]) + strings.Repeat("+", min(1, len(p)-1))
		}).Style(kit.Mono, s.FontSize(10), s.SingleLine(true))
		ui.Text(func() string {
			i := slices.IndexFunc(bar().Tabs, func(x app.Tab) bool { return x.ID == id })
			if i < 0 || i > 8 {
				return ""
			}
			return a.Keys.Label(keys.WindowAt(i))
		}).Style(s.FontSize(10), s.SingleLine(true), s.TextColor(kit.Muted70))
		ui.Show(func() bool { return !stays() }, func() {
			tabs.CloseButton().Label("Close "+ui.Untrack(title)).Style(kit.Row, s.Justify(s.Center), s.Size(16, 16), s.Radius(4), s.GroupHover(s.Opacity(1)), s.Hover(s.Background(kit.Faint)), s.Dynamic(func() s.Attr {
				if shown() {
					return s.Opacity(1)
				}
				return s.Opacity(0)
			})).Children(func() { ui.Icon(icon.X).Style(kit.I12) })
		})
		tabProgress(func() *wire.TabProgress { return info().Progress })
	})
	el.Tooltip(func() string {
		if t.Pane != "" {
			return ""
		}
		if x := a.Agent(t.Sub); x != nil {
			parts := []string{"a subagent of " + x.Parent, app.HarnessName(x.Harness), app.StateWords(*x)}
			if x.InstanceOf != "" {
				parts[0] = "one more of " + x.InstanceOf + ", for a task of its own"
			}
			if x.Attention != "" {
				parts = append(parts, x.Attention)
			}
			return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " · ")
		}
		i := info()
		name, harness := addr, ""
		if x := a.Agent(addr); x != nil {
			name, harness = x.Name, app.HarnessName(x.Harness)
		}
		parts := []string{"a shell where " + name + " runs"}
		if own {
			parts[0] = harness + ", the agent itself"
		} else if i.Program != "" {
			parts[0] += ", running " + i.Program
		}
		if p := i.Progress; p != nil {
			parts = append(parts, progressText(p))
		}
		if len(i.Ports) > 0 {
			ports := make([]string, len(i.Ports))
			for k, p := range i.Ports {
				ports[k] = strconv.Itoa(p)
			}
			parts = append(parts, "listening on "+strings.Join(ports, ", "))
		}
		if bell() {
			parts = append(parts, "rang its bell")
		}
		return strings.Join(parts, " · ")
	})
	return el
}

func progressText(p *wire.TabProgress) string {
	pc := ""
	if p.Percent >= 0 {
		pc = " " + strconv.Itoa(p.Percent) + "%"
	}
	switch p.State {
	case "error":
		return "failed" + pc
	case "pause":
		return "paused" + pc
	case "indeterminate":
		return "working"
	}
	return "progress" + pc
}

// tabProgress is a program's progress along its tab's lower edge.
func tabProgress(get func() *wire.TabProgress) {
	ui.DynamicOn(func() bool { return get() != nil }, func(on bool) {
		if !on {
			return
		}
		ui.Box().Style(s.Position(s.Absolute), s.Left(8), s.Bottom(1), s.Height(2), s.Radius(1), s.Dynamic(func() s.Attr {
			p := get()
			if p == nil {
				return s.Attr{}
			}
			c, w := kit.Sky, p.Percent
			switch p.State {
			case "error":
				c = kit.Red
			case "pause":
				c = kit.Amber
			}
			if w < 0 || p.State == "indeterminate" {
				w = 100
			}
			return s.Of(s.Background(c), s.Width(s.Percent(float32(w)*0.85)))
		})).AccessHidden(true)
	})
}
