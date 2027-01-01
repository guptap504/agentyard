package scheduled

import (
	"cmp"
	"fmt"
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
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/schedule"
)

// How often, as the sheet asks it.
const (
	daily   = "day"
	weekly  = "week"
	monthly = "month"
	often   = "often"
)

var weekdays = []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}

// form is a scheduled task being made or changed.
type form struct {
	f   *feature
	was core.Schedule // as it is; with no ID it's new

	agent, name, text   *ui.Signal[string]
	how, at, day, every *ui.Signal[string]
	days                *ui.Signal[[]string]
	apart               *ui.Signal[bool] // in a subagent of its own, made with it
	made                string           // that subagent, once it's there: a second try doesn't make it again
	save                *app.Call
	first               core.Schedule // as the form opened
}

func (f *feature) sheet() {
	a := f.a
	now := ui.NewSignal[*form](nil) // kept as it closes, for its way out
	open := ui.NewSignal(false)
	ui.Watch(a.Schedule.Get, func(ask, _ *app.Schedule) {
		if ask == nil {
			open.Set(false)
			return
		}
		x := core.Schedule{Agent: ask.Agent, Message: ask.Message, When: schedule.When{At: "09:00"}}
		if ask.ID != "" {
			was, ok := ui.Untrack(func() core.Schedule { x, _ := f.get(ask.ID); return x }), true
			if ok = was.ID != ""; !ok {
				a.Toast(ui.Toast{ID: "schedule-gone", Type: "warning", Title: "That scheduled task isn't there any more"})
				a.Post(func() { a.Schedule.Set(nil) })
				return
			}
			x = was
		}
		now.Set(newForm(f, x))
		open.Set(true)
	})
	ui.Watch(open.Get, func(on, _ bool) {
		if !on { // unless Keep opens it again at once
			a.Post(func() {
				if !open.Peek() {
					a.Schedule.Set(nil)
				}
			})
		}
	})
	with := func(fn func(*form)) func() {
		return func() {
			ui.DynamicOn(now.Get, func(x *form) {
				if x != nil {
					fn(x)
				}
			})
		}
	}
	keep, shut := forms.Keep(a, open, "Discard what you changed?", "It isn't kept.", func() bool {
		x := now.Peek()
		return x != nil && !x.save.Busy.Peek() && ui.Untrack(x.changed)
	})
	kit.Dialog{Title: "Scheduled task", Width: 560, Keep: keep, Icon: icon.Repeat,
		Of: func() string { return fmt.Sprintf("%p", a.Schedule.Get()) },
		TitleOf: func() string {
			if x := now.Get(); x != nil && x.was.ID != "" {
				return x.was.Name
			}
			return "Schedule a task"
		},
		DescriptionOf: func() string {
			if x := now.Get(); x != nil && x.was.By != "" {
				return x.was.By + " asked for it, and you approved it."
			}
			return "An agent gets it each time, as a task from you, and replies in Messages."
		},
		Body: with((*form).body),
		Pinned: with(func(x *form) {
			ui.Show(func() bool { return x.save.Err.Get() != "" }, func() {
				ui.Column().Style(kit.Wide, s.Padding(12, 16)).Children(func() { kit.ErrorBox(x.save.Err.Get) })
			})
		}),
		Footer: with(func(x *form) {
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { open.Set(false) })
			label := "Save"
			if x.was.ID == "" {
				label = "Schedule it"
			}
			kit.BusyButton(kit.Default, kit.MD, nil, label, x.save.Busy, func() { x.send(shut) }).
				Disabled(func() bool { return x.save.Busy.Get() || x.problem() != "" })
		}),
	}.Sheet(open)
}

func newForm(f *feature, x core.Schedule) *form {
	w := x.When
	g := &form{f: f, was: x, agent: ui.NewSignal(x.Agent), name: ui.NewSignal(x.Name), text: ui.NewSignal(x.Message), how: ui.NewSignal(daily),
		at: ui.NewSignal(cmp.Or(w.At, "09:00")), day: ui.NewSignal("1"), every: ui.NewSignal("60"), days: ui.NewSignalFunc(weekdays[:5:5], slices.Equal[[]string]), apart: ui.NewSignal(x.ID == "" && x.Agent != "" && !isSub(x.Agent)), save: f.a.NewCall()}
	switch {
	case w.Every > 0:
		g.how.Set(often)
		g.every.Set(strconv.Itoa(w.Every))
	case w.MonthDay > 0:
		g.how.Set(monthly)
		g.day.Set(strconv.Itoa(w.MonthDay))
	case len(w.Days) > 0:
		g.how.Set(weekly)
		var on []string
		for i, name := range weekdays {
			if slices.Contains(w.Days, time.Weekday((i+1)%7)) {
				on = append(on, name)
			}
		}
		g.days.Set(on)
	}
	if x.Agent == "" {
		// The agent the user was at last, of those that can.
		if all := ui.Untrack(g.agents); len(all) > 0 {
			who := all[0].Value
			for _, r := range f.a.Recent.Peek() {
				if slices.ContainsFunc(all, func(o kit.Option) bool { return o.Value == r }) {
					who = r
					break
				}
			}
			g.agent.Set(who)
			g.apart.Set(!isSub(who))
		}
	}
	g.first = ui.Untrack(g.value)
	return g
}

func isSub(addr string) bool { return config.SubOf(addr) != "" }

func hostOf(addr string) string { _, h, _ := strings.Cut(addr, "@"); return h }

// agents are those that can do it: of a task that exists, those of its
// machine, which keeps it.
func (x *form) agents() (out []kit.Option) {
	for _, y := range x.f.a.Snap.Get().Agents {
		if !able(y) || x.was.ID != "" && hostOf(y.Address) != hostOf(x.was.Agent) {
			continue
		}
		o := kit.Option{Value: y.Address, Label: y.Address, Icon: icon.Agent}
		if isSub(y.Address) {
			o.Icon = icon.Subagent
		}
		if y.Description != nil {
			o.Detail = *y.Description
		}
		out = append(out, o)
	}
	return out
}

// value is what the form says.
func (x *form) value() core.Schedule {
	v := x.was
	v.Agent, v.Name, v.Message = x.agent.Get(), strings.TrimSpace(x.name.Get()), strings.TrimSpace(x.text.Get())
	w := schedule.When{At: strings.TrimSpace(x.at.Get()), Zone: x.was.When.Zone}
	switch x.how.Get() {
	case often:
		n, _ := strconv.Atoi(x.every.Get())
		v.When = schedule.When{Every: n}
		return v
	case weekly:
		for i, name := range weekdays {
			if slices.Contains(x.days.Get(), name) {
				w.Days = append(w.Days, time.Weekday((i+1)%7))
			}
		}
	case monthly:
		if w.MonthDay, _ = strconv.Atoi(strings.TrimSpace(x.day.Get())); w.MonthDay == 0 {
			w.MonthDay = -1
		}
	}
	// Another machine may be elsewhere: the time is the user's own.
	if hostOf(v.Agent) != "" && w.Zone == "" {
		w.Zone = core.Zone()
	}
	v.When = w
	return v
}

func (x *form) changed() bool {
	v, was := x.value(), x.first
	return v.Agent != was.Agent || v.Name != was.Name || v.Message != was.Message || v.When.String() != was.When.String()
}

// whenProblem is what's wrong with when it runs, "" for nothing.
func (x *form) whenProblem() string {
	if x.how.Get() == weekly && len(x.days.Get()) == 0 {
		return "Choose a day."
	}
	v := x.value()
	if v.When.MonthDay < 0 {
		return "A day of the month, from 1 to 31."
	}
	if _, err := v.When.Tidy(); err != nil {
		return upper(err.Error()) + "."
	}
	return ""
}

func (x *form) problem() string {
	if x.agent.Get() == "" {
		return "Choose an agent."
	}
	if strings.TrimSpace(x.text.Get()) == "" {
		return "Say what it should do."
	}
	if p := x.whenProblem(); p != "" {
		return p
	}
	if _, err := x.value().Check(); err != nil {
		return upper(err.Error()) + "."
	}
	return ""
}

// canApart says whether a subagent of its own is offered.
func (x *form) canApart() bool { return x.was.ID == "" && x.agent.Get() != "" && !isSub(x.agent.Get()) }

func (x *form) body() {
	ui.Column().Style(kit.Wide, s.Gap(16)).Children(func() {
		kit.Field{Label: "What to do", Icon: icon.Messages, Hint: "Say it in full: the agent may not remember what you talked about today."}.Show(func() {
			kit.TextArea(x.text, "What to do", "e.g. Run all the tests. Fix what's simple, and tell me what isn't.", 5)
		})
		kit.Field{Label: "Name", Icon: icon.Tag}.Show(func() { kit.TextField(x.name, "Name", "e.g. Nightly tests (optional)") })
		kit.Field{Label: "Who does it", Icon: icon.Agent, HintOf: func() string {
			if h := hostOf(x.agent.Get()); h != "" {
				return h + " keeps it, and runs it with this computer off."
			}
			return "It runs while this computer is on and awake. What was missed runs once, when it's back."
		}}.Show(func() {
			kit.Select(x.agent, "Who does it", x.agents)
			ui.Show(x.canApart, func() {
				ui.Column().Style(kit.Wide, s.PaddingTop(8)).Children(func() {
					kit.Checkbox(x.apart, "In a subagent of its own", "It remembers its earlier runs, and keeps them out of the agent's main conversation.")
				})
			})
		})
		kit.Field{Label: "When", Icon: icon.Clock, Error: x.whenProblem, HintOf: func() string {
			if x.whenProblem() != "" {
				return ""
			}
			w, _ := x.value().When.Tidy()
			zone := ""
			if w.Zone == "" && w.Every == 0 && hostOf(x.agent.Get()) != "" {
				zone = ", by " + hostOf(x.agent.Get()) + "'s clock"
			}
			return upper(w.String()) + zone + ". Next: " + when(w.Next(time.Now()), time.Now()) + "."
		}}.Show(func() {
			ui.Column().Style(kit.Wide, s.Gap(10)).Children(func() {
				kit.Segments(x.how, "How often", []kit.Option{{Value: daily, Label: "Every day"}, {Value: weekly, Label: "Some days"}, {Value: monthly, Label: "Monthly"}, {Value: often, Label: "Every few hours"}})
				ui.DynamicOn(x.how.Get, func(how string) {
					if how == weekly {
						kit.PickChips(x.days, "Days", func() []string { return weekdays })
					}
					ui.Row().Style(kit.Row, s.Gap(8), s.FontSize(14)).Children(func() {
						switch how {
						case often:
							ui.Text("Every")
							kit.Select(x.every, "Every", x.spans).Style(s.Width(160))
							return
						case monthly:
							ui.Text("On day")
							kit.TextField(x.day, "Day of the month", "1").Style(s.Width(64))
						}
						ui.Text("at")
						kit.TextField(x.at, "Time", "09:00").Style(s.Width(88))
					})
				})
			})
		})
		if len(x.was.Runs) > 0 {
			x.runs()
		}
	})
}

// spans are the times between two runs to choose from, its own among them.
func (x *form) spans() (out []kit.Option) {
	all := []int{5, 15, 30, 60, 120, 180, 240, 360, 720, 1440}
	if n := x.was.When.Every; n > 0 && !slices.Contains(all, n) {
		all = append(all, n)
		slices.Sort(all)
	}
	for _, n := range all {
		label := kit.Plural(n, "minute")
		if n%60 == 0 {
			label = kit.Plural(n/60, "hour")
		}
		out = append(out, kit.Option{Value: strconv.Itoa(n), Label: label})
	}
	return out
}

// runs are its last ones.
func (x *form) runs() {
	kit.Field{Label: "Last runs", Icon: icon.Activity}.Show(func() {
		ui.Column().Role(ui.RoleList).Label("Last runs").Style(kit.Wide, s.Gap(6), s.FontSize(14)).Children(func() {
			for _, r := range x.was.Runs {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(10)).Children(func() {
					w := words[r.How]
					kit.Dot(8, w.colour)
					ui.Text(r.At.Local().Format("Jan 2, 15:04")).Style(s.NoShrink(true), s.Width(104))
					ui.Text(strings.TrimSuffix(w.text+": "+kit.Calm(r.Note), ": ")).Style(kit.One, kit.Grow, kit.Muted).TooltipTruncated()
					if r.Task != "" && !strings.Contains(r.Task, "@") {
						kit.Button(kit.Ghost, kit.XS, nil, r.Task, func() {
							x.f.a.Schedule.Set(nil)
							x.f.a.Go(app.Target{Task: r.Task})
						}).Label("Show " + r.Task)
					}
				})
			}
		})
	})
}

// nameFor is a name for a subagent of main's that does a task called t.
func nameFor(m core.Snapshot, main, t string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(t) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
		if b.Len() >= 24 {
			break
		}
	}
	base := strings.Trim(b.String(), "-")
	if config.NewName(base) != nil {
		base = "scheduled"
	}
	name := base
	for i := 2; m.Agent(config.SubAddress(main, name)) != nil; i++ {
		name = fmt.Sprint(base, "-", i)
	}
	return name
}

func (x *form) send(shut func()) {
	if x.save.Busy.Peek() || ui.Untrack(x.problem) != "" {
		return
	}
	a := x.f.a
	v, err := ui.Untrack(x.value).Check()
	if err != nil {
		return
	}
	if ui.Untrack(x.canApart) && x.apart.Peek() {
		if config.MainOf(x.made) != v.Agent {
			x.made = ""
		}
		sub := cmp.Or(x.made, config.SubAddress(v.Agent, nameFor(a.Snap.Peek(), v.Agent, v.Name)))
		made := x.made != ""
		v.Agent = sub
		x.save.Run(func() error {
			if !made {
				if err := a.Core.SaveSubagent(sub, core.Subagent{Description: "Does the scheduled task “" + v.Name + "”."}, true); err != nil {
					return err
				}
				a.Post(func() { x.made = sub })
			}
			_, err := a.Core.SaveSchedule(v)
			return err
		}, func() { x.done(v, shut) })
		return
	}
	x.save.Run(func() error { _, err := a.Core.SaveSchedule(v); return err }, func() { x.done(v, shut) })
}

func (x *form) done(v core.Schedule, shut func()) {
	shut()
	x.f.list.Reload()
	if x.was.ID == "" {
		t := ui.Toast{ID: "scheduled", Type: "success", Title: "Scheduled “" + v.Name + "”", Description: upper(v.When.String()) + ", by " + v.Agent + "."}
		if x.f.a.View.Peek().Kind != app.Scheduled {
			t.Action, t.OnAction = "Show", func() { x.f.a.Show(app.View{Kind: app.Scheduled}) }
		}
		x.f.a.Toast(t)
	}
}
