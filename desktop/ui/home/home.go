// Package home is the overview: who needs the user, every agent, and what
// agentyard wants known, first of all whether agents here run without
// isolation.
package home

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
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
	machine := app.NewLoad(a, func() (core.Machine, error) { return a.Core.Machine("") })
	a.Post(machine.Reload)

	empty := func() bool { m := a.Snap.Get(); return a.Loaded.Get() && len(m.Agents) == 0 && m.Error == "" }
	kit.Scroll(func() {
		ui.Column().Style(kit.Wide, s.Grow(1), s.Align(s.Center), s.Padding(24, 24, 40, 24)).Children(func() {
			ui.Column().Style(kit.Wide, s.Grow(1), s.MaxWidth(720), s.Gap(32)).Children(func() {
				ui.Column().Style(s.Gap(2)).Children(func() {
					ui.Text("Agents").Role(ui.RoleHeading).Style(s.FontSize(20), s.FontWeight(s.Semibold))
					ui.Text(func() string { return count(a.Loaded.Get(), a.Snap.Get()) }).Style(s.FontSize(14), kit.Muted)
				})
				kit.ErrorBox(func() string { return a.Snap.Get().Error })
				ui.Show(empty, func() { first(a, machine) })
				needYou(a)
				ui.For(func() []string { return hosts(a.Snap.Get()) }, func(h string) string { return h }, func(h string) { group(a, h) })
				ui.Show(func() bool {
					return slices.ContainsFunc(a.Snap.Get().Agents, func(x core.Agent) bool { return x.Lifecycle == "resident" && !x.Running })
				}, func() {
					kit.Button(kit.Outline, kit.MD, icon.Play, "Start the resident agents", func() {
						a.Act("Starting the resident agents", func() error { _, err := a.Core.Start(); return err })
					}).Style(s.AlignSelf(s.Start))
				})
				ui.Show(func() bool { return machine.Ready.Get() && machine.Value.Get().Default == "none" }, func() { unisolated(a, machine) })
				worthKnowing(a)
				hints(a)
			})
		})
	})
}

func count(loaded bool, m core.Snapshot) string {
	switch {
	case !loaded:
		return "Reading the mesh…"
	case len(m.Agents) == 0:
		return "No projects yet."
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

// first is what shows before there's a project.
func first(a *app.App, machine *app.Load[core.Machine]) {
	ui.Column().Style(kit.Wide, s.Grow(1), s.Justify(s.Center)).Children(func() {
		ui.Column().Style(kit.Wide, s.Align(s.Center), s.Gap(16), s.Padding(32), s.Radius(14), s.BorderWidth(1), s.BorderStyle(s.Dashed), s.BorderColor(s.Palette.Border)).Children(func() {
			kit.Art("yard", 128)
			ui.Text(func() string {
				in := ""
				if m := machine.Value.Get(); machine.Ready.Get() && m.Default != "none" {
					in = " in its own " + strings.ToLower(sandbox(m, m.Default).Label)
				}
				return "Add a project folder: agentyard gives it a coding agent" + in + ", with your login reused."
			}).Style(s.FontSize(14), kit.Muted, s.TextAlign(s.Center))
			ui.Row().Style(kit.Row, s.Wrap(true), s.Justify(s.Center), s.Gap(8)).Children(func() {
				kit.Button(kit.Default, kit.MD, icon.AddProject, "Add a project", func() { a.AddProject.Set(&app.AddProject{}) })
				type link struct {
					host string
					up   bool
				}
				ui.For(func() []link {
					var out []link
					for _, l := range a.Snap.Get().Links {
						if l.Dials {
							out = append(out, link{l.Host, l.Up})
						}
					}
					return out
				}, func(l link) link { return l }, func(l link) {
					b := kit.Button(kit.Outline, kit.MD, icon.Machine, "On "+l.host, func() { a.AddProject.Set(&app.AddProject{Host: l.host}) }).Disabled(!l.up)
					if !l.up {
						b.Tooltip(l.host + " isn't linked")
					}
				})
			})
		})
	})
}

var title = s.Of(s.FontSize(12), s.FontWeight(s.Medium), kit.Muted)

func needYou(a *app.App) {
	need := func() []string { return needing(a.Snap.Get()) }
	ui.Show(func() bool { return len(need()) > 0 }, func() {
		ui.Column().Role(ui.RoleGroup).Label("Needs you").Style(kit.Wide, s.Gap(8)).Children(func() {
			ui.Text("Needs you").Role(ui.RoleHeading).Style(title, s.TextColor(kit.Amber))
			ui.For(need, func(x string) string { return x }, func(addr string) {
				ui.ButtonBase().Label(func() string { return name(a, addr)() + " needs you" }).OnClick(func() { a.ShowAgent(addr) }).
					Style(kit.Row, kit.Wide, s.Justify(s.Start), s.Gap(12), s.Padding(12), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Hex("#f59e0b4d")), s.Background(s.Hex("#f59e0b0d")), s.FontSize(14),
						s.Hover(s.Background(s.Hex("#f59e0b1a")))).Children(func() {
					app.StateDot(8, stateOf(a, addr))
					ui.Text(name(a, addr)).Style(s.FontWeight(s.Medium), s.SingleLine(true), s.NoShrink(true))
					ui.Text(app.OfAgent(a, addr, func(x *core.Agent) string { return x.Attention })).Style(kit.One, s.TextColor(kit.Amber))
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
		ui.Box().Style(kit.Wide, s.Columns(s.Repeat(2, s.Fr(1))), s.Gap(8)).Children(func() {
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
			}, func(x string) string { return x }, func(addr string) { card(a, addr) })
		})
	})
}

func card(a *app.App, addr string) {
	ui.ButtonBase().Label("Open "+addr).OnClick(func() { a.ShowAgent(addr) }).ContextMenu(kit.Menu(func() []kit.MenuItem { return a.AgentMenu(addr) })).
		Style(s.Direction(s.Vertical), s.Align(s.Stretch), kit.Wide, s.Gap(4), s.Padding(12), s.Radius(10), s.BorderWidth(1), s.BorderColor(kit.Hairline), s.Background(kit.InputFill), s.Hover(s.Background(kit.AccentHalf))).Children(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			app.StateDot(8, stateOf(a, addr))
			ui.Text(name(a, addr)).Style(kit.One, s.FontSize(14), s.FontWeight(s.Medium))
			ui.Show(app.OfAgent(a, addr, func(x *core.Agent) bool { return x.Unseen }), func() {
				kit.Dot(6, kit.Violet).Label("Finished since you last looked").Tooltip("Finished since you last looked")
			})
			ui.Spacer()
			app.StateText(stateOf(a, addr)).Style(s.FontSize(12))
		})
		ui.Text(app.OfAgent(a, addr, func(x *core.Agent) string { return app.Subtitle(a.Snap.Get(), *x, "") })).Style(kit.One, kit.Small)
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
		hint("… windows", keys.WindowAt(0))
		hint("new shell", keys.NewShell)
		ui.ButtonBase().Label("All shortcuts").OnClick(func() { a.Shortcuts.Set(true) }).Style(kit.Row, s.Gap(4), s.Radius(4), s.Hover(s.TextColor(s.Palette.Text))).Children(func() {
			ui.Text("all shortcuts")
			kit.Kbd(a.Keys.Label(keys.Shortcuts))
		})
	})
}
