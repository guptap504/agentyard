// Package home is the overview: who needs the user, every agent, and what
// agentyard wants known, first of all whether agents here run without
// isolation.
package home

import (
	"slices"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/gitguard"
	"github.com/guptap504/agentyard/internal/state"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return app.Feature{Name: "home", Screens: map[app.Kind]app.Screen{app.Home: {Title: "Agents",
		Header: func() {}, // the view says it itself
		Body:   func() { view(a) }}}}
}

func view(a *app.App) {
	// What this computer has to contain agents with, read each time the view
	// shows: an admin may have changed it.
	machine := forms.NewMachine(a)
	a.Post(machine.Reload)
	machine.Follow()

	empty := func() bool { m := a.Snap.Get(); return a.Loaded.Get() && len(m.Agents) == 0 && m.Error == "" }
	kit.Scroll(func() {
		ui.Column().Style(kit.Wide, s.Grow(1), s.Align(s.Center), s.Padding(24, 24, 40, 24)).Children(func() {
			ui.Column().Style(kit.Wide, s.Grow(1), s.MaxWidth(880), s.Gap(32)).Children(func() {
				ui.Column().Style(s.Gap(2)).Children(func() {
					ui.Text("Agents").Role(ui.RoleHeading).Style(s.FontSize(20), s.FontWeight(s.Semibold))
					ui.Text(func() string { return count(a.Loaded.Get(), a.Snap.Get()) }).Style(s.FontSize(14), kit.Muted)
				})
				kit.ErrorBox(func() string { return a.Snap.Get().Error })
				ui.Show(empty, func() { forms.NewComputer(a, machine) })
				kit.ErrorBox(func() string {
					if empty() || machine.Err() == "" { // NewComputer says it itself
						return ""
					}
					return "What isolates agents on " + forms.Here() + " couldn't be read: " + machine.Err()
				})
				needYou(a)
				ui.For(func() []string { return hosts(a.Snap.Get()) }, func(h string) string { return h }, func(h string) { group(a, h) })
				ui.Show(func() bool {
					return slices.ContainsFunc(a.Snap.Get().Agents, func(x core.Agent) bool { return x.Lifecycle == "resident" && !x.Running })
				}, func() {
					kit.Button(kit.Outline, kit.MD, icon.Play, "Start the always-on agents", a.StartResidents).Style(s.AlignSelf(s.Start))
				})
				ui.Show(func() bool { return !empty() && machine.Loaded() && machine.Get().Default == "none" }, func() { forms.Containment(a, machine) })
				worthKnowing(a)
				hints(a)
			})
		})
	})
}

func count(loaded bool, m core.Snapshot) string {
	switch {
	case !loaded:
		return "Reading your projects…"
	case len(m.Agents) == 0 && m.Error != "":
		return "The mesh can't be read."
	case len(m.Agents) == 0:
		return "No projects yet."
	case m.Error != "" && m.Daemon == nil: // nobody knows which run
		return kit.Plural(len(m.Agents), "agent")
	}
	run, need := 0, len(needing(m))
	for _, x := range m.Agents {
		if x.Running {
			run++
		}
	}
	t := strconv.Itoa(run) + " of " + strconv.Itoa(len(m.Agents)) + " running"
	if need == 1 {
		t += " · 1 needs you"
	} else if need > 1 {
		t += " · " + strconv.Itoa(need) + " need you"
	}
	return t
}

// needing are the agents that wait for the user, workers too: they're listed
// nowhere else.
func needing(m core.Snapshot) []string {
	var out []string
	for _, x := range m.Agents {
		if x.Attention != "" {
			out = append(out, x.Address)
		}
	}
	return out
}

// hosts are the machines with agents.
func hosts(m core.Snapshot) []string {
	var out []string
	for _, g := range app.Groups(m) {
		if len(g.Agents) > 0 {
			out = append(out, g.Host)
		}
	}
	return out
}

var title = s.Of(s.FontSize(12), s.FontWeight(s.Medium), kit.Muted)

func needYou(a *app.App) {
	need := func() []string { return needing(a.Snap.Get()) }
	ui.Show(func() bool { return len(need()) > 0 }, func() {
		ui.Column().Role(ui.RoleGroup).Label("Needs you").Style(kit.Wide, s.Gap(8)).Children(func() {
			ui.Text("Needs you").Role(ui.RoleHeading).Style(title, s.TextColor(kit.Amber))
			ui.For(need, func(x string) string { return x }, func(addr string) {
				ui.ButtonBase().Label(addr+" needs you").OnClick(func() { a.ShowAgent(addr) }).
					Style(kit.Row, kit.Wide, s.Justify(s.Start), s.Gap(12), s.Padding(12), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Hex("#f59e0b4d")), s.Background(s.Hex("#f59e0b0d")), s.FontSize(14),
						s.Hover(s.Background(s.Hex("#f59e0b1a")))).Children(func() {
					app.StateDot(8, stateOf(a, addr))
					// What it waits for gives way first, all of it; then the
					// name, which alone can be wider than a narrow window's row.
					ui.Text(addr).Style(kit.One, s.FontWeight(s.Medium)) // no machine's heading is over this list
					ui.Text(app.OfAgent(a, addr, func(x *core.Agent) string { return x.Attention })).Style(kit.One, s.TextColor(kit.Amber), s.Shrink(1e9))
				})
			})
		})
	})
}

func name(a *app.App, addr string) func() string {
	return app.OfAgent(a, addr, func(x *core.Agent) string { return x.Name })
}

func stateOf(a *app.App, addr string) func() state.State {
	return app.OfAgent(a, addr, func(x *core.Agent) state.State { return x.State })
}

func group(a *app.App, host string) {
	label := host
	if host == "" {
		label = "This computer"
	}
	ui.Column().Role(ui.RoleGroup).Label("Agents on "+label).Style(kit.Wide, s.Gap(8)).Children(func() {
		ui.Text(label).Role(ui.RoleHeading).Style(title)
		ui.Column().Style(kit.Wide, s.Radius(10), s.BorderWidth(1), s.BorderColor(kit.Hairline), s.Background(kit.InputFill), s.Overflow(s.Clip)).Children(func() {
			ui.For(func() []string {
				var out []string
				for _, g := range app.Groups(a.Snap.Get()) {
					for _, x := range g.Agents {
						if g.Host == host {
							out = append(out, x.Address)
						}
					}
				}
				return out
			}, func(x string) string { return x }, func(addr string) { row(a, addr) })
		})
	})
}

// row is an agent in its machine's table: who it is and what it runs, what
// it's for, and how it is.
func row(a *app.App, addr string) {
	of := func(fn func(core.Agent) string) func() string {
		return app.OfAgent(a, addr, func(x *core.Agent) string { return fn(*x) })
	}
	first := func() bool {
		for _, g := range app.Groups(a.Snap.Get()) {
			if len(g.Agents) > 0 && g.Agents[0].Address == addr {
				return true
			}
		}
		return false
	}
	ui.ButtonBase().Label("Open "+addr).OnClick(func() { a.ShowAgent(addr) }).ContextMenu(kit.Menu(func() []kit.MenuItem { return a.AgentMenu(addr) })).
		Style(kit.Wide, s.Direction(s.Horizontal), s.Justify(s.Start), s.Align(s.Start), s.Gap(16), s.Padding(10, 12), s.BorderColor(kit.Hairline), s.Hover(s.Background(kit.AccentHalf)), s.Dynamic(func() s.Attr {
			if first() {
				return s.BorderWidth(0)
			}
			return s.BorderWidth(1, 0, 0, 0)
		})).Children(func() {
		ui.Row().Style(kit.Row, s.Align(s.Start), s.Gap(8), s.Basis(0), s.Grow(2), s.MinWidth(0)).Children(func() {
			ui.Box().Style(s.NoShrink(true), s.Padding(6, 0, 0, 0)).Children(func() { app.StateDot(8, stateOf(a, addr)) })
			ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
					a.KindIcon(addr)
					ui.Text(name(a, addr)).Style(kit.One, s.FontSize(14), s.FontWeight(s.Medium)).TooltipTruncated()
					ui.Show(app.OfAgent(a, addr, func(x *core.Agent) bool { return x.Unseen }), func() {
						kit.Dot(6, kit.Violet).Label("Finished since you last looked").Tooltip("Finished since you last looked")
					})
				})
				ui.Text(of(func(x core.Agent) string { return app.RunsOn(x, "") })).Style(kit.One, kit.Small).TooltipTruncated()
			})
		})
		// What it's for, or why it isn't up.
		trouble := of(app.Trouble)
		ui.Text(of(func(x core.Agent) string {
			if t := app.Trouble(x); t != "" {
				return t
			}
			return app.About(a.Snap.Get(), x)
		})).Style(s.Basis(0), s.Grow(5), s.MinWidth(0), s.FontSize(13), s.TextAlign(s.Start), s.MaxLines(3), s.Dynamic(func() s.Attr {
			if trouble() != "" {
				return s.TextColor(kit.Red)
			}
			return kit.Muted
		})).TooltipTruncated()
		ui.Row().Style(kit.Row, s.MinWidth(72), s.NoShrink(true), s.Justify(s.End)).Children(func() {
			app.StateText(stateOf(a, addr)).Style(s.FontSize(12))
		})
	})
}

func worthKnowing(a *app.App) {
	ui.Show(func() bool { m := a.Snap.Get(); return len(m.Warnings)+len(m.Git) > 0 }, func() {
		ui.Column().Role(ui.RoleGroup).Label("Worth knowing").Style(kit.Wide, s.Gap(8)).Children(func() {
			ui.Text("Worth knowing").Role(ui.RoleHeading).Style(title)
			box := s.Of(kit.Wide, s.Align(s.Start), s.Gap(8), s.Padding(12), s.Radius(10), s.BorderWidth(1), s.FontSize(14))
			ui.For(func() []gitguard.Warning { return a.Snap.Get().Git }, func(g gitguard.Warning) string { return g.Agent + "\x00" + g.Fingerprint }, func(g gitguard.Warning) {
				ui.Row().Style(box, s.BorderColor(s.Hex("#f59e0b4d"))).Children(func() {
					ui.Icon(icon.AlertTriangle).Style(kit.I16, s.AlignSelf(s.Start), s.Margin(2, 0, 0, 0), s.TextColor(kit.Amber))
					ui.Column().Style(kit.Grow, s.Gap(6)).Children(func() {
						ui.Text(g.Agent + ": its .git changed (" + g.Summary + "). Review it with:").Selectable()
						kit.CodeBox("agentyard git review " + g.Agent)
					})
				})
			})
			ui.For(func() []string { return slices.Compact(slices.Sorted(slices.Values(a.Snap.Get().Warnings))) }, func(w string) string { return w }, func(w string) {
				ui.Row().Style(box, s.BorderColor(kit.Hairline), kit.Muted).Children(func() {
					ui.Icon(icon.AlertTriangle).Style(kit.I16, s.AlignSelf(s.Start), s.Margin(2, 0, 0, 0))
					ui.Text(w).Style(kit.Grow).Selectable()
				})
			})
		})
	})
}

// hints are the keys worth knowing first.
func hints(a *app.App) {
	ui.Row().Style(kit.Row, kit.Wide, s.Wrap(true), s.Gap(6), kit.Small).Children(func() {
		hint := func(text string, as ...keys.Action) {
			ui.Row().Style(kit.Row, s.NoShrink(true), s.Gap(4), s.PaddingRight(6)).Children(func() {
				for _, x := range as {
					kit.Kbd(a.Keys.Label(x))
				}
				ui.Text(text)
			})
		}
		hint("agents", keys.Agents)
		hint("commands", keys.Palette)
		hint("whoever needs you", keys.Attention)
		hint("next, previous", keys.NextAgent, keys.PrevAgent)
		hint("… tabs", keys.WindowAt(0))
		hint("new shell", keys.NewShell)
		ui.ButtonBase().Label("All shortcuts").OnClick(func() { a.Shortcuts.Set(true) }).Style(kit.Row, s.Gap(4), s.Radius(4), s.Hover(s.TextColor(s.Palette.Text))).Children(func() {
			ui.Text("all shortcuts")
			kit.Kbd(a.Keys.Label(keys.Shortcuts))
		})
	})
}
