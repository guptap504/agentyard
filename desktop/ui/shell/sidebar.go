package shell

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/bugs"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/state"
)

type windowT = core.Window

var (
	// The sidebar slides out to the left: its clip narrows as it moves by
	// its width.
	slide    = &ui.Transition{Animation: ui.Animation{Duration: 200 * time.Millisecond}, Size: true, Pose: true}
	sideClip = s.Of(s.Direction(s.Horizontal), s.NoShrink(true), s.Height(s.Fill), s.Align(s.Stretch), s.Overflow(s.Clip))
	sideBox  = s.Of(s.NoShrink(true), s.Height(s.Fill), s.Padding(0, 8, 8, 8))
	menuItem = s.Of(kit.Row, kit.Wide, s.Height(36), s.NoShrink(true), s.Padding(0, 8), s.Gap(8), s.Radius(8), s.FontSize(14), s.Hover(s.Background(kit.SidebarAccent)))
	smallAct = s.Of(s.Size(20, 20), s.Radius(6), s.Hover(s.Background(kit.SidebarAccent)))
)

// slides is a style that depends on the sidebar's width: it moves smoothly as
// the sidebar shows or hides, and at once as its edge is dragged.
func (sh *Shell) slides(at func(wide float32) s.Attr) s.Attr {
	was := ui.Untrack(sh.wide.Get)
	return s.Dynamic(func() s.Attr {
		now := sh.wide.Get()
		if now != was {
			was = now
			return at(now)
		}
		return s.Of(at(now), ui.Animate(slide))
	})
}

// sidebarEdge is where the sidebar's width is changed: its handle is the one
// between other panes, a ui.Split's. The sidebar slides, so it can't be a pane
// of one: this one has nothing in its panes, and is there only where its
// handle is.
func (sh *Shell) sidebarEdge() {
	a := sh.a
	const handle = 8
	ui.Watch(a.SidebarWidth.Get, func(w, was float32) {
		if was != 0 && w != was {
			a.KeepSidebarWidth()
		}
	})
	size := ui.Current().Size()
	none := func() {}
	sp := ui.Split(a.SidebarWidth, none, none).Gap(1).Handle(handle).Reset(app.SidebarUsual).Label("Sidebar width")
	ui.Effect(func() { sp.Limits(a.SidebarLimits()) })
	sh.edge = sp.Style(s.Position(s.Absolute), s.ZIndex(1), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0), s.Dynamic(func() s.Attr {
		left := sh.wide.Get() - (handle-1)/2.0
		return s.ClipInset(s.Inset{Left: left, Right: size.Get().Width - left - handle})
	})).Hidden(func() bool { return !a.Sidebar.Get() })
}

func (sh *Shell) sidebar(bar ui.Reader[ui.TitleBar]) {
	a := sh.a
	hidden := func() bool { return !a.Sidebar.Get() }
	sh.side = ui.Row().Style(sideClip, sh.slides(func(wide float32) s.Attr {
		if hidden() {
			return s.Width(0)
		}
		return s.Width(wide)
	})).AccessHidden(hidden).IgnoreInput(hidden).Children(func() {
		ui.Column().Role(ui.RoleNavigation).Label("Agents").Style(sideBox, sh.slides(func(wide float32) s.Attr {
			if hidden() {
				return s.Of(s.Width(wide), s.X(-wide))
			}
			return s.Width(wide)
		})).Children(func() {
			sh.sidebarTop(bar)
			kit.Tip(ui.ButtonBase().Label("Home").Style(menuItem, s.Justify(s.Start), s.Margin(0, 0, 4, 0), s.Dynamic(func() s.Attr {
				if a.View.Get().Kind == app.Home {
					return s.Of(s.Background(kit.SidebarAccent), s.FontWeight(s.Medium))
				}
				return s.Attr{}
			})).OnClick(func() { a.Show(app.View{Kind: app.Home}) }).Children(func() {
				ui.Icon(icon.Home).Style(kit.I16, kit.Muted)
				ui.Text("Home").Style(kit.One)
			}), "What needs you, and what happened", a.Keys.Label(keys.ViewHome))
			kit.Scroll(func() {
				ui.For(func() []string {
					var out []string
					for _, g := range app.Groups(a.Snap.Get()) {
						out = append(out, g.Host)
					}
					return out
				}, func(h string) string { return h }, func(h string) {
					a.Part("This part of the sidebar", app.RoomSection, func() { sh.group(h) })
				})
			}).Style(s.Shrink(1e4), s.MinHeight(36)) // before the foot does
			ui.ScrollView().Style(kit.Wide, s.Shrink(1), s.MinHeight(0), s.Gap(4), s.PaddingTop(8)).Children(func() {
				for _, f := range a.Features {
					if f.SidebarFoot != nil {
						a.Part(bugs.Part(f.Name), app.RoomLine, f.SidebarFoot)
					}
				}
				a.Part("This part of the sidebar", app.RoomSection, sh.foot)
			})
		})
	})
	ui.Show(a.Sidebar, func() { ui.Box().Style(s.Width(1), s.NoShrink(true), s.Height(s.Fill), s.Background(kit.Hairline)) })
}

// sidebarTop is the app's name, after the window's buttons, and who needs
// the user; under it where the buttons take the room (macOS).
func (sh *Shell) sidebarTop(bar ui.Reader[ui.TitleBar]) {
	a := sh.a
	need := func() int { return len(app.NeedYou(a.Snap.Get())) }
	crowded := func() bool { return bar.Get().Left > 0 }
	pill := func() {
		kit.Tip(ui.ButtonBase().Label("Next agent that needs you").Style(s.Padding(2, 8), s.Radius(999), s.Background(kit.Pill), s.TextColor(kit.Black), s.FontSize(12), s.FontWeight(s.Medium), s.NoShrink(true)).
			OnClick(a.Attention).Children(func() {
			ui.Text(func() string {
				if n := need(); n != 1 {
					return strconv.Itoa(n) + " need you"
				}
				return "1 needs you"
			}).Style(s.SingleLine(true))
		}), "Go to the next agent that needs you", a.Keys.Label(keys.Attention))
	}
	ui.Row().Style(kit.Row, kit.Wide, s.Height(barHeight), s.NoShrink(true), s.PaddingRight(36), s.Dynamic(func() s.Attr { return s.PaddingLeft(max(8, bar.Get().Left+4)) })).DragWindow().Children(func() {
		ui.ButtonBase().Label("agentyard: Home").OnClick(func() { a.Show(app.View{Kind: app.Home}) }).Style(s.Radius(4)).Children(func() {
			ui.Text("agentyard").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.LetterSpacing(-0.2), s.SingleLine(true))
		})
		ui.Spacer()
		ui.Show(func() bool { return need() > 0 && !crowded() }, pill)
	})
	ui.Show(func() bool { return need() > 0 && crowded() }, func() {
		ui.Row().Style(kit.Row, s.Padding(0, 8, 6, 8), s.NoShrink(true)).Children(pill)
	})
}

func (sh *Shell) item(ic *ui.SVG, text, tip string, fn func()) {
	kit.Tip(ui.ButtonBase().Label(text).Style(menuItem, s.Justify(s.Start), kit.Muted).OnClick(fn).Children(func() {
		ui.Icon(ic).Style(kit.I16)
		ui.Text(text).Style(kit.One)
	}), tip, "")
}

// group is a machine: its name, which opens its page, with what can be done
// there, and its agents.
func (sh *Shell) group(host string) {
	a := sh.a
	list := func() []string {
		for _, g := range app.Groups(a.Snap.Get()) {
			if g.Host == host {
				var out []string
				for _, x := range app.Whole(g.Agents) {
					out = append(out, x.Address)
				}
				return out
			}
		}
		return nil
	}
	menu := kit.Menu(func() []kit.MenuItem { return sh.machineMenu(host) })
	ui.Column().Role(ui.RoleGroup).Label(orThis(host)).Style(kit.Wide, s.NoShrink(true), s.PaddingBottom(8)).Children(func() {
		here := func() bool {
			v := a.View.Get()
			return (v.Kind == app.Machine || v.Kind == app.Shell) && v.Host == host
		}
		ui.Row().Style(kit.Row, kit.Wide, s.Height(32), s.Padding(0, 4, 0, 0), s.Gap(6), s.Radius(8), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(kit.Muted70), s.Hover(s.Background(kit.SidebarAccent)), s.Dynamic(func() s.Attr {
			if here() {
				return s.Background(kit.SidebarAccent)
			}
			return s.Attr{}
		})).Children(func() {
			ic := icon.ThisComputer
			if host != "" {
				ic = icon.Machine
			}
			// Green while it can be used, red while it can't; its tooltip says why.
			at := func() (s.Color, string) { return app.HostStatus(a.Snap.Get(), host, time.Now()) }
			colour := s.Dynamic(func() s.Attr {
				if !a.Loaded.Get() {
					return s.TextColor(kit.Muted70)
				}
				c, _ := at()
				return s.TextColor(c)
			})
			open := func() { a.ShowMachine(host, "") }
			ui.ButtonBase().Label("Open "+orThis(host)).Checked(here).OnClick(open).Style(kit.Row, kit.Grow, s.Justify(s.Start), s.Height(s.Fill), s.PaddingLeft(8), s.Gap(6), s.Radius(8), colour).Children(func() {
				ui.Icon(ic).Style(kit.I14)
				ui.Text(orThis(host)).Style(kit.One)
			}).Tooltip(func() string {
				_, how := at()
				for _, l := range a.Snap.Get().Links {
					if l.Host == host && !l.Up && l.LastError != "" {
						how += ": " + kit.Calm(l.LastError)
					}
				}
				return orThis(host) + ": " + how
			})
			ui.Dynamic(func() {
				for _, l := range a.Snap.Get().Links {
					if l.Host == host && l.Outdated {
						kit.IconButton(kit.XS, icon.TriangleAlert, host+" runs another agentyard than this app: update it", "", func() { a.ShowMachine(host, app.Overview) }).
							Style(smallAct, s.TextColor(kit.Amber))
					}
				}
			})
			kit.IconButton(kit.XS, icon.MoreHorizontal, orThis(host)+": actions", "", func() {}).Style(smallAct).Menu(menu)
		}).ContextMenu(menu)
		ui.For(list, func(x string) string { return x }, sh.crew)
		ui.Show(func() bool { return a.Loaded.Get() && len(list()) == 0 }, func() {
			tip := "Add one for a project's folder, or without one"
			if host != "" {
				tip = "Add a project folder on " + host + ": its agent runs there"
			}
			sh.item(icon.AddProject, "Add an agent…", tip, func() { a.AddProject.Set(&app.AddProject{Host: host}) })
		})
	})
}

// machineMenu is what can be done with a machine from here.
func (sh *Shell) machineMenu(host string) []kit.MenuItem {
	a := sh.a
	add := kit.MenuItem{Text: "Add an agent…", Run: func() { a.AddProject.Set(&app.AddProject{Host: host}) }}
	if host == "" {
		add.Mods, add.Key = a.Keys.Of(keys.AddProject)
	} else {
		add.Disabled = !slices.ContainsFunc(a.Snap.Peek().Links, func(l control.LinkInfo) bool { return l.Host == host && l.Up })
	}
	return []kit.MenuItem{add,
		{Text: "Settings", Run: func() { a.ShowMachine(host, app.Overview) }},
		{Text: "Shell", Run: func() { a.ShowShell(host) }},
	}
}

func orThis(host string) string {
	if host == "" {
		return "This computer"
	}
	return host
}

// crew is an agent's row, with its subagents' under it. Folded away, they show
// in its own: the most urgent state among them all, and what waits for any.
func (sh *Shell) crew(addr string) {
	a := sh.a
	subs := func() []string {
		var out []string
		for _, x := range app.SubsOf(a.Snap.Get(), addr) {
			out = append(out, x.Address)
		}
		return out
	}
	folded := func() bool { return a.Folded.Get()[addr] && len(subs()) > 0 }
	sh.agent(addr, func() []core.Agent {
		x := a.Agent(addr)
		if x == nil {
			return nil
		}
		if folded() {
			all := []core.Agent{*x}
			for _, y := range app.SubsOf(a.Snap.Get(), addr) {
				all = append(append(all, y), app.InstancesOf(a.Snap.Get(), y.Address)...)
			}
			return all
		}
		return []core.Agent{*x}
	}, func() int { return len(subs()) }, folded)
	ui.Show(func() bool { return len(subs()) > 0 }, func() {
		ui.Column().Role(ui.RoleGroup).Label("Subagents of "+addr).Style(kit.Wide, s.PaddingLeft(16)).Children(func() {
			ui.For(func() []string { // the one on screen shows all the same
				return slices.DeleteFunc(subs(), func(x string) bool { return folded() && app.FirstOf(a.View.Get().Agent) != x })
			}, func(x string) string { return x }, func(x string) {
				sh.agent(x, func() []core.Agent {
					if y := a.Agent(x); y != nil {
						return append([]core.Agent{*y}, app.InstancesOf(a.Snap.Get(), x)...)
					}
					return nil
				}, nil, nil)
			})
		})
	})
}

// agent is an agent's row, which stands for those of stands: the agent, its
// instances, and its subagents while they're folded away. subs is how many it has, and folded
// whether they are; nil for one that has none of its own.
func (sh *Shell) agent(addr string, stands func() []core.Agent, subs func() int, folded func() bool) {
	a := sh.a
	st := func() state.State {
		if x := app.Foremost(stands()); x != nil {
			return x.State
		}
		return ""
	}
	words := func() string {
		x := app.Foremost(stands())
		if x == nil {
			return ""
		}
		tone := app.ToneOf(x.State)
		if y := a.Agent(app.FirstOf(x.Address)); y != nil && y.Instances > 1 && y.InstancesWorking > 0 && (tone == app.ToneWorking || tone == app.ToneStarting) && (folded == nil || !folded()) {
			return strconv.Itoa(y.InstancesWorking) + " of " + strconv.Itoa(y.Instances) + " working"
		}
		if x.Awaits > 0 && x.State == state.Waiting {
			return "waiting for " + strconv.Itoa(x.Awaits) // its subagents are under it, and the tooltip says it in full
		}
		if x.Silent != nil {
			return "working, silent" // since when: the tooltip
		}
		return string(x.State)
	}
	any := func(is func(x core.Agent) bool) func() bool {
		return func() bool { return slices.ContainsFunc(stands(), is) }
	}
	here := func() bool {
		v := a.View.Get()
		return v.Kind == app.Agent && app.FirstOf(v.Agent) == addr
	}
	row := ui.ButtonBase().Label(app.OfAgent(a, addr, func(x *core.Agent) string { return strings.TrimSuffix(x.Address, "@"+app.Host(x.Card)) })).
		Description(words).
		Style(menuItem, s.Justify(s.Start), s.Dynamic(func() s.Attr {
			if here() {
				return s.Of(s.Background(kit.SidebarAccent), s.FontWeight(s.Medium))
			}
			return s.Attr{}
		})).OnClick(func() {
		a.ShowSub(addr)
		kit.NextFrame(func() { a.ToView() }) // once; also when it's on screen already: what's typed next is for it
	}).ContextMenu(kit.Menu(func() []kit.MenuItem { return a.AgentMenu(addr) })).Children(func() {
		app.StateDot(8, st)
		a.KindIcon(addr)
		ui.Text(app.OfAgent(a, addr, func(x *core.Agent) string { return x.Name })).Style(kit.One)
		ui.Show(any(func(x core.Agent) bool { return x.Unseen }), func() {
			kit.Dot(6, kit.Violet).Label("Finished since you last looked").Tooltip("Finished since you last looked")
		})
		ui.Spacer()
		type inbox struct {
			n    int
			asks bool
		}
		ui.DynamicOn(func() (i inbox) {
			for _, x := range stands() {
				n, asks := app.Waiting(x.Card)
				i = inbox{i.n + n, i.asks || asks}
			}
			return i
		}, func(i inbox) {
			if i.n > 0 {
				tip := " waiting. Right-click to send now."
				if i.asks {
					tip = " waiting. Right-click to see what waits for you."
				}
				kit.Count(strconv.Itoa(i.n), i.asks).Tooltip(kit.Plural(i.n, "message") + tip)
			}
		})
		app.StateText(st, words).Style(s.FontSize(11), s.FontWeight(s.Regular))
		if subs == nil {
			return
		}
		ui.Show(func() bool { return subs() > 0 }, func() {
			label := func() string {
				if folded() {
					return "Show " + kit.Plural(subs(), "subagent") + " of " + addr
				}
				return "Hide the subagents of " + addr
			}
			ui.ButtonBase().Label(label).Expanded(func() bool { return !folded() }).Tooltip(label).OnClick(func() { a.Fold(addr, !ui.Untrack(folded)) }).
				Style(kit.Row, s.Justify(s.Center), s.MinWidth(18), s.Height(20), s.Radius(6), s.NoShrink(true), s.Hover(s.Background(kit.AccentHalf))).Children(func() {
				ui.Show(folded, func() {
					ui.Text(func() string { return strconv.Itoa(subs()) }).Style(s.FontSize(11), kit.Muted)
					ui.Icon(icon.ChevronRight).Style(kit.I14, kit.Muted)
				}, func() { ui.Icon(icon.ChevronDown).Style(kit.I14, kit.Muted) })
			})
		})
	})
	row.Tooltip(func() string {
		x := a.Agent(addr)
		if x == nil {
			return ""
		}
		if y := app.Foremost(stands()); y.Address != addr { // the state is a folded subagent's
			return y.Address + ": " + cmp.Or(y.Attention, app.Trouble(*y), app.StateWords(*y))
		}
		switch {
		case x.Attention != "":
			return x.Attention
		case app.Trouble(*x) != "":
			return app.Trouble(*x)
		}
		at := x.Address
		if x.Path != nil {
			at = *x.Path
		}
		if x.Awaits > 0 && x.State == state.Waiting {
			at = "Waiting for " + kit.Plural(x.Awaits, "subagent") + "\n" + at
		}
		if n := len(x.Reserved); n > 0 {
			files := x.Reserved[0].Path
			if n > 1 {
				files += " and " + kit.Plural(n-1, "more file")
			}
			at = "Has reserved " + files + "\n" + at
		}
		if x.Silent != nil {
			at = "It's at work, but " + x.Silent.Words() + ". It may be in something long, or stuck.\n" + at
		}
		if about := app.About(a.Snap.Get(), *x); about != "" {
			return about + "\n" + at
		}
		return at
	})
	// ⌘↓, the launcher and a notification may show one that's out of sight.
	ui.Watch(here, func(on, _ bool) {
		if on {
			kit.NextFrame(func() { // once: the list scrolls away from it too
				if row.Valid() {
					row.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
				}
			})
		}
	})
}

// foot is what the app itself has to say, under the features' parts: a
// newer version.
func (sh *Shell) foot() {
	a := sh.a
	ui.DynamicOn(func() string {
		if u := a.Update.Get(); !u.Installed {
			return u.Available
		}
		return ""
	}, func(v string) {
		if v != "" {
			kit.FootLine(icon.Update, "agentyard "+v+" is available", "See what's new and install it", a.Core.CheckForUpdates)
		}
	})
	// The updater's window, which offers it too, may be closed or behind.
	ui.DynamicOn(func() bool { return a.Snap.Get().Relaunch || a.Update.Get().Installed }, func(on bool) {
		if on {
			kit.FootLine(icon.RotateCw, "Restart the app to finish updating", "Agents keep running", func() {
				_, do := a.NextUpdate()
				do()
			})
		}
	})
}
