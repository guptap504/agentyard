package machines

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
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/versions"
)

// versions are the coding agents, and the smolvm, that the machine host's
// ("" this one) agents run: in a line how they are, which opens to which
// version each has, whether that's the newest, and a button that looks for
// newer ones now. A menu keeps agents on one version, or lets them
// follow the newest. Below them is what else the machine can have, to
// install before an agent needs it. Nothing for a machine whose agentyard is
// too old to say.
func (f *feature) versions(host string, m *forms.Machine) {
	call := f.a.NewCall()
	all := func() []versions.Status {
		if host == "" {
			return f.a.Snap.Get().Versions
		}
		return m.Get().Versions
	}
	more := func() []versions.Status { // m may have been read before an agent got one of them
		used := all()
		return slices.DeleteFunc(slices.Clone(m.Get().Available), func(v versions.Status) bool {
			return slices.ContainsFunc(used, func(u versions.Status) bool { return u.Harness == v.Harness })
		})
	}
	jobs := installs{f: f, host: host, m: m, of: map[string]*install{}}
	open := ui.NewSignal(false)
	ui.Show(func() bool { return len(all())+len(more()) > 0 }, func() {
		forms.Fact("Versions", func() {
			co := ui.CollapsibleBase(open)
			line := func() string {
				for _, v := range slices.Concat(all(), more()) {
					if j := jobs.get(v); v.Doing != "" || j.call.Busy.Get() {
						return v.Label + ": " + j.text(v)
					}
				}
				t, _ := versionsLine(all(), call.Busy.Get())
				return t
			}
			co.Trigger.Label("Versions on "+where(host)).Style(kit.Row, s.Gap(6), s.MaxWidth(s.Percent(100)), s.Radius(6), s.AlignSelf(s.Start), s.Hover(s.Underline(true))).Children(func() {
				ui.Text(line).Role(ui.RoleStatus).Style(kit.One, s.Dynamic(func() s.Attr {
					if _, bad := versionsLine(all(), call.Busy.Get()); bad {
						return s.TextColor(kit.Amber)
					}
					return s.Of()
				})).TooltipTruncated()
				ui.Icon(icon.ChevronDown).Style(kit.I12, s.NoShrink(true))
			})
			co.Panel(func(p ui.Element) {
				p.Style(kit.Wide, s.Align(s.Start), s.Gap(4), s.Padding(4, 0, 0, 0))
				f.versionList(host, m, all, call, &jobs)
				f.moreList(host, m, more, &jobs)
			})
			ui.Show(func() bool { return !open.Get() }, func() { kit.ErrorBox(call.Err.Get) })
		})
	})
}

func where(host string) string {
	if host == "" {
		return forms.Here()
	}
	return host
}

// versionsLine says how they all are in a line: what's wrong before what's waiting,
// and that before all being well.
func versionsLine(all []versions.Status, busy bool) (text string, bad bool) {
	var refused, waiting, unseen []versions.Status
	programs := len(all)
	for _, v := range all { // what's wrong with a plugin is said as its own
		if v.Plugin != nil {
			all = append(all[:len(all):len(all)], *v.Plugin)
		}
	}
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
	if programs == 0 {
		return "nothing in use yet", false
	}
	return kit.Plural(programs, "program") + ", up to date", false
}

func (f *feature) versionList(host string, m *forms.Machine, all func() []versions.Status, call *app.Call, jobs *installs) {
	ui.For(all, func(v versions.Status) string {
		return v.Harness + "\x00" + v.Version + v.Text() + strings.Join(v.Choices, " ") + strconv.FormatBool(v.Removable) + pluginKey(v)
	}, func(v versions.Status) {
		job := jobs.get(v)
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(6), s.Align(s.Start), s.Wrap(true)).Children(func() {
			if len(v.Choices) == 0 { // an agentyard that can't keep one
				ui.Text(v.Label + " " + harness.Plain(v.Version))
			} else {
				ui.Text(v.Label).Style(s.Width(110), s.Margin(7, 0, 0, 0))
				f.version(host, v, m, job)
			}
			ui.Dynamic(func() {
				text, look, top := job.text(v), kit.Muted, float32(0)
				if len(v.Choices) > 0 {
					top = 7 // beside the menu's text
				}
				switch {
				case call.Busy.Get() && v.State != versions.Checking:
					text = "checking"
				case v.State == versions.Refused:
					look = s.TextColor(kit.Amber)
				}
				t := ui.Text(text).Role(ui.RoleStatus).Style(look, kit.Grow, s.MinWidth(160), s.Margin(top, 0, 0, 0), s.MaxLines(4)).Selectable()
				if v.State == versions.Refused && v.Failed.Why != "" {
					kit.Tip(t, v.Failed.Why, "")
				}
			})
			if v.Removable {
				job.remove(v)
			}
			kit.ErrorBox(job.call.Err.Get)
		})
		f.plugin(host, v.Plugin, m, call, jobs)
	})
	ui.Show(func() bool { return len(all()) > 0 }, func() { f.checkNow(host, m, call) })
}

func pluginKey(v versions.Status) string {
	if v.Plugin == nil {
		return ""
	}
	return "\x00" + v.Plugin.Version + v.Plugin.Text() + strings.Join(v.Plugin.Choices, " ")
}

// plugin is the line below a coding agent that says which plugin agentyard
// runs it with. Its menu is there once there's something to choose.
func (f *feature) plugin(host string, p *versions.Status, m *forms.Machine, call *app.Call, jobs *installs) {
	if p == nil {
		return
	}
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(6), s.Align(s.Start), s.Wrap(true)).Children(func() {
		top := float32(0)
		if len(p.Choices) > 1 || p.Kept {
			top = 7 // beside the menu's text
			l := ui.Text("its plugin").Style(kit.Muted, s.Width(110), s.Margin(top, 0, 0, 0))
			kit.Tip(l, pluginTip, "")
			f.version(host, *p, m, jobs.get(*p))
		}
		ui.Dynamic(func() {
			text, look := p.Text(), kit.Muted
			if top == 0 {
				text = "its plugin: " + harness.Plain(p.Version) + ", " + text
			}
			switch {
			case call.Busy.Get() && p.State != versions.Checking:
				text = "checking its plugin"
			case p.State == versions.Refused:
				look = s.TextColor(kit.Amber)
			}
			tip := pluginTip
			if p.State == versions.Refused && p.Failed.Why != "" {
				tip = p.Failed.Why
			}
			kit.Tip(ui.Text(text).Role(ui.RoleStatus).Style(look, kit.Grow, s.MinWidth(160), s.Margin(top, 0, 0, 0), s.MaxLines(4)).Selectable(), tip, "")
		})
	})
}

const pluginTip = "The part of agentyard that starts this coding agent and talks with it. It's kept up to date like the agent itself: a newer one is tried here first, and agents get it at their next start."

func (f *feature) checkNow(host string, m *forms.Machine, call *app.Call) {
	b := kit.BusyButton(kit.Outline, kit.XS, icon.Update, "Check now", call.Busy, func() {
		call.Run(func() error { _, err := f.a.Core.CheckVersions(host); return err }, func() { m.Reload() })
	})
	b.Label("Look for newer versions on " + where(host))
	kit.Tip(b, "Newer ones are tried on that machine first. Agents get them at their next start or restart.", "")
	kit.ErrorBox(call.Err.Get)
}

// moreList is what else the machine can have.
func (f *feature) moreList(host string, m *forms.Machine, more func() []versions.Status, jobs *installs) {
	ui.Show(func() bool { return len(more()) > 0 }, func() {
		ui.Text("Not used by an agent here").Style(kit.Small, s.Margin(8, 0, 0, 0))
	})
	ui.For(more, func(v versions.Status) string {
		return v.Harness + "\x00" + v.Version + v.Text() + strings.Join(v.Choices, " ")
	}, func(v versions.Status) {
		job := jobs.get(v)
		ours := v.State == versions.Idle && !v.Removable // setup's: it's there already
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(6), s.Align(s.Start), s.Wrap(true)).Children(func() {
			ui.Text(v.Label).Style(s.Width(110), s.Margin(7, 0, 0, 0))
			if ours {
				f.version(host, v, m, job)
			} else {
				ui.Column().Style(s.Width(230)).Children(func() {
					kit.Select(job.pick, v.Label+"'s version on "+where(host), func() []kit.Option {
						out := []kit.Option{{Label: "Newest that works"}}
						for _, c := range v.Choices {
							out = append(out, kit.Option{Value: c, Label: "Stay on " + harness.Plain(c)})
						}
						return out
					})
				})
			}
			ui.Text(func() string { return job.text(v) }).Role(ui.RoleStatus).Style(kit.Muted, kit.Grow, s.MinWidth(120), s.Margin(7, 0, 0, 0), s.MaxLines(4)).Selectable()
			if v.State == versions.Absent || v.Removable {
				do, tip := "Install", "Downloads and checks it now, so it's here when it's first needed, and keeps it up to date. What goes inside a sandbox is still made at that agent's first start."
				if v.Removable {
					do, tip = "Keep ready", "Keeps it up to date though no agent uses it, so the next one starts sooner."
				}
				kit.Tip(kit.BusyButton(kit.Outline, kit.XS, icon.ArrowDown, do, job.call.Busy, func() { job.install(v, job.pick.Peek(), nil) }).
					Label(do+" "+v.Label+" on "+where(host)).Style(s.Margin(5, 0, 0, 0)), tip, "")
			}
			if v.Removable {
				job.remove(v)
			}
			kit.ErrorBox(job.call.Err.Get)
		})
	})
}

// installs are the installs and removals asked for here, kept while the
// list's rows come and go.
type installs struct {
	f    *feature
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
	b := kit.IconButton(kit.XS, icon.Trash2, "Remove "+v.Label+" from "+where(j.in.host), "", func() {
		j.line.Set("removing")
		j.call.Run(func() error { return j.in.f.a.Core.RemoveVersion(j.in.host, v.Harness) }, j.in.m.Reload)
	})
	b.Disabled(j.call.Busy).Style(s.Margin(5, 0, 0, 0))
}

// version is the menu of the versions that agents can use. One that no agent
// uses yet is installed when it's chosen.
func (f *feature) version(host string, v versions.Status, m *forms.Machine, job *install) {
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
			err := f.a.Core.UseVersion(host, v.Harness, to)
			if err != nil {
				f.a.Post(func() { pick.Set(now()) })
			}
			return err
		}, func() { m.Reload() })
	})
	ui.Column().Style(s.Width(230), s.Gap(4)).Children(func() {
		kit.Select(pick, v.Label+"'s version on "+where(host), func() []kit.Option {
			out := []kit.Option{{Label: "Newest that works", Detail: harness.Plain(v.Version)}}
			if v.Kept {
				out[0].Detail = "each new one is tried here first"
			}
			for _, c := range v.Choices {
				o := kit.Option{Value: c, Label: "Stay on " + harness.Plain(c)}
				if c == v.Version && !v.Kept {
					o.Detail = "the one in use now"
				}
				out = append(out, o)
			}
			return out
		})
		kit.ErrorBox(call.Err.Get)
	})
}
