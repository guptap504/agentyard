package machines

import (
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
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
	// Asked before it was linked, as right after adding it: once it is, it's
	// asked again by itself.
	ui.Watch(func() bool { l, ok := f.link(m.Host()); return ok && l.Up }, func(up, _ bool) {
		if up && open.Peek() && m.Err() != "" {
			m.Reload()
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
		ui.Dynamic(func() { f.space(m.Get()) })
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

// space says where on the machine this computer's agentyard is, and under it,
// in small print, the folders of other computers there: one of them can be the
// user's own.
func (f *feature) space(v core.Machine) {
	h, ok := f.hostNamed(v.Host)
	if v.Host == "" || !ok {
		return
	}
	ui.Column().Style(kit.Wide, s.Gap(4)).Children(func() {
		if v.Space == "" {
			ui.Text("It uses " + v.Host + "'s own agentyard, in ~/.agentyard: its agents are the same there and here.").Style(kit.Small)
			return
		}
		t := "Everything of yours there is in " + v.Space + ", which removing the machine deletes."
		if v.Owner {
			t += " Its owner's own agentyard is left alone."
		}
		ui.Text(t).Style(kit.Small).Selectable()
		if len(h.Agents) > 0 {
			return // they are in the folder it has
		}
		for _, o := range v.Others {
			if o.Linked {
				continue
			}
			who := strings.Join(o.Names, " and ")
			ui.Row().Style(kit.Row, kit.Wide, s.Wrap(true), s.Gap(4)).Children(func() {
				ui.Text("Also there: the folder of " + who + ", last used " + used(o.Used, time.Now()) + ".").Style(kit.Small)
				ui.ButtonBase().Label("Use the folder of "+who+" instead").Style(s.FontSize(12), kit.Muted, s.Underline(true), s.Radius(4), s.Hover(s.TextColor(s.Palette.Text))).OnClick(func() { f.use(h, o, who) }).
					Children(func() { ui.Text("Use this one instead…") })
			})
		}
	})
}

// use has this computer use another's folder on a machine, once the user said
// that the other computer is theirs.
func (f *feature) use(h core.Host, o core.OtherSpace, who string) {
	f.a.Confirm(app.Confirm{Title: "Use the folder of " + who + "?", Action: "It's mine: use it",
		Body: "This is the space of " + who + ". Use it only if that's your own other computer: its agents and settings on " + h.Name + " are then the same on both. The empty folder this computer made there is deleted.",
		Run: func() {
			f.a.HostSheet.Set("")
			f.a.AddMachine.Set(&app.AddMachine{Name: h.Name, Target: h.Target, SSHArgs: h.SSHArgs, Update: true, Space: o.ID})
		}})
}

func (f *feature) hostNamed(name string) (core.Host, bool) {
	for _, h := range f.hosts.Value.Get() {
		if h.Name == name {
			return h, true
		}
	}
	return core.Host{}, false
}

// used is when a folder was last used, by the day.
func used(t, now time.Time) string {
	y, m, d := now.Local().Date()
	switch days := int(time.Date(y, m, d, 23, 59, 59, 0, time.Local).Sub(t.Local()).Hours() / 24); {
	case t.IsZero():
		return "at a time it doesn't say"
	case days <= 0:
		return "today"
	case days == 1:
		return "yesterday"
	case days < 300:
		return "on " + t.Local().Format("January 2")
	}
	return "on " + t.Local().Format("January 2, 2006")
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

// logins are the machine's own, by harness, and whether agents there use this
// computer's for the harnesses it has none of its own of.
func (f *feature) logins(m *forms.Machine) {
	a, host := f.a, ui.Untrack(m.Host)
	choice, call := ui.NewSignal(""), a.NewCall()
	now := func() string {
		switch by, _ := lentBy(m.Get()); {
		case m.Get().Forwards:
			return "forward"
		case f.there[host], m.Get().Space != "", by != "":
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
		if !on && was != "forward" { // there's nothing to turn off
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
		by, ours := lentBy(v)
		if by == "" {
			return
		}
		kit.Note(kit.Info, icon.Send, "Agents there use "+by+"'s logins", "They stay with "+by+" until you switch, so that another computer that connects never changes whose account they use.", func() {
			if ours && v.Forwards {
				kit.Button(kit.Outline, kit.SM, nil, "Use this computer's instead", func() {
					call.Run(func() error { return a.Core.UseLogins(host) }, func() { m.Reload() })
				}).Label("Use this computer's logins on " + host).Disabled(call.Busy.Get)
			}
		})
	})
	ui.Dynamic(func() {
		v := m.Get()
		self := or(v.ForwardFrom, forms.Here())
		if v.Host == "" || v.Space == "" && !v.Forwards && !slices.ContainsFunc(v.Logins, func(l core.Login) bool { return !l.Here && l.CanForward }) {
			return
		}
		ui.Show(func() bool { return choice.Get() == "" }, func() {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(6), s.FontSize(14), s.FontWeight(s.Medium), s.TextColor(kit.Amber)).Children(func() {
				ui.Icon(icon.AlertTriangle).Style(kit.I16)
				ui.Text(host + " has no login of its own for some of these. How should its agents sign in?").Style(kit.Grow)
			})
		})
		if by, _ := lentBy(v); by != "" {
			ui.RadioGroup(func() {
				forms.RadioCard(choice, "forward", icon.Send, "Lend "+self+"'s logins too",
					"Agents there use them once you switch, if "+by+" stops lending its own, or where "+by+" has none. "+host+" keeps a copy of the access token or key while an agent there uses it. Never a refresh token.", call.Busy.Get)
				forms.RadioCard(choice, "there", icon.Login, "Don't lend them",
					"Nothing leaves "+self+".", call.Busy.Get)
			}).Label("Whether "+self+" lends its logins").Style(kit.Wide, s.Gap(8))
			return
		}
		if v.Space != "" {
			ui.RadioGroup(func() {
				forms.RadioCard(choice, "forward", icon.Send, "Use "+self+"'s logins",
					"Agents there use "+self+"'s, with nothing to sign in to. "+host+" keeps a copy of the access token or key while an agent there uses it, and anyone who can use that account, or has root there, could read it. Never a refresh token.", call.Busy.Get)
				forms.RadioCard(choice, "there", icon.Login, "Don't",
					"Nothing leaves "+self+". Each agent there signs in once in its own window. The login that's on the machine belongs to its owner: an agent uses it only if you choose that in its settings.", call.Busy.Get)
			}).Label("How agents there log in").Style(kit.Wide, s.Gap(8))
			return
		}
		ui.RadioGroup(func() {
			forms.RadioCard(choice, "forward", icon.Send, "Use "+self+"'s logins",
				"Where "+host+" has none of its own, agents there use "+self+"'s, with nothing to sign in to. "+host+" keeps a copy of the access token or key while an agent there uses it, and anyone with root there could read it. Never a refresh token.", call.Busy.Get)
			forms.RadioCard(choice, "there", icon.Login, "Log in on that machine",
				"Nothing leaves "+self+". Sign in there once for each harness, or in an agent's window.", call.Busy.Get)
		}).Label("How agents there log in").Style(kit.Wide, s.Gap(8))
	})
	kit.ErrorBox(func() string { return call.Err.Get() })
}

// lentBy is the other computer whose logins agents on a machine use, and
// whether this one has any of those to use instead.
func lentBy(v core.Machine) (by string, ours bool) {
	for _, l := range v.Logins {
		if l.LentBy != "" {
			by, ours = l.LentBy, ours || l.CanForward
		}
	}
	return by, ours
}
