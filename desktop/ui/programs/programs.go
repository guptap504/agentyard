// Package programs is the versions of the programs agentyard looks after on a
// machine, but for the coding agents: what runs its agents, on the machine's
// page, and the browser, in the settings.
package programs

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/versions"
)

// Runs says whether name is a program that agents are run with, and Browses
// whether it's of the browser pane.
func Runs(name string) bool {
	return name == setup.Smolvm || name == setup.Rex || name == spec.GVisorTool || name == setup.Devcontainer
}

func Browses(name string) bool { return name == setup.Browser || name == setup.AdBlocker }

// Of are those of all that is says.
func Of(is func(name string) bool, all []versions.Status) []versions.Status {
	return slices.DeleteFunc(slices.Clone(all), func(v versions.Status) bool { return !is(v.Harness) })
}

type list struct {
	a    *app.App
	host string
	m    *forms.Machine
	is   func(name string) bool
	call *app.Call // the look for newer ones
	jobs *installs
}

func newList(a *app.App, host string, m *forms.Machine, is func(name string) bool) *list {
	f := &list{a: a, host: host, m: m, is: is, call: a.NewCall()}
	f.jobs = &installs{f: f, host: host, m: m, of: map[string]*install{}}
	return f
}

// used are those that agents use there, and more what else it can have.
func (f *list) used() []versions.Status {
	if f.host == "" {
		return Of(f.is, f.a.Snap.Get().Versions)
	}
	return Of(f.is, f.m.Get().Versions)
}

func (f *list) more() []versions.Status {
	used := f.used() // m may have been read before an agent got one of them
	return slices.DeleteFunc(Of(f.is, f.m.Get().Available), func(v versions.Status) bool {
		return slices.ContainsFunc(used, func(u versions.Status) bool { return u.Harness == v.Harness })
	})
}

// List is the programs that is says of the machine host ("" this one): which
// version each has, whether that's the newest, and a button that looks for
// newer ones now. A menu stays on one version, or follows the newest. Below
// them is what else the machine can have, to install before it's needed.
func List(a *app.App, host string, m *forms.Machine, is func(name string) bool) {
	f := newList(a, host, m, is)
	ui.Column().Style(kit.Wide, s.Gap(12)).Children(func() {
		f.table()
		ui.Show(func() bool { return len(f.used()) > 0 }, f.checkNow)
		kit.ErrorBox(f.call.Err.Get)
	})
}

// Page is a List of what runs the agents of a machine, as its page has it.
func Page(a *app.App, host string, m *forms.Machine) {
	f := newList(a, host, m, Runs)
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(12)).Children(func() {
		ui.Text("What runs the agents on "+where(host)+". agentyard keeps these programs up to date. Agents get a newer one at their next start.").Style(kit.Grow, kit.Small)
		ui.Show(func() bool { return len(f.used()) > 0 }, f.checkNow)
	})
	kit.ErrorBox(f.call.Err.Get)
	ui.Show(func() bool { return m.Loaded() && len(f.used())+len(f.more()) == 0 }, func() {
		ui.Text("agentyard on " + where(host) + " is too old to say which programs it has: update it first.").Style(kit.Muted)
	})
	f.table()
}

func where(host string) string {
	if host == "" {
		return forms.Here()
	}
	return host
}

// Line says how all are in a line: what's wrong before what's waiting,
// and that before all being well.
func Line(all []versions.Status, busy bool) (text string, bad bool) {
	var refused, waiting, unseen []versions.Status
	for _, v := range all {
		switch {
		case v.State == versions.Checking:
			busy = true
		case v.State == versions.Refused:
			refused = append(refused, v)
		case v.State == versions.Waiting:
			waiting = append(waiting, v)
		case v.Looked.IsZero() && !v.Kept:
			unseen = append(unseen, v)
		}
	}
	say := func(some []versions.Status, more string) string {
		if len(some) == 1 {
			return some[0].Label + ": " + some[0].Text()
		}
		return kit.Plural(len(some), "program") + " " + more
	}
	switch {
	case busy:
		return "looking for newer versions", false
	case len(refused) > 0:
		return say(refused, "stay on a version that works: the newest doesn't"), true
	case len(waiting) > 0:
		return say(waiting, "wait to be checked"), false
	case len(unseen) > 0:
		return say(unseen, "not looked at yet"), false
	}
	if len(all) == 0 {
		return "nothing in use yet", false
	}
	return kit.Plural(len(all), "program") + ", up to date", false
}

// How they are has a column of its own where there's room for it, and else
// stands under the name.
const stateFrom = 620

var columns = []kit.Column{{Title: "Program"}, {Title: "In use", Width: 110, From: 480}, {Title: "State", From: stateFrom}, {Title: "Version", Width: 230}}

func (f *list) table() {
	key := func(v versions.Status) string {
		return v.Harness + "\x00" + v.Version + v.Text() + strings.Join(v.Choices, " ") + strconv.FormatBool(v.Removable)
	}
	ui.Show(func() bool { return len(f.used())+len(f.more()) > 0 }, func() {
		t := ui.Column().Role(ui.RoleTable).Label("Programs").Style(kit.Wide, s.NoShrink(true), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(12), s.Overflow(s.Clip), s.FontSize(14))
		size := t.Size()
		t.Children(func() {
			kit.Header(size, columns, func() float32 { return 8 })
			ui.For(f.used, key, func(v versions.Status) { f.row(v, true, size) })
			ui.Show(func() bool { return len(f.used()) > 0 && len(f.more()) > 0 }, func() {
				ui.Text("Not used here").Style(kit.Wide, line, kit.Small, s.Padding(8, 16), s.Background(kit.AccentHalf))
			})
			ui.For(f.more, key, func(v versions.Status) { f.row(v, false, size) })
		})
	})
}

var line = s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border))

// row is one of them: how it is, with what can be done about that, and the menu
// of its versions.
func (f *list) row(v versions.Status, used bool, size ui.Reader[ui.Size]) {
	job := f.jobs.get(v)
	cells := []func(){
		func() {
			ui.Column().Style(kit.Wide, s.Gap(2)).Children(func() {
				ui.Text(v.Label).Style(s.FontWeight(s.Medium))
				ui.Show(func() bool { return size.Get().Width < stateFrom }, func() { f.state(v, used, job) })
			})
		},
		func() {
			if used {
				ui.Text(or(v.Version, "…")).Style(kit.Mono, s.FontSize(12), kit.One).TooltipTruncated()
			} else {
				ui.Text("no").Style(kit.Muted)
			}
		},
		func() { f.state(v, used, job) },
		func() {
			if used && len(v.Choices) == 0 { // an agentyard that can't keep one
				return
			}
			ui.Column().Style(kit.Wide, s.Gap(6)).Children(func() {
				if used || v.State == versions.Idle && !v.Removable { // setup's: it's there already
					f.version(v, job)
				} else {
					f.pick(v, job)
				}
			})
		},
	}
	ui.Column().Role(ui.RoleRow).Label(v.Label).Style(kit.Wide, line, s.Gap(6), s.Padding(10, 16)).Children(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(12)).Children(func() {
			for i, c := range columns {
				c.Cell(size, func(look s.Attr) { ui.Row().Role(ui.RoleCell).Style(kit.Row, look).Children(cells[i]) })
			}
		})
		kit.ErrorBox(job.call.Err.Get)
	})
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// state is how it is, and the buttons for that. One that isn't there has the
// button that installs it instead.
func (f *list) state(v versions.Status, used bool, job *install) {
	if !used && v.State == versions.Absent {
		ui.Show(job.call.Busy.Get, func() { f.status(v, used, job) }, func() { f.install(v, job) })
		return
	}
	ui.Row().Style(kit.Row, s.MinWidth(0), s.Gap(4)).Children(func() {
		f.status(v, used, job)
		if !v.Removable {
			return
		}
		if !used {
			kit.IconButton(kit.XS, icon.ArrowDown, "Keep "+v.Label+" ready on "+where(f.host)+": up to date though no agent uses it", "", func() { job.install(v, job.pick.Peek(), nil) }).Disabled(job.call.Busy)
		}
		job.remove(v)
	})
}

// status says how it is.
func (f *list) status(v versions.Status, used bool, job *install) {
	ui.Dynamic(func() {
		text, refused := job.text(v), used && v.State == versions.Refused
		if used && f.call.Busy.Get() && v.State != versions.Checking {
			text = "checking"
		}
		t := ui.Text(text).Role(ui.RoleStatus).Style(kit.Small, s.MaxLines(4)).Selectable()
		if refused {
			t.Style(s.TextColor(kit.Amber))
			if v.Failed.Why != "" {
				kit.Tip(t, v.Failed.Why, "")
			}
		}
	})
}

func (f *list) checkNow() {
	b := kit.BusyButton(kit.Outline, kit.SM, icon.RefreshCw, "Look for updates", f.call.Busy, func() {
		f.call.Run(func() error { _, err := f.a.Core.CheckVersions(f.host); return err }, func() { f.m.Reload() })
	})
	b.Label("Look for newer versions on "+where(f.host)).Style(s.NoShrink(true), s.AlignSelf(s.Start))
	kit.Tip(b, "Newer ones are tried on that machine first. Agents get them at their next start or restart.", "")
}

// pick is the menu of the versions that could be installed, and install the
// button that does.
func (f *list) pick(v versions.Status, job *install) {
	kit.Select(job.pick, v.Label+"'s version on "+where(f.host), func() []kit.Option {
		out := []kit.Option{{Label: "Newest that works"}}
		for _, c := range v.Choices {
			out = append(out, kit.Option{Value: c, Label: "Stay on " + c})
		}
		return out
	})
}

func (f *list) install(v versions.Status, job *install) {
	kit.Tip(kit.Button(kit.Outline, kit.XS, icon.ArrowDown, "Install", func() { job.install(v, job.pick.Peek(), nil) }).
		Label("Install "+v.Label+" on "+where(f.host)), "Downloads and checks it now, so it's here when it's first needed, and keeps it up to date.", "")
}

// installs are the installs and removals asked for here, kept while the
// list's rows come and go.
type installs struct {
	f    *list
	host string
	m    *forms.Machine
	of   map[string]*install
}

type install struct {
	in   *installs
	call *app.Call
	pick *ui.Signal[string] // the version to install
	line *ui.Signal[string] // how far it is
}

func (in *installs) get(v versions.Status) *install {
	j := in.of[v.Harness]
	if j == nil {
		pick := ""
		if v.Kept {
			pick = v.Version
		}
		j = &install{in: in, call: in.f.a.NewCall(), pick: ui.NewSignal(pick), line: ui.NewSignal("")}
		in.of[v.Harness] = j
	}
	return j
}

func (j *install) text(v versions.Status) string {
	if line := j.line.Get(); j.call.Busy.Get() && line != "" {
		return line
	}
	return v.Text()
}

func (j *install) install(v versions.Status, version string, failed func()) {
	a := j.in.f.a
	if j.call.Busy.Peek() {
		return
	}
	j.line.Set("installing")
	j.call.Run(func() error {
		err := a.Core.InstallVersion(j.in.host, v.Harness, version, func(line string) { a.Post(func() { j.line.Set(line) }) })
		if err != nil && failed != nil {
			a.Post(failed)
		}
		return err
	}, j.in.m.Reload)
}

// remove is the button that takes v off the machine.
func (j *install) remove(v versions.Status) {
	kit.IconButton(kit.XS, icon.Trash2, "Remove "+v.Label+" from "+where(j.in.host), "", func() {
		j.line.Set("removing")
		j.call.Run(func() error { return j.in.f.a.Core.RemoveVersion(j.in.host, v.Harness) }, j.in.m.Reload)
	}).Disabled(j.call.Busy)
}

// version is the menu of the versions that agents can use. One that no agent
// uses yet is installed when it's chosen.
func (f *list) version(v versions.Status, job *install) {
	call := f.a.NewCall()
	now := func() string {
		if v.Kept {
			return v.Version
		}
		return ""
	}
	pick := ui.NewSignal(now())
	ui.Watch(pick.Get, func(to, _ string) {
		if to == now() {
			return
		}
		if v.Removable {
			job.install(v, to, func() { pick.Set(now()) })
			return
		}
		call.Run(func() error {
			err := f.a.Core.UseVersion(f.host, v.Harness, to)
			if err != nil {
				f.a.Post(func() { pick.Set(now()) })
			}
			return err
		}, func() { f.m.Reload() })
	})
	kit.Select(pick, v.Label+"'s version on "+where(f.host), func() []kit.Option {
		out := []kit.Option{{Label: "Newest that works", Detail: v.Version}}
		if v.Kept {
			out[0].Detail = "each new one is tried here first"
		}
		for _, c := range v.Choices {
			o := kit.Option{Value: c, Label: "Stay on " + c}
			if c == v.Version && !v.Kept {
				o.Detail = "the one in use now"
			}
			out = append(out, o)
		}
		return out
	})
	kit.ErrorBox(call.Err.Get)
}
