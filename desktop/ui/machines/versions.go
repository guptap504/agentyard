package machines

import (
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
// follow the newest. Nothing for a machine without agents, or whose
// agentyard is too old to say.
func (f *feature) versions(host string, m *forms.Machine) {
	call := f.a.NewCall()
	all := func() []versions.Status {
		if host == "" {
			return f.a.Snap.Get().Versions
		}
		return m.Get().Versions
	}
	open := ui.NewSignal(false)
	ui.Show(func() bool { return len(all()) > 0 }, func() {
		forms.Fact("Versions", func() {
			co := ui.CollapsibleBase(open)
			line := func() string { t, _ := versionsLine(all(), call.Busy.Get()); return t }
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
				f.versionList(host, m, all, call)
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
	return kit.Plural(len(all), "program") + ", up to date", false
}

func (f *feature) versionList(host string, m *forms.Machine, all func() []versions.Status, call *app.Call) {
	ui.For(all, func(v versions.Status) string {
		return v.Harness + "\x00" + v.Version + v.Text() + strings.Join(v.Choices, " ")
	}, func(v versions.Status) {
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(6), s.Align(s.Start), s.Wrap(true)).Children(func() {
			if len(v.Choices) == 0 { // an agentyard that can't keep one
				ui.Text(v.Label + " " + harness.Plain(v.Version))
			} else {
				ui.Text(v.Label).Style(s.Width(110), s.Margin(7, 0, 0, 0))
				f.version(host, v, m)
			}
			ui.Dynamic(func() {
				text, look, top := v.Text(), kit.Muted, float32(0)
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
		})
	})
	b := kit.BusyButton(kit.Outline, kit.XS, icon.Update, "Check now", call.Busy, func() {
		call.Run(func() error { _, err := f.a.Core.CheckVersions(host); return err }, func() { m.Reload() })
	})
	b.Label("Look for newer versions on " + where(host))
	kit.Tip(b, "Newer ones are tried on that machine first. Agents get them at their next start or restart.", "")
	kit.ErrorBox(call.Err.Get)
}

// version is the menu of the versions that agents can use.
func (f *feature) version(host string, v versions.Status, m *forms.Machine) {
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
					o.Detail = "the one agents use now"
				}
				out = append(out, o)
			}
			return out
		})
		kit.ErrorBox(call.Err.Get)
	})
}
