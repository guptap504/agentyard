package forms

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// NewComputer is what the app shows before there are agents: how far setting
// this computer up is, what contains the agents here and what would do it
// better, which logins they can reuse, and how to begin. m is this computer,
// read and followed by the caller.
func NewComputer(a *app.App, m *Machine) {
	// The daemon's first start sets the computer up: then it has more.
	ui.Watch(func() bool { return a.Snap.Get().Daemon != nil }, func(on, was bool) {
		if on && !was {
			m.Reload()
		}
	})
	ui.Column().Style(kit.Wide, s.Gap(16)).Children(func() {
		ui.Column().Style(kit.Wide, s.Align(s.Center), s.Gap(8), s.Padding(16, 0), s.TextAlign(s.Center)).Children(func() {
			kit.Art("yard", 128)
			ui.Text("Give agentyard a project's folder and it gets an agent of its own: it works there, isolated from the rest of your files where this computer can do that, and can ask the other agents for help.").Style(s.FontSize(14), kit.Muted, s.TextAlign(s.Center))
			ui.Row().Style(kit.Row, s.Wrap(true), s.Justify(s.Center), s.Gap(8), s.Padding(4, 0)).Children(func() {
				kit.Button(kit.Default, kit.MD, icon.AddProject, "Choose a folder…", func() { a.AddProject.Set(&app.AddProject{Pick: true}) })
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
				kit.Button(kit.Outline, kit.MD, icon.AddMachine, "Use another machine…", func() { a.AddMachine.Set(&app.AddMachine{}) })
				kit.Button(kit.Outline, kit.MD, icon.FolderOpen, "Import settings…", a.PickBackup).Tooltip("From a backup that Settings made, on this computer or another")
			})
		})
		ui.Dynamic(func() {
			switch v := a.Snap.Get(); {
			case v.DaemonStarting:
				ui.Column().Style(box, s.Gap(8), s.Padding(12)).Children(func() {
					ui.Text("Setting "+Here()+" up").Role(ui.RoleStatus).Style(s.FontSize(14), s.FontWeight(s.Medium))
					ui.Dynamic(func() {
						if l := SetupSteps(a); len(l) > 0 {
							l.Show(true)
						} else {
							ui.Text(cmpOr(Upper(v.DaemonSetup), "Starting the daemon…")).Style(kit.Small)
						}
					})
					ui.Text("The first start downloads what runs the agents. You can add a project meanwhile.").Style(kit.Small)
				})
			case v.DaemonStartError != "":
				kit.ErrorBox(func() string { return "agentyard's daemon didn't start: " + v.DaemonStartError })
				kit.BusyButton(kit.Outline, kit.SM, icon.RefreshCw, "Set up again", a.Setup.Busy, a.CheckAgain)
			}
		})
		m.Stale()
		ui.Show(m.Loaded, func() {
			Containment(a, m)
			ui.Dynamic(func() {
				v := m.Get()
				if len(v.Logins) == 0 {
					return
				}
				ui.Column().Style(kit.Wide, s.Gap(8)).Children(func() {
					ui.Text("Logins agents here can reuse").Style(s.FontSize(14), s.FontWeight(s.Medium))
					Logins(a, m, v)
					ui.Text("Nothing is copied out of them. An agent can also use an API key, or log in once in its own window.").Style(kit.Small)
				})
			})
		}, func() {
			ui.Show(func() bool { return m.Err() != "" }, func() {
				kit.ErrorBox(func() string { return "What " + Here() + " offers couldn't be read: " + m.Err() })
			}, func() { loading(m) })
		})
	})
}

// Logins says for each harness whether the machine, m as v, has a login to
// reuse, and signs in there to one that has none.
func Logins(a *app.App, at *Machine, m core.Machine) {
	ui.Column().Role(ui.RoleList).Label("Logins").Style(kit.Wide, s.Gap(6)).Children(func() {
		for _, l := range m.Logins {
			ic, colour, text := LoginState(l)
			row := ui.Row().Role(ui.RoleListItem).Style(kit.Wide)
			row.Children(func() {
				ui.Row().Style(kit.Row, kit.Grow, s.MinWidth(0)).Children(func() { line(ic, colour, HarnessName(m, l.Harness)+": "+text) })
				SignIn(a, at, m, l)
			})
			if tip := LoginTip(l); tip != "" {
				kit.Tip(row, tip, "")
			}
		}
	})
}

// LoginState is how a machine's login is, with its icon.
func LoginState(l core.Login) (ic *ui.SVG, colour s.Color, text string) {
	switch {
	case l.Here:
		return icon.CheckCircle2, kit.Green, cmpOr(l.Detail, "a login agents reuse")
	case !l.Known:
		return icon.CircleHelp, s.Palette.TextMuted, cmpOr(l.Detail, "not known")
	case l.Forwarding:
		return icon.Send, kit.Sky, cmpOr(l.Detail, "uses "+l.ForwardFrom+"'s login")
	case len(l.Optional) > 0:
		return icon.MinusCircle, s.Palette.TextMuted, "no login yet; its free models work without one"
	}
	return icon.MinusCircle, s.Palette.TextMuted, "no login yet"
}

// LoginTip is where a login that isn't there was looked for, "" nothing.
func LoginTip(l core.Login) string {
	if l.Here {
		return ""
	}
	return strings.TrimSpace(l.Detail + "\n" + l.More)
}

// SignIn is the button that signs in where a machine has no login, of m, what
// at offers now. Nothing where there is one, or another is used.
func SignIn(a *app.App, at *Machine, m core.Machine, l core.Login) {
	if on := signInAt(m); l.Known && !l.Here && !l.Forwarding && (on == m.Host || !l.CanForward) {
		kit.Button(kit.Ghost, kit.XS, icon.Login, "Sign in…", func() { a.SignInTo(l.Harness, on, at.Reload) }).Label("Sign in to " + HarnessName(m, l.Harness))
	}
}

// Containment says what contains agents on a machine by default, plainly
// when nothing does, and how to get something stronger.
func Containment(a *app.App, m *Machine) {
	ui.Dynamic(func() {
		v := m.Get()
		if v.Chose == "none" {
			kit.Note(kit.Warn, icon.Unisolated, "Agents on "+Where(v.Host)+" run with no isolation",
				"You chose that as its default. An agent runs as you: it can read and change everything your account can.")
		} else if v.Default == "none" {
			kit.Note(kit.Warn, icon.Unisolated, "Agents on "+Where(v.Host)+" run with no isolation",
				"Nothing here can contain them yet, so an agent runs as you: it can read and change everything your account can.")
		} else if v.Default != "" {
			kit.Note(kit.Good, IsolationIcon(v.Default), "Agents on "+Where(v.Host)+" run in isolation: "+IsolationName(v, v.Default),
				"Each sees its own project folder and reaches only the hosts you allow. Any one of them can be set otherwise.")
		}
		if why := Missing(v); why != "" {
			kit.Note(kit.Warn, icon.TriangleAlert, IsolationName(v, "vm")+" isn't usable on "+Where(v.Host), Upper(why)+".", func() {
				if v.Host == "" {
					ui.Text("Setting " + Here() + " up again downloads what's missing and checks it. It restarts the daemon; running agents keep going.")
					CheckAgain(a)
				} else {
					ui.Text("On " + v.Host + ", this sets it up again:")
					kit.CodeBox(SetupCommand(v))
				}
			})
		}
	})
	AdminSteps(a, m, true)
}

// Missing is why a machine has no microVMs when no administrator's step
// would give them: a download that failed, a processor it isn't built for.
func Missing(m core.Machine) string {
	for _, b := range m.Sandboxes {
		if b.ID == "vm" && !b.Available && b.Upgrade == nil {
			return cmpOr(strings.TrimSuffix(b.Why, "."), "it isn't installed")
		}
	}
	return ""
}
