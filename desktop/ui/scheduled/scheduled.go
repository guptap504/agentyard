// Package scheduled is the Scheduled view: the tasks agents are given again
// and again. The list has a row for each, and a sheet (sheet.go) makes and
// changes one. Each agent's machine keeps and sends its own, with the app
// closed too.
package scheduled

import (
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/schedule"
)

type feature struct {
	a    *app.App
	list *app.Load[listing]
	find *ui.Signal[string]
}

type listing struct {
	all     []core.Schedule
	missing map[string]string // by machine, "" this one
}

// New is the feature.
func New(a *app.App) app.Feature {
	f := &feature{a: a, find: ui.NewSignal("")}
	f.list = app.NewLoad(a, func() (l listing, err error) {
		l.all, l.missing, err = a.Core.Schedules()
		return l, err
	})
	a.NextUp = f.next
	return app.Feature{
		Name:    "scheduled",
		Screens: map[app.Kind]app.Screen{app.Scheduled: {Title: "Scheduled", Header: f.header, Body: f.view}},
		Overlay: f.sheet,
		Problems: func() (out []app.Note) {
			for _, x := range f.list.Value.Get().all {
				if x.Paused && x.Why != "" {
					out = append(out, app.Note{ID: "schedule:" + x.ID, Icon: icon.Repeat, Title: "“" + x.Name + "” of " + x.Agent + " is paused", Detail: kit.Calm(upper(x.Why) + lastWords(x)), Action: "Open", Run: func() { f.edit(x.ID) }})
				}
			}
			return out
		},
		Commands: func() []app.Command {
			return []app.Command{{ID: "schedule", Group: "agentyard", Title: "Schedule a task…", Words: "repeat recurring cron daily weekly every timer automation", Icon: icon.Repeat, Run: func() { f.fresh("") }}}
		},
		AgentMenu: func(agent string) []kit.MenuItem {
			if x := a.PeekAgent(agent); x == nil || !able(*x) {
				return nil
			}
			return []kit.MenuItem{{Text: "Schedule a task…", Run: func() { f.fresh(agent) }}}
		},
		Start: func() {
			app.On(a, func(e core.Progress) {
				if e.Op == progress.OpSchedule {
					f.list.Reload()
				}
			})
			app.On(a, func(core.HostBack) { f.list.Reload() })
			running, links := false, ""
			app.On(a, func(e core.SnapshotChanged) {
				var up []string
				for _, l := range e.Snapshot.Links {
					if l.Up {
						up = append(up, l.Host)
					}
				}
				now, names := e.Snapshot.Daemon != nil, strings.Join(up, ",")
				if now && !running || names != links {
					f.list.Reload()
				}
				running, links = now, names
			})
			f.list.Reload()
		},
	}
}

// able says whether an agent can have scheduled tasks.
func able(x core.Agent) bool { return x.Kind != "worker" && x.InstanceOf == "" }

func (f *feature) fresh(agent string) { f.a.Schedule.Set(&app.Schedule{Agent: agent}) }
func (f *feature) edit(id string)     { f.a.Schedule.Set(&app.Schedule{ID: id}) }

func (f *feature) get(id string) (core.Schedule, bool) {
	all := f.list.Value.Get().all
	i := slices.IndexFunc(all, func(x core.Schedule) bool { return x.ID == id })
	if i < 0 {
		return core.Schedule{}, false
	}
	return all[i], true
}

// next is what runs next, for Home.
func (f *feature) next() (out []app.Note) {
	for _, x := range f.list.Value.Get().all {
		if !x.Paused {
			out = append(out, app.Note{ID: "next:" + x.ID, Icon: icon.Repeat, Title: x.Name, Detail: when(x.Next, time.Now()) + " · " + x.Agent, Run: func() { f.a.Show(app.View{Kind: app.Scheduled}); f.edit(x.ID) }})
		}
	}
	return out
}

func (f *feature) header() {
	ui.Text("Scheduled").Role(ui.RoleHeading).Style(kit.One, s.FontSize(14), s.FontWeight(s.Semibold), s.NoShrink(true))
	ui.Text("tasks your agents get again and again").Style(kit.One, kit.Grow, kit.Small)
	kit.Button(kit.Outline, kit.XS, icon.Plus, "Schedule a task…", func() { f.fresh("") }).Style(s.NoShrink(true))
}

func (f *feature) view() {
	f.a.Post(f.list.Reload)
	now := kit.Minutes()
	none := func() bool {
		l := f.list.Value.Get()
		return f.list.Ready.Get() && len(l.all) == 0 && f.list.Err.Get() == ""
	}
	kit.Page(func() {
		ui.Column().Style(kit.Wide, s.Align(s.Center), s.Padding(24)).Children(func() {
			ui.Column().Style(kit.Wide, s.MaxWidth(1080), s.Gap(12)).Children(func() {
				kit.ErrorBox(func() string {
					if e := f.list.Err.Get(); e != "" {
						return "The scheduled tasks couldn't be read: " + e
					}
					return ""
				})
				ui.For(func() (out []string) {
					for host, why := range f.list.Value.Get().missing {
						if host == "" {
							out = append(out, upper(why)+".")
						} else {
							out = append(out, "Those of "+host+" aren't here: "+why+".")
						}
					}
					slices.Sort(out)
					return out
				}, func(t string) string { return t }, func(t string) { kit.Note(kit.Warn, icon.AlertTriangle, t, "") })
				ui.Show(none, func() {
					kit.Empty("messages", "Nothing is scheduled", "Have an agent do something every night, every Monday or every few hours: run the tests, look through new issues, write a report. It runs with this window closed too, while the agent's computer is on.",
						func() { kit.Button(kit.Default, kit.MD, icon.Plus, "Schedule a task…", func() { f.fresh("") }) })
				}, func() { f.table(now) })
			})
		})
	})
}

// The list's columns, as Machines has them: each shows where there's room.
type column struct {
	title       string
	width, from float32
}

var columns = []column{{title: "Task"}, {title: "When", from: 420}, {"Next", 150, 600}, {"Last run", 150, 760}}

const buttons = 104

func (f *feature) table(now func() time.Time) {
	rows := func() []core.Schedule {
		words := strings.Fields(strings.ToLower(f.find.Get()))
		return slices.DeleteFunc(slices.Clone(f.list.Value.Get().all), func(x core.Schedule) bool {
			in := strings.ToLower(strings.Join([]string{x.Name, x.Agent, x.Message, x.When.String()}, " "))
			return slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(in, w) })
		})
	}
	ui.Show(func() bool { return len(f.list.Value.Get().all) > 5 || f.find.Get() != "" }, func() {
		kit.SearchField(f.find, "Find a scheduled task", "Find by name, agent or what it does")
	})
	table := ui.Column().Role(ui.RoleTable).Label("Scheduled tasks").Style(kit.Wide, s.NoShrink(true), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(12), s.Overflow(s.Clip), s.FontSize(14))
	size := table.Size()
	cell := func(c column, fn func(look s.Attr)) {
		look := s.Of(s.Grow(1), s.Basis(0), s.MinWidth(0))
		if c.width > 0 {
			look = s.Of(s.Width(c.width), s.NoShrink(true))
		}
		ui.Show(func() bool { return size.Get().Width >= c.from }, func() { fn(look) })
	}
	table.Children(func() {
		ui.Row().Role(ui.RoleRow).Style(kit.Row, kit.Wide, s.Height(36), s.Gap(12), s.Padding(0, 8+buttons, 0, 16), s.Background(kit.AccentHalf)).Children(func() {
			for _, c := range columns {
				cell(c, func(look s.Attr) {
					ui.Text(c.title).Role(ui.RoleColumnHeader).Style(look, kit.Small, s.FontWeight(s.Medium), s.SingleLine(true))
				})
			}
		})
		ui.For(func() (out []string) {
			for _, x := range rows() {
				out = append(out, x.ID)
			}
			return out
		}, func(id string) string { return id }, func(id string) { f.row(id, cell, now) })
		ui.Show(func() bool { return len(rows()) == 0 && f.find.Get() != "" }, func() {
			ui.Text("No scheduled task matches.").Role(ui.RoleStatus).Style(kit.Muted, s.Padding(16))
		})
	})
}

func (f *feature) row(id string, cell func(column, func(s.Attr)), now func() time.Time) {
	x := ui.NewMemoFunc(func() core.Schedule { x, _ := f.get(id); return x }, func(core.Schedule, core.Schedule) bool { return false })
	two := func(top, under func() string, colour func() s.Attr) {
		ui.Column().Style(kit.Wide, s.MinWidth(0), s.Align(s.Start)).Children(func() {
			ui.Text(top).Style(kit.One, s.MaxWidth(s.Percent(100)), s.Dynamic(colour)).TooltipTruncated()
			ui.Show(func() bool { return under() != "" }, func() {
				ui.Text(under).Style(kit.One, s.MaxWidth(s.Percent(100)), kit.Small).TooltipTruncated()
			})
		})
	}
	plain := func() s.Attr { return s.Attr{} }
	cells := []func(){
		func() {
			two(func() string { return x.Get().Name }, func() string { return x.Get().Agent }, func() s.Attr { return s.FontWeight(s.Medium) })
		},
		func() { two(func() string { return upper(x.Get().When.String()) }, func() string { return "" }, plain) },
		func() {
			two(func() string {
				switch x := x.Get(); {
				case x.Paused:
					return "Paused"
				default:
					return when(x.Next, now())
				}
			}, func() string { return x.Get().Why }, func() s.Attr {
				if x := x.Get(); x.Paused && x.Why != "" {
					return s.TextColor(kit.Red)
				} else if x.Paused {
					return kit.Muted
				}
				return s.Attr{}
			})
		},
		func() {
			two(func() string {
				if r := last(x.Get()); r != nil {
					return words[r.How].text
				}
				return "never"
			}, func() string {
				if r := last(x.Get()); r != nil {
					return kit.Ago(r.At, now())
				}
				return ""
			}, func() s.Attr {
				if r := last(x.Get()); r != nil {
					return s.TextColor(words[r.How].colour)
				}
				return kit.Muted
			})
		},
	}
	name := x.Peek().Name
	ui.Row().Role(ui.RoleRow).Label(name).Style(kit.Row, kit.Wide, s.NoShrink(true), s.Padding(0, 8, 0, 0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border), s.Hover(s.Background(kit.AccentHalf))).
		ContextMenu(kit.Menu(func() []kit.MenuItem { return f.menu(ui.Untrack(x.Get)) })).Children(func() {
		ui.ButtonBase().Label("Change "+name).OnClick(func() { f.edit(id) }).Style(kit.Row, kit.Grow, s.MinWidth(0), s.MinHeight(52), s.Justify(s.Start), s.Gap(12), s.Padding(6, 0, 6, 16)).Children(func() {
			for i, c := range columns {
				cell(c, func(look s.Attr) {
					ui.Row().Role(ui.RoleCell).Style(kit.Row, look, s.TextAlign(s.Start)).Children(cells[i])
				})
			}
		})
		ui.Row().Style(kit.Row, s.NoShrink(true), s.Justify(s.End), s.Gap(4), s.Width(buttons)).Children(func() {
			ui.DynamicOn(func() bool { return x.Get().Paused }, func(off bool) {
				if off {
					kit.IconButton(kit.SM, icon.RotateCw, "Resume "+name, "", func() { f.pause(id, false) })
				} else {
					kit.IconButton(kit.SM, icon.Play, "Run "+name+" now", "", func() { f.run(id) })
				}
			})
			kit.IconButton(kit.SM, icon.MoreHorizontal, "More for "+name, "", func() {}).Menu(kit.Menu(func() []kit.MenuItem { return f.menu(ui.Untrack(x.Get)) }))
		})
	})
}

func (f *feature) menu(x core.Schedule) []kit.MenuItem {
	out := []kit.MenuItem{{Text: "Change…", Run: func() { f.edit(x.ID) }}, {Text: "Run it now", Run: func() { f.run(x.ID) }}}
	if x.Paused {
		out = append(out, kit.MenuItem{Text: "Resume", Run: func() { f.pause(x.ID, false) }})
	} else {
		out = append(out, kit.MenuItem{Text: "Pause", Run: func() { f.pause(x.ID, true) }})
	}
	if r := last(x); r != nil && r.Task != "" && !strings.Contains(r.Task, "@") {
		out = append(out, kit.MenuItem{Text: "Show its last task", Run: func() { f.a.Go(app.Target{Task: r.Task}) }})
	}
	if f.a.PeekAgent(x.Agent) != nil {
		out = append(out, kit.MenuItem{Text: "Go to " + x.Agent, Run: func() { f.a.ShowAgent(x.Agent) }})
	}
	return append(out, kit.MenuItem{}, kit.MenuItem{Text: "Delete…", Danger: true, Run: func() { f.remove(x) }})
}

func (f *feature) remove(x core.Schedule) {
	f.a.Confirm(app.Confirm{Title: "Delete “" + x.Name + "”?", Body: "It doesn't run any more. Its agent and what it did stay.", Action: "Delete", Danger: true, Run: func() {
		f.a.Act("Deleting “"+x.Name+"”", func() error { defer f.again(); return f.a.Core.DeleteSchedule(x.ID) })
	}})
}

func (f *feature) pause(id string, on bool) {
	what := "Resuming it"
	if on {
		what = "Pausing it"
	}
	f.a.Act(what, func() error { defer f.again(); return f.a.Core.PauseSchedule(id, on) })
}

func (f *feature) run(id string) {
	x := ui.Untrack(func() core.Schedule { x, _ := f.get(id); return x })
	f.a.Act("Running “"+x.Name+"” now", func() error { defer f.again(); _, err := f.a.Core.RunSchedule(id); return err })
}

// again reads the list again; from any goroutine.
func (f *feature) again() { f.a.Post(f.list.Reload) }

// words is how a run is told.
var words = map[string]struct {
	text   string
	colour s.Color
}{schedule.Running: {"Under way", kit.Sky}, schedule.Done: {"Done", kit.Green}, schedule.Failed: {"Failed", kit.Red}, schedule.Skipped: {"Skipped", kit.Amber}, schedule.Ended: {"Ended", kit.Muted70}}

// last is its newest run, nil before the first.
func last(x core.Schedule) *schedule.Run {
	if len(x.Runs) == 0 {
		return nil
	}
	return &x.Runs[0]
}

func lastWords(x core.Schedule) string {
	if r := last(x); r != nil && r.Note != "" {
		return ", the last time with: " + r.Note
	}
	return "."
}

// when is a time to come, as people say it here.
func when(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if d := t.Sub(now); d < time.Minute {
		return "now"
	} else if d < time.Hour-30*time.Second {
		return "in " + kit.Plural(int((d+30*time.Second)/time.Minute), "minute")
	}
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, time.UTC) }
	switch days := int(day(t).Sub(day(now)).Hours() / 24); {
	case days == 0:
		return "today at " + t.Format("15:04")
	case days == 1:
		return "tomorrow at " + t.Format("15:04")
	case days < 7:
		return t.Format("Monday at 15:04")
	}
	return t.Format("Jan 2 at 15:04")
}

func upper(t string) string {
	if t == "" {
		return ""
	}
	return strings.ToUpper(t[:1]) + t[1:]
}
