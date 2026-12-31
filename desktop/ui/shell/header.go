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
		ui.DynamicOn(a.View.Get, func(v app.View) {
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

// views are the app-wide views.
func (sh *Shell) views() {
	a := sh.a
	ui.Row().Role(ui.RoleNavigation).Label("Views").Style(kit.Row, s.NoShrink(true), s.Gap(2)).Children(func() {
		ui.Box().Style(s.Width(1), s.Height(20), s.Margin(0, 4), s.Background(kit.Hairline))
		for _, v := range []struct {
			kind       app.Kind
			icon       *ui.SVG
			label, tip string
			key        keys.Action
		}{
			{app.Home, icon.Yard, "Agents", "Your agents: pick one in the sidebar", keys.ViewHome},
			{app.Results, icon.Result, "Results", "What your agents published: reports, pages, pictures, files", keys.ViewResults},
			{app.Messages, icon.Messages, "Messages", "Tasks between agents, and those held for you", keys.ViewMessages},
			{app.Activity, icon.Activity, "Activity", "Starts, stops, builds and the audit log", keys.ViewActivity},
			{app.Peers, icon.Peers, "Peers", "Who may send tasks to whom", keys.ViewPeers},
			{app.Machines, icon.Machine, "Machines", "Other machines over ssh: add, update or remove one", keys.ViewMachines},
		} {
			on := func() bool { k := a.View.Get().Kind; return k == v.kind || v.kind == app.Home && k == app.Agent }
			b := ui.ButtonBase().Label(func() string {
				if n := a.NewResults(); v.kind == app.Results && n > 0 {
					return v.label + ", " + strconv.Itoa(n) + " new"
				}
				return v.label
			}).Checked(on).OnClick(func() { a.Do(v.key) }).
				Style(kit.Row, s.Justify(s.Center), s.Height(28), s.Gap(4), s.Radius(8), kit.Muted, s.Dynamic(func() s.Attr {
					if w := sh.head.Size().Get().Width; w > 0 && w < 560 {
						return s.Of(s.MinWidth(24), s.Padding(0, 4))
					}
					return s.Of(s.MinWidth(28), s.Padding(0, 6))
				}),
					s.Hover(s.Background(kit.AccentHalf), s.TextColor(s.Palette.Text)), s.Checked(s.Background(kit.Accent), s.TextColor(s.Palette.Text))).Children(func() {
				ui.Icon(v.icon).Style(kit.I16)
				switch v.kind {
				case app.Messages:
					ui.DynamicOn(func() int { return len(app.Held(a.Snap.Get())) }, func(n int) {
						if n > 0 {
							kit.Count(strconv.Itoa(n), true)
						}
					})
				case app.Results: // only a dot: it asks nothing of the user, and the header is narrow
					ui.Show(func() bool { return a.NewResults() > 0 }, func() {
						kit.Dot(7, kit.Sky).Style(s.Position(s.Absolute), s.Top(3), s.Right(3))
					})
				}
			})
			kit.Tip(b, v.label+" · "+v.tip, a.Keys.Label(v.key))
		}
	})
}

var tabLook = s.Of(kit.Row, s.Height(28), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Radius(8), s.FontSize(12), kit.Muted,
	s.Hover(s.Background(kit.AccentHalf), s.TextColor(s.Palette.Text)), s.Checked(s.Background(kit.Accent), s.TextColor(s.Palette.Text)))

func (sh *Shell) agentHeader(addr string) {
	a := sh.a
	// Its address: no machine's heading is beside this one, and another
	// machine may have an agent of the same name.
	name := app.OfAgent(a, addr, func(x *core.Agent) string { return x.Address })
	st := app.OfAgent(a, addr, func(x *core.Agent) state.State { return x.State })
	ui.Row().Style(kit.Row, s.Gap(8), s.Shrink(4), s.MinWidth(48), s.Padding(3, 8, 3, 4), s.Overflow(s.Clip)).Children(func() {
		app.StateDot(8, st)
		a.KindIcon(addr)
		ui.Text(name).Role(ui.RoleHeading).Style(kit.One, s.FontSize(14), s.FontWeight(s.Semibold))
		app.StateText(st).Style(kit.One, s.NoShrink(false), s.FontSize(12)).TooltipTruncated()
		a.Folderless(addr)
	})
	ui.Row().Style(kit.Row, kit.Grow, s.MinWidth(102), s.Gap(2)).Children(func() {
		sh.tabs(addr)
		ui.Show(func() bool { x := a.Agent(addr); return x != nil && x.Running && a.Tabs(addr).Windows != nil }, func() {
			where := ""
			if x := a.PeekAgent(addr); x != nil {
				if where = ", where " + x.Name + " runs"; app.Host(x.Card) != "" {
					where += " (on " + app.Host(x.Card) + ")"
				}
			}
			kit.IconButton(kit.SM, icon.Plus, "New shell"+where, a.Keys.Label(keys.NewShell), func() { a.NewShell(addr) })
		})
		ui.Spacer()
	})
	ui.Row().Style(kit.Row, s.NoShrink(true), s.Gap(4)).Children(func() {
		for _, f := range a.Features {
			if f.AgentTools != nil {
				a.Part(bugs.Part(f.Name), app.RoomIcons, func() { f.AgentTools(addr) })
			}
		}
		kit.IconButton(kit.SM, icon.MoreHorizontal, "Agent actions", "", func() {}).Menu(kit.Menu(func() []kit.MenuItem { return append(sh.paneMenu(addr), a.AgentMenu(addr)...) }))
	})
}

// paneItem is one of an agent's panes, for a menu or the palette.
type paneItem struct {
	app.PaneOf
	pane   app.Pane
	open   bool
	toggle func()
}

// panes are those an agent can have.
func (sh *Shell) panes(addr string) []paneItem {
	a := sh.a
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

// paneMenu opens and closes them.
func (sh *Shell) paneMenu(addr string) []kit.MenuItem {
	var out []kit.MenuItem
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

// tabs are an agent's tabs: they can be dragged to another place, and
// scroll sideways when there's no room.
func (sh *Shell) tabs(addr string) {
	a := sh.a
	// The page of an agent that isn't running has no tab: with it on screen
	// none is checked (-1).
	list := func() []app.Tab { return a.Tabs(addr).Named() }
	peek := func() []app.Tab { return a.PeekTabs(addr).Named() }
	at := func() int {
		o := a.Tabs(addr)
		return slices.IndexFunc(o.Named(), func(t app.Tab) bool { return t.ID == o.Shown() })
	}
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
	ui.Watch(sel.Get, func(i, _ int) {
		if ts := peek(); i >= 0 && i < len(ts) && i != ui.Untrack(at) {
			a.ShowTab(addr, ts[i])
		}
	})
	tabs := ui.TabsBase(sel)
	tabs.Reorder(func(from, to int) { a.MoveTab(addr, from, to) })
	tabs.OnClose(func(i int) {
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
			els[id] = sh.tab(addr, id, tabs)
		})
	})
}

func (sh *Shell) tab(addr, id string, tabs *ui.TabsParts) ui.Element {
	a := sh.a
	var t app.Tab
	for _, x := range a.PeekTabs(addr).Tabs() {
		if x.ID == id {
			t = x
		}
	}
	info := func() wire.TabInfo { return a.Tabs(addr).Info(id) }
	title := func() string {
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
	bell := func() bool { return a.Tabs(addr).Bell(id) }
	el := tabs.Tab().Group().Label(title).Style(tabLook, s.Position(s.Relative))
	if !own {
		el.Style(s.PaddingRight(6))
	}
	el.OnPointer(func(e ui.PointerEvent) {
		switch {
		case e.Kind != ui.PointerRelease:
		case e.Button == 2 && !own: // a middle click, as in a browser
			a.CloseTab(addr, t)
		case e.Button == 0 && ui.Untrack(func() string { return a.Tabs(addr).Shown() }) == id:
			kit.NextFrame(func() { a.ToView() }) // once; it's on screen already: what's typed next is for it
		}
	})
	el.Children(func() {
		ic := icon.Shell
		if own {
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
			i := slices.IndexFunc(a.Tabs(addr).Named(), func(x app.Tab) bool { return x.ID == id })
			if i < 0 || i > 8 {
				return ""
			}
			return a.Keys.Label(keys.WindowAt(i))
		}).Style(s.FontSize(10), s.SingleLine(true), s.TextColor(kit.Muted70))
		if !own {
			tabs.CloseButton().Label("Close "+ui.Untrack(title)).Style(kit.Row, s.Justify(s.Center), s.Size(16, 16), s.Radius(4), s.GroupHover(s.Opacity(1)), s.Hover(s.Background(kit.Faint)), s.Dynamic(func() s.Attr {
				if a.Tabs(addr).Shown() == id {
					return s.Opacity(1)
				}
				return s.Opacity(0)
			})).Children(func() { ui.Icon(icon.X).Style(kit.I12) })
		}
		tabProgress(func() *wire.TabProgress { return info().Progress })
	})
	el.Tooltip(func() string {
		if t.Pane != "" {
			return ""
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
