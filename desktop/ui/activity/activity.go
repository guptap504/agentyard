// Package activity is the Activity view: what the daemon does as it does it
// (starts, builds, deliveries, recovery), and what happened (its audit log).
// Both have the newest last, and follow it while the end shows.
package activity

import (
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/progress"
)

const (
	maxSteps = 400
	maxLines = 2000
	pollLog  = 3 * time.Second
)

// New is the feature.
func New(a *app.App) app.Feature {
	v := &view{a: a, tab: ui.NewSignal("live"), only: ui.NewSignal(""), steps: ui.NewSignalFunc[[]step](nil, nil), lines: ui.NewSignalFunc[[]core.LogLine](nil, nil), read: ui.NewSignal(false), err: ui.NewSignal("")}
	return app.Feature{Name: "activity",
		Start:   func() { app.On(a, func(e core.Progress) { v.step(e.Event) }) },
		Screens: map[app.Kind]app.Screen{app.Activity: {Title: "Activity", Header: v.header, Body: v.body}}}
}

// step is a step of the daemon's with a number of its own, which its row
// keeps as older ones go. (App.Progress has none, and downloads' ticks.)
type step struct {
	n int
	progress.Event
}

type view struct {
	a         *app.App
	tab, only *ui.Signal[string]

	n     int
	steps *ui.Signal[[]step]

	// The log read so far, kept while other views show.
	lines *ui.Signal[[]core.LogLine]
	read  *ui.Signal[bool] // once, at least
	err   *ui.Signal[string]
}

func (v *view) step(e progress.Event) {
	if e.Tick() || e.Step == progress.StepTemplateOutput {
		return
	}
	v.n++
	v.steps.Set(last(append(slices.Clone(v.steps.Peek()), step{v.n, e}), maxSteps))
}

func last[T any](xs []T, n int) []T { return xs[max(0, len(xs)-n):] }

func (v *view) header() {
	ui.Text("Activity").Role(ui.RoleHeading).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true), s.NoShrink(true))
	kit.Segments(v.tab, "Show", []kit.Option{{Value: "live", Label: "Live"}, {Value: "log", Label: "Log"}}).Style(s.AlignSelf(s.Center))
	ui.Spacer()
	kit.Select(v.only, "Agent", func() []kit.Option {
		m := v.a.Snap.Get()
		out := []kit.Option{{Label: "every agent"}}
		for _, x := range m.Agents {
			out = append(out, kit.Option{Value: x.Address, Label: x.Address})
		}
		return out
	}).Style(s.Width(200), s.MinWidth(80), s.Height(28), s.FontSize(12))
}

func (v *view) body() {
	ui.Show(func() bool { return v.tab.Get() == "live" }, v.live, v.log)
}

var (
	list = s.Of(s.Grow(1), s.MinHeight(0), kit.Wide)
	line = s.Of(kit.Wide, s.Align(s.Start), s.Gap(12), s.FontSize(12), s.LineHeight(20.0/12))
	dim  = s.Of(kit.Muted, s.SingleLine(true), s.NoShrink(true))
)

func (v *view) live() {
	steps := func() []step {
		only := v.only.Get()
		return slices.DeleteFunc(slices.Clone(v.steps.Get()), func(e step) bool { return only != "" && e.Agent != only })
	}
	ui.Show(func() bool { return len(steps()) == 0 }, func() {
		kit.Empty("activity", "Nothing yet", "The daemon's steps show here as they happen: agents starting, templates building, messages delivered, recovery.")
	}, func() {
		ui.List(steps, func(e step) int { return e.n }, func(e step, _ ui.ListRow) {
			mark, tone := "·", kit.Muted
			switch e.Status {
			case progress.OK:
				mark, tone = "✓", s.TextColor(kit.Green)
			case progress.Fail:
				mark, tone = "✗", s.TextColor(kit.Red)
			case progress.Start:
				mark, tone = "›", s.TextColor(kit.Sky)
			}
			ui.Row().Style(line, kit.Mono).Children(func() {
				ui.Text(kit.Clock(e.Time)).Style(dim)
				ui.Text(e.Agent).Style(kit.One, s.Width(112), s.NoShrink(true), s.TextColor(kit.Sky)).Tooltip(e.Agent)
				ui.Text(mark).Style(tone, s.Width(12), s.NoShrink(true), s.TextAlign(s.Center))
				msg := ui.Text(kit.Calm(e.Msg)).Selectable().Style(kit.Grow)
				if e.Status == progress.Fail {
					msg.Style(s.TextColor(kit.Red))
				}
			})
		}).Label("Steps").FollowEnd().EstimatedRowHeight(22).RowStyle(s.Padding(1, 16)).Style(list, kit.ListPadding(12, 0, 12, 0))
	})
}

// about says whether a log line is about the agent at addr: it's the
// line's agent or an end of its task, itself or one of its workers. Not an
// agent whose address only has addr in it (web@orb, webapp).
func about(l core.LogLine, addr string) bool {
	is := func(who string) bool { return who == addr || strings.HasPrefix(who, addr+"#") }
	return is(l.Agent) || slices.ContainsFunc(strings.Split(l.Who, " → "), is)
}

func (v *view) log() {
	v.poll()
	lines := func() []core.LogLine {
		only := v.only.Get()
		return slices.DeleteFunc(slices.Clone(v.lines.Get()), func(l core.LogLine) bool {
			return only != "" && !about(l, only)
		})
	}
	ui.Column().Style(kit.Fill).Children(func() {
		ui.Show(func() bool { return v.err.Get() != "" }, func() {
			ui.Column().Style(kit.Wide, s.NoShrink(true), s.Padding(16, 16, 0, 16)).Children(func() { kit.ErrorBox(v.err.Get) })
		})
		ui.Show(func() bool { return len(lines()) == 0 }, func() {
			ui.Text(func() string {
				switch {
				case !v.read.Get() && v.err.Get() == "":
					return "Reading the audit log…"
				case !v.read.Get():
					return ""
				case len(v.lines.Get()) > 0:
					return "Nothing about " + v.only.Get() + " in the last " + kit.Plural(len(v.lines.Get()), "line") + "."
				}
				return "The audit log is empty."
			}).Style(kit.Small, kit.Wide, s.Padding(24), s.TextAlign(s.Center))
		}, func() {
			ui.List(lines, func(l core.LogLine) int64 { return l.ID }, func(l core.LogLine, _ ui.ListRow) {
				ui.Row().Style(line).Children(func() {
					ui.Text(kit.Stamp(l.At, time.Now())).Style(dim, s.Width(84))
					ui.Text(l.Who).Style(kit.One, s.Width(176), s.NoShrink(true), s.TextColor(kit.Sky)).Tooltip(l.Who)
					ui.Text(kit.Calm(l.What)).Selectable().Style(kit.Grow)
					if l.Task != "" {
						ui.Text(l.Task).Selectable().Style(dim, kit.Mono, s.FontSize(11))
					}
				})
			}).Label("Audit log").FollowEnd().EstimatedRowHeight(31).RowStyle(s.Of(s.Padding(5, 16), s.Radius(0), s.BorderWidth(0, 0, 1, 0), s.BorderColor(kit.Hairline))).Style(list, kit.ListPadding(12, 0, 12, 0))
		})
	})
}

// poll reads on in the log while it shows, and the app is in front. The next
// read is timed from the end of the last, so that a slow one can't overlap
// it and give the same lines twice.
func (v *view) poll() {
	c, stopped, cancel := ui.Current(), false, func() {}
	var pull func()
	later := func() { cancel = c.After(pollLog, pull) }
	pull = func() {
		if stopped {
			return
		}
		if !v.a.Core.Front() && v.read.Peek() {
			later()
			return
		}
		after, limit := int64(0), 300
		if have := v.lines.Peek(); len(have) > 0 {
			after, limit = have[len(have)-1].ID, 500
		}
		app.Go(v.a, func() ([]core.LogLine, error) { return v.a.Core.Log(after, limit) }, func(got []core.LogLine, err error) {
			// Only what's new: the view may have closed and opened, and read, since.
			if have := v.lines.Peek(); len(have) > 0 {
				got = slices.DeleteFunc(slices.Clone(got), func(l core.LogLine) bool { return l.ID <= have[len(have)-1].ID })
			}
			if err != nil {
				v.err.Set(err.Error())
			} else {
				v.err.Set("")
				v.read.Set(true)
				if len(got) > 0 {
					v.lines.Set(last(slices.Concat(v.lines.Peek(), got), maxLines))
				}
			}
			if !stopped {
				later()
			}
		})
	}
	v.a.Post(pull)
	ui.OnCleanup(func() { stopped = true; cancel() })
}
