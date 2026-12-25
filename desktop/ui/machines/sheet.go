package machines

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// sheet is one linked machine: what its agents can run in, and how they log
// in.
func (f *feature) sheet() {
	a, open, m := f.a, ui.NewSignal(false), forms.NewMachine(f.a)
	ui.Watch(a.HostSheet.Get, func(host, _ string) {
		if host != "" {
			m.At(host)
		}
		open.Set(host != "")
	})
	ui.Watch(open.Get, func(on, was bool) {
		if was && !on {
			a.HostSheet.Set("")
		}
	})
	name := func() string { return m.Host() }
	kit.Dialog{Title: "Machine", Icon: icon.Machine, Width: 560, TitleOf: func() string {
		if p := m.Get().Platform; p != "" {
			return name() + " · " + p
		}
		return name()
	}, DescriptionOf: func() string {
		return "What agents on " + name() + " get. Its own mesh.yaml sets each agent there; this is the machine's side."
	}, Body: func() {
		ui.Show(m.Loaded, func() { f.machine(m) }, func() {
			ui.Show(func() bool { return m.Err() != "" }, func() {
				ui.Dynamic(func() {
					l, ok := f.link(name())
					if ok && !l.Up {
						kit.Note(kit.Warn, icon.TriangleAlert, name()+" isn't linked", "What it offers is read from it, once it's linked. Machines says why it isn't.")
					}
					trouble(m.Err(), name(), name(), nil)
				})
				kit.Button(kit.Outline, kit.SM, icon.RefreshCw, "Ask again", m.Reload).Style(s.AlignSelf(s.Start))
			}, func() {
				ui.Row().Style(kit.Row, s.Gap(8), kit.Small).Children(func() {
					kit.Spinner(16)
					ui.Text(func() string { return "Asking " + name() + "…" })
				})
			})
		})
	}}.Sheet(open)
}

// machine is another machine's isolation and login: the sheet's content, and
// the end of adding one.
func (f *feature) machine(m *forms.Machine) {
	ui.Column().Style(kit.Wide, s.Gap(24)).Children(func() {
		m.Stale()
		kit.Section(icon.Isolation, "Isolation", "What an agent there can run in, the strongest first. Each agent's settings choose one; Automatic takes the best there is.", func() {
			ui.Dynamic(func() {
				v := m.Get()
				ui.Column().Role(ui.RoleList).Label("Isolation").Style(kit.Wide, s.Gap(6)).Children(func() {
					for _, b := range v.Sandboxes {
						sandbox(b, v.Default == b.ID)
					}
				})
			})
			forms.AdminSteps(f.a, m, false)
		})
		kit.Section(icon.Credentials, "Logins", "How agents there sign in, whatever their isolation.", func() { f.logins(m) })
	})
}

func sandbox(b core.Sandbox, best bool) {
	ui.Row().Role(ui.RoleListItem).Style(kit.Wide, s.Align(s.Start), s.Gap(8), s.Padding(8, 12), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(10)).Children(func() {
		mark := s.Of(kit.I16, s.Margin(2, 0, 0, 0))
		if b.Available {
			ui.Icon(icon.CheckCircle2).Style(mark, s.TextColor(kit.Green))
		} else {
			ui.Icon(icon.CircleHelp).Style(mark, kit.Muted)
		}
		ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
			ui.Row().Style(kit.Row, s.Gap(6)).Children(func() {
				ui.Text(b.Label).Style(s.FontSize(14), s.FontWeight(s.Medium))
				if best {
					kit.Badge(kit.Neutral, "its default")
				}
			})
			text := forms.Upper(b.Detail)
			if !b.Available {
				text = "Unavailable: " + or(b.Why, "not on this machine") + "."
				if b.Upgrade != nil {
					text += " One administrator's command makes it available: see below."
				}
			}
			ui.Text(text).Style(kit.Small).Selectable()
			if b.Available && b.Warning != "" {
				ui.Text(b.Warning).Style(s.FontSize(12), s.TextColor(kit.Amber)).Selectable()
			}
		})
	})
}

// logins are the machine's own, by harness, and whether this computer
// forwards short-lived tokens there instead. That's the default harness's
// login, the one that can be forwarded.
func (f *feature) logins(m *forms.Machine) {
	a, host := f.a, ui.Untrack(m.Host)
	choice, call := ui.NewSignal(""), a.NewCall()
	now := func() string {
		l := forms.LoginOf(m.Get(), "")
		switch {
		case l != nil && l.Forwarding:
			return "forward"
		case f.there[host]:
			return "there"
		}
		return ""
	}
	ui.Watch(now, func(v, _ string) { choice.Set(v) })
	ui.Watch(choice.Get, func(v, _ string) {
		was := ui.Untrack(now)
		if v == was || v == "" {
			return
		}
		on := v == "forward"
		if !on && was != "forward" {
			f.there[host] = true
			return
		}
		call.Run(func() error { return a.Core.ForwardLogin(host, on) }, func() {
			f.there[host] = !on
			f.hosts.Reload()
			m.Reload()
		})
	})
	ui.Watch(call.Err.Get, func(e, _ string) {
		if e != "" {
			choice.Set(ui.Untrack(now))
		}
	})
	ui.Dynamic(func() { forms.Logins(a, m, m.Get()) })
	ui.Dynamic(func() {
		v := m.Get()
		l := forms.LoginOf(v, "")
		if l == nil || l.Here || !l.CanForward && !l.Forwarding {
			return
		}
		name, self := forms.HarnessName(v, ""), or(l.ForwardFrom, forms.Here())
		ui.Show(func() bool { return choice.Get() == "" }, func() {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(6), s.FontSize(14), s.FontWeight(s.Medium), s.TextColor(kit.Amber)).Children(func() {
				ui.Icon(icon.AlertTriangle).Style(kit.I16)
				ui.Text(host + " has no " + name + " login of its own. How should its agents sign in?").Style(kit.Grow)
			})
		})
		ui.RadioGroup(func() {
			forms.RadioCard(choice, "forward", icon.Send, "Short-lived tokens from "+self,
				"While "+self+" is linked to "+host+", agents there get the access token of "+self+"'s "+name+" login, isolated or not: never the refresh token, and it expires within hours. The agent holds only a stand-in; agentyard's proxy there swaps the token in. Anyone with root on "+host+" could read it while it lasts.", call.Busy.Get)
			forms.RadioCard(choice, "there", icon.Login, "Log in on that machine",
				"Nothing leaves "+self+". Each agent there shows "+name+"'s own login the first time; log in once in its window.", call.Busy.Get)
		}).Label("How agents there log in").Style(kit.Wide, s.Gap(8))
	})
	kit.ErrorBox(func() string { return call.Err.Get() })
}
