// Package home is what the user comes back to: what needs them, what's wrong,
// what happened while they were away, and the ways on. The agents themselves
// are in the sidebar.
package home

import (
	"slices"
	"strconv"
	"strings"
	"time"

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
	"github.com/guptap504/agentyard/internal/wire"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return app.Feature{Name: "home", Screens: map[app.Kind]app.Screen{app.Home: {Title: "Home",
		Header: func() {}, // the view says it itself
		Body:   func() { view(a) }}}}
}

func view(a *app.App) {
	// What this computer has to contain agents with, read each time the view
	// shows: an admin may have changed it.
	machine := forms.NewMachine(a)
	a.Post(machine.Reload)
	machine.Follow()
	minutes := kit.Minutes()

	empty := func() bool { m := a.Snap.Get(); return a.Loaded.Get() && len(m.Agents) == 0 && m.Error == "" }
	kit.Page(func() {
		ui.Column().Style(kit.Wide, s.Grow(1), s.Align(s.Center), s.Padding(24, 24, 40, 24)).Children(func() {
			ui.Column().Style(kit.Wide, s.Grow(1), s.MaxWidth(768), s.Gap(28)).Children(func() {
				ui.Column().Style(s.Gap(2)).Children(func() {
					ui.Text("Home").Role(ui.RoleHeading).Style(s.FontSize(20), s.FontWeight(s.Semibold))
					ui.Text(func() string { return count(a.Loaded.Get(), a.Snap.Get(), a.NewResults(), minutes()) }).Style(s.FontSize(14), kit.Muted)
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
				problems(a, minutes)
				lines(a, "Since you last looked", kit.Violet, func() []app.Note { return news(a) }, minutes)
				ui.Show(func() bool {
					m := a.Snap.Get()
					return a.Loaded.Get() && m.Error == "" && len(m.Agents) > 0 && len(blocked(m))+len(asking(m))+len(wrong(a))+len(news(a))+len(m.Warnings)+len(m.Git) == 0
				}, func() {
					kit.Note(kit.Good, icon.CheckCircle2, "All quiet", "Nobody needs you, nothing is wrong, and nothing new happened since you last looked.")
				})
				lines(a, "Next up", kit.Sky, func() []app.Note {
					next := a.NextUp()
					return next[:min(len(next), 3)]
				}, minutes)
				ui.Show(func() bool { return !empty() && a.Loaded.Get() }, func() { links(a) })
				ui.Show(func() bool {
					return !empty() && machine.Loaded() && machine.Get().Default == "none" && machine.Get().Chose == ""
				}, func() { forms.Containment(a, machine) })
				hints(a)
			})
		})
	})
}

// count is Home in one line of numbers.
func count(loaded bool, m core.Snapshot, results int, now time.Time) string {
	m.Agents = app.Whole(m.Agents)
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
	run, done := 0, 0
	for _, x := range m.Agents {
		if x.Running {
			run++
		}
	}
	for _, t := range m.Tasks {
		if at, err := time.Parse(time.RFC3339, t.Updated); err == nil && t.Status == "completed" && at.Local().Format(time.DateOnly) == now.Local().Format(time.DateOnly) {
			done++
		}
	}
	t := strconv.Itoa(run) + " of " + strconv.Itoa(len(m.Agents)) + " running"
	if done > 0 {
		t += " · " + kit.Plural(done, "task") + " done today"
	}
	if results > 0 {
		t += " · " + kit.Plural(results, "new result")
	}
	return t
}

// asking are the tasks that wait for the user's word.
func asking(m core.Snapshot) []wire.Task {
	return slices.DeleteFunc(app.Held(m), func(t wire.Task) bool { return t.Held != "approval" && t.Held != "accept" })
}

// blocked are the agents that wait for the user, workers too: they're listed
// nowhere else. One that only waits for a word on a task that's asked about
// here isn't among them.
func blocked(m core.Snapshot) []string {
	asks := map[string]bool{}
	for _, t := range asking(m) {
		asks[t.To] = true
	}
	var out []string
	for _, x := range m.Agents {
		if x.Attention != "" && (x.State == state.Blocked || !asks[x.Address]) {
			out = append(out, x.Address)
		}
	}
	return out
}

// wrong is what's wrong: the agents that failed or couldn't start, and what
// the features know of.
func wrong(a *app.App) (out []app.Note) {
	for _, x := range a.Snap.Get().Agents {
		if why := app.Trouble(x); why != "" || x.State == state.Error {
			if why == "" {
				why = "It ended with an error."
			}
			out = append(out, app.Note{ID: "agent:" + x.Address, Icon: icon.Agent, Title: x.Address, Detail: why, Action: "Open", Run: func() { a.ShowAgent(x.Address) }})
		}
	}
	return append(out, a.Problems()...)
}

// news is what happened that the user hasn't looked at.
func news(a *app.App) (out []app.Note) {
	m := a.Snap.Get()
	for _, x := range m.Agents {
		if x.Unseen && x.State != state.Error {
			out = append(out, app.Note{ID: "done:" + x.Address, Icon: icon.Agent, Title: x.Address + " finished", Detail: app.About(m, x), Run: func() { a.ShowAgent(x.Address) }})
		}
	}
	return append(out, a.News()...)
}

var (
	title = s.Of(s.FontSize(12), s.FontWeight(s.Medium), kit.Muted)
	amber = s.Of(kit.Wide, s.Padding(12), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Hex("#f59e0b4d")), s.Background(s.Hex("#f59e0b0d")), s.FontSize(14))
)

// most is how many tasks are asked about here, Messages has them all, and how
// many lines a list has until all are asked for.
const most = 5

func needYou(a *app.App) {
	who := func() []string { return blocked(a.Snap.Get()) }
	tasks := func() []wire.Task { return asking(a.Snap.Get()) }
	ui.Show(func() bool { return len(who())+len(tasks()) > 0 }, func() {
		ui.Column().Role(ui.RoleGroup).Label("Needs you").Style(kit.Wide, s.Gap(8)).Children(func() {
			ui.Text("Needs you").Role(ui.RoleHeading).Style(title, s.TextColor(kit.Amber))
			ui.For(who, func(x string) string { return x }, func(addr string) {
				ui.ButtonBase().Label(addr+" needs you").OnClick(func() { a.ShowAgent(addr) }).
					Style(kit.Row, s.Justify(s.Start), s.Gap(12), amber, s.Hover(s.Background(s.Hex("#f59e0b1a")))).Children(func() {
					app.StateDot(8, app.OfAgent(a, addr, func(x *core.Agent) state.State { return x.State }))
					// What it waits for gives way first, all of it; then the
					// name, which alone can be wider than a narrow window's row.
					ui.Text(addr).Style(kit.One, s.FontWeight(s.Medium))
					ui.Text(app.OfAgent(a, addr, func(x *core.Agent) string { return x.Attention })).Style(kit.One, s.TextColor(kit.Amber), s.Shrink(1e9))
				})
			})
			type row struct{ id, held string }
			ui.For(func() (out []row) {
				for _, t := range tasks() {
					if len(out) < most {
						out = append(out, row{t.TaskID, t.Held})
					}
				}
				return out
			}, func(r row) row { return r }, func(r row) { ask(a, r.id) })
			ui.Show(func() bool { return len(tasks()) > most }, func() {
				kit.Button(kit.Outline, kit.SM, icon.Messages, "All of them, in Messages", func() { a.Show(app.View{Kind: app.Messages}) }).Style(s.AlignSelf(s.Start))
			})
		})
	})
}

// ask is a task that waits for the user's word: all it says is here, a longer
// one's once it's asked for. While only its start is known, it's read in
// Messages.
func ask(a *app.App, id string) {
	i := slices.IndexFunc(a.Snap.Peek().Tasks, func(t wire.Task) bool { return t.TaskID == id })
	if i < 0 {
		return
	}
	t := a.Snap.Peek().Tasks[i]
	full, call := app.NewLoad(a, func() (core.Task, error) { return a.Core.Task(id) }), a.NewCall()
	a.Post(full.Reload)
	yes, word, fn, no, not := "Accept", "accept this task?", a.Core.Accept, "Later", a.Core.Defer
	if t.Held == "approval" {
		yes, word, fn, no, not = "Approve", "approve this task?", a.Core.Approve, "Deny", a.Core.Deny
	}
	do := func(fn func(string) error) func() {
		return func() { call.Run(func() error { return fn(id) }, nil) }
	}
	ui.Column().Role(ui.RoleGroup).Label("Task "+id).Style(amber, s.Gap(8)).Children(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			ui.Text(t.From).Style(kit.One, s.FontWeight(s.Medium))
			ui.Icon(icon.ArrowRight).Style(kit.I14, kit.Muted)
			ui.Text(t.To).Style(kit.One, s.FontWeight(s.Medium))
			ui.Text(word).Style(kit.One, s.TextColor(kit.Amber), s.Shrink(1e9))
		})
		whole := ui.NewSignal(false)
		ui.DynamicOn(func() bool { return full.Ready.Get() && full.Err.Get() == "" }, func(known bool) {
			text := kit.Visible(t.Message)
			if known {
				text = kit.Visible(full.Value.Peek().Message)
			}
			long := len([]rune(text)) > 600 || strings.Count(text, "\n") > 8
			ui.Text(text).Style(kit.Wide, kit.Muted, s.FontFeatures("liga=0,calt=0"), s.Dynamic(func() s.Attr {
				if long && !whole.Get() || !known {
					return s.MaxLines(8)
				}
				return s.MaxLines(0)
			}))
			ui.Row().Style(kit.Row, s.Gap(6)).Children(func() {
				if known {
					kit.BusyButton(kit.Default, kit.XS, icon.Check, yes, call.Busy, do(fn)).Label(yes + " " + id)
				} else {
					kit.Button(kit.Default, kit.XS, icon.Messages, "Read it", func() { a.Go(app.Target{Task: id}) }).Label("Read " + id)
				}
				kit.Button(kit.Outline, kit.XS, nil, no, do(not)).Label(no + " " + id).Disabled(call.Busy)
				ui.Show(func() bool { return known && long && !whole.Get() }, func() {
					kit.Button(kit.Ghost, kit.XS, nil, "Show all of it", func() { whole.Set(true) }).Label("Show all of " + id)
				})
			})
		})
		kit.ErrorBox(call.Err.Get, 3)
	})
}

func problems(a *app.App, now func() time.Time) {
	lines(a, "Problems", kit.Red, func() []app.Note { return wrong(a) }, now)
	ui.Show(func() bool { m := a.Snap.Get(); return len(m.Warnings)+len(m.Git) > 0 }, func() { worthKnowing(a) })
}

// lines is a list of notes under a title, nothing while there are none.
func lines(a *app.App, name string, colour s.Color, list func() []app.Note, now func() time.Time) {
	// What a line shows, by which it stays while others change; what it does
	// is asked for as it's pressed.
	type line struct {
		id, title, detail, action string
		at                        time.Time
		icon                      *ui.SVG
		first                     bool
	}
	run := func(id string) func() {
		return func() {
			for _, x := range ui.Untrack(list) {
				if x.ID == id {
					x.Run()
					return
				}
			}
		}
	}
	ui.Show(func() bool { return len(list()) > 0 }, func() {
		all := ui.NewSignal(false)
		more := func() bool { return !all.Get() && len(list()) > most+1 } // one more is no longer than the button
		ui.Column().Role(ui.RoleGroup).Label(name).Style(kit.Wide, s.Gap(8)).Children(func() {
			ui.Text(name).Role(ui.RoleHeading).Style(title, s.TextColor(colour))
			ui.Column().Style(kit.Wide, s.Radius(10), s.BorderWidth(1), s.BorderColor(kit.Hairline), s.Background(kit.InputFill), s.Overflow(s.Clip)).Children(func() {
				ui.For(func() (out []line) {
					notes := list()
					if more() {
						notes = notes[:most]
					}
					for i, x := range notes {
						out = append(out, line{x.ID, x.Title, x.Detail, x.Action, x.At, x.Icon, i == 0})
					}
					return out
				}, func(x line) line { return x }, func(x line) {
					look := s.Of(kit.Row, kit.Wide, s.Justify(s.Start), s.Gap(12), s.Padding(10, 12), s.FontSize(14), s.BorderWidth(1, 0, 0, 0), s.BorderColor(kit.Hairline))
					if x.first {
						look = s.Of(look, s.BorderWidth(0))
					}
					text := func() {
						ui.Icon(x.icon).Style(kit.I16, s.TextColor(colour))
						ui.Column().Style(kit.Grow, s.Gap(2), s.Align(s.Start)).Children(func() {
							ui.Text(x.title).Style(kit.One, s.FontWeight(s.Medium)).TooltipTruncated()
							if x.detail != "" {
								ui.Text(x.detail).Style(kit.Wide, s.MaxLines(3), kit.Small, s.TextAlign(s.Start)).TooltipTruncated()
							}
						})
						if !x.at.IsZero() {
							ui.Text(func() string { return kit.Ago(x.at, now()) }).Style(kit.Small, s.SingleLine(true), s.NoShrink(true)).Tooltip(kit.FullTime(x.at))
						}
					}
					if x.action == "" {
						ui.ButtonBase().Label(x.title).OnClick(run(x.id)).Style(look, s.Hover(s.Background(kit.AccentHalf))).Children(text)
						return
					}
					ui.Row().Style(look).Children(func() {
						text()
						kit.Button(kit.Outline, kit.XS, nil, x.action, run(x.id)).Label(x.action + ": " + x.title).Style(s.NoShrink(true))
					})
				})
			})
			ui.Show(more, func() {
				kit.Button(kit.Ghost, kit.SM, nil, "Show all", func() { all.Set(true) }).Label("Show all: " + name).Style(s.AlignSelf(s.Start))
			})
		})
	})
}

// links are the ways on from here: the agents the user was at last, and what
// they'd do next.
func links(a *app.App) {
	ui.Column().Role(ui.RoleGroup).Label("Go on").Style(kit.Wide, s.Gap(8)).Children(func() {
		ui.Text("Go on").Role(ui.RoleHeading).Style(title)
		ui.Row().Style(kit.Row, kit.Wide, s.Wrap(true), s.Gap(8)).Children(func() {
			ui.For(func() (out []string) {
				m := a.Snap.Get()
				for _, x := range a.Recent.Get() {
					if m.Agent(x) != nil && len(out) < 4 {
						out = append(out, x)
					}
				}
				return out
			}, func(x string) string { return x }, func(addr string) {
				ui.ButtonBase().Label("Open "+addr).OnClick(func() { a.ShowAgent(addr) }).
					Style(kit.Row, s.Gap(8), s.Height(32), s.MaxWidth(240), s.Padding(0, 12), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.FontSize(14), s.Hover(s.Background(kit.AccentHalf))).Children(func() {
					app.StateDot(8, app.OfAgent(a, addr, func(x *core.Agent) state.State { return x.State }))
					ui.Text(addr).Style(kit.One)
				})
			})
		})
		ui.Row().Style(kit.Row, kit.Wide, s.Wrap(true), s.Gap(8)).Children(func() {
			kit.Button(kit.Outline, kit.MD, icon.Plus, "Add an agent…", func() { a.AddProject.Set(&app.AddProject{}) })
			kit.Button(kit.Outline, kit.MD, icon.Send, "Send a task…", func() { a.Show(app.View{Kind: app.Messages}) })
			kit.Button(kit.Outline, kit.MD, icon.Machine, "Machines", func() { a.Show(app.View{Kind: app.Machines}) })
			ui.Show(func() bool {
				return slices.ContainsFunc(a.Snap.Get().Agents, func(x core.Agent) bool { return x.Lifecycle == "resident" && !x.Running })
			}, func() {
				kit.Button(kit.Outline, kit.MD, icon.Play, "Start the always-on agents", a.StartResidents)
			})
		})
	})
}

// worthKnowing is what agentyard warns of.
func worthKnowing(a *app.App) {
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
