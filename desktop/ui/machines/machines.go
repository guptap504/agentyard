// Package machines is the Machines view: this computer and the ones linked
// over ssh.
//
//   - The view (this file) has a card for each: whether it's linked, what's
//     wrong and what to do about it, what it offers its agents, its agentyard.
//   - Setting a machine up, and updating one, is a job (job.go): it belongs to
//     the feature, not to its dialog, so closing that leaves it running.
//   - Setting up is as the user there: never root. What needs an administrator
//     is a command to copy.
//   - macOS's permissions for agents with no isolation are in mac.go. The guide
//     starts only on the user's click.
package machines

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
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
)

type feature struct {
	a     *app.App
	hosts *app.Load[[]core.Host]
	jobs  *ui.Signal[[]*job]
	add   *adding
	gone  *removals
	there map[string]bool // machines whose agents log in there: the user's answer
}

// New is the feature.
func New(a *app.App) app.Feature {
	f := &feature{a: a, hosts: app.NewLoad(a, a.Core.Hosts), jobs: ui.NewSignalFunc([]*job(nil), nil), there: map[string]bool{}}
	f.add, f.gone = newAdding(f), newRemovals(f)
	return app.Feature{
		Name:    "machines",
		Screens: map[app.Kind]app.Screen{app.Machines: {Title: "Machines", Header: f.header, Body: f.view}},
		Overlay: func() { f.add.dialog(); f.gone.dialog(); f.sheet() },
		Problems: func() (out []app.Note) {
			show := func() { a.Show(app.View{Kind: app.Machines}) }
			for _, l := range a.Snap.Get().Links {
				switch {
				case !l.Up && l.Dials:
					out = append(out, app.Note{ID: "link:" + l.Host, Icon: icon.Machine, Title: l.Host + " isn't linked", Detail: kit.Calm(l.LastError), At: l.Since, Action: "Machines", Run: show})
				case l.Up && l.Outdated:
					out = append(out, app.Note{ID: "build:" + l.Host, Icon: icon.Machine, Title: l.Host + " runs another agentyard than this app", Detail: "Machines updates it.", Action: "Machines", Run: show})
				}
			}
			return out
		},
		Start: func() {
			app.On(a, func(e core.HostProgress) {
				for _, j := range f.jobs.Peek() {
					if j.name == e.Host && j.state.Peek() == running {
						j.steps.Set(j.steps.Peek().With(e.Event))
					}
				}
				for _, r := range f.gone.all.Peek() {
					if r.name == e.Host && r.state.Peek() == removing {
						r.steps.Set(r.steps.Peek().With(e.Event))
					}
				}
			})
		},
		Commands: func() []app.Command {
			return []app.Command{{ID: "add-machine", Group: "agentyard", Title: "Add a machine…", Words: "host ssh remote", Icon: icon.AddMachine, Run: f.open}}
		},
	}
}

func (f *feature) open() { f.a.AddMachine.Set(&app.AddMachine{}) }

func (f *feature) header() {
	ui.Text("Machines").Role(ui.RoleHeading).Style(kit.One, s.FontSize(14), s.FontWeight(s.Semibold), s.NoShrink(true))
	ui.Text("where agents run: this computer, and others over ssh").Style(kit.One, kit.Grow, kit.Small)
}

func (f *feature) view() {
	// One was added, removed, or linked in: the list may differ.
	ui.Watch(func() string {
		var names []string
		for _, l := range f.a.Snap.Get().Links {
			names = append(names, l.Host)
		}
		return strings.Join(names, ",")
	}, func(string, string) { f.hosts.Reload() })
	kit.Page(func() {
		ui.Column().Style(kit.Wide, s.Align(s.Center), s.Padding(24)).Children(func() {
			ui.Column().Style(kit.Wide, s.MaxWidth(768), s.Gap(12)).Children(func() {
				kit.ErrorBox(func() string {
					if e := f.hosts.Err.Get(); e != "" {
						return "The list of machines couldn't be read: " + e
					}
					return ""
				})
				ui.For(f.jobs, func(j *job) *job { return j }, f.jobCard)
				f.here()
				ui.For(f.hosts.Value, func(h core.Host) string {
					return h.Name + "\x00" + h.Target + "\x00" + strconv.FormatBool(h.ForwardLogin) + strings.Join(h.Agents, ",")
				}, f.host)
				ui.Show(func() bool { return f.hosts.Ready.Get() && len(f.hosts.Value.Get()) == 0 }, func() {
					kit.Empty("machines", "No other machines yet",
						"Add a dev box, a cloud VM or a server you can ssh to. agentyard sets it up as your user there, with no root, and agents on either machine can then work with each other. Add a machine… is in the menu at the top right.")
				})
			})
		})
	})
}

// card is a machine: its name, how it's doing, and what fn makes.
func card(ic *ui.SVG, title string, sub func() string, state func() (s.Color, string), fn func()) {
	kit.Card(func() {
		ui.Column().Role(ui.RoleGroup).Label(title).Style(kit.Wide, s.Gap(12)).Children(func() {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(10)).Children(func() {
				ui.Icon(ic).Style(kit.I16, kit.Muted)
				ui.Column().Style(kit.Grow).Children(func() {
					ui.Text(title).Role(ui.RoleHeading).Style(s.FontSize(14), s.FontWeight(s.Medium))
					ui.Show(func() bool { return sub() != "" }, func() { ui.Text(sub).Style(kit.One, kit.Mono, kit.Small) })
				})
				ui.Dynamic(func() {
					colour, text := state()
					kit.Dot(8, colour)
					ui.Text(text).Role(ui.RoleStatus).Style(kit.Small, s.NoShrink(true))
				})
			})
			fn()
		})
	})
}

func (f *feature) here() {
	m := forms.NewMachine(f.a)
	forms.Now(func() { m.At("") })
	m.Follow()
	card(icon.ThisComputer, "This computer", func() string {
		for _, l := range f.a.Snap.Get().Links {
			if l.Self != "" {
				return "known to others as " + l.Self
			}
		}
		return ""
	}, func() (s.Color, string) {
		switch v := f.a.Snap.Get(); {
		case v.Daemon != nil:
			return kit.Green, "daemon running"
		case v.DaemonStarting:
			return kit.Amber, "starting the daemon"
		case v.DaemonStartError != "":
			return kit.Red, "the daemon didn't start"
		}
		return s.Palette.TextMuted, "the daemon isn't running"
	}, func() {
		kit.ErrorBox(func() string { return f.a.Snap.Get().DaemonStartError })
		forms.Facts(96, func() {
			f.offers(m, func() string { return f.a.Core.Info().Version })
			f.versions("", m)
			forms.Fact("Agents", func() {
				ui.Text(func() string {
					n := map[string]int{}
					for _, x := range f.a.Snap.Get().Agents {
						if app.Host(x.Card) == "" {
							n[string(x.Kind)]++
						}
					}
					var out []string
					for _, k := range []string{app.KindProject, app.KindScratch, app.KindLead} {
						if n[k] > 0 {
							what := k
							if k == app.KindScratch {
								what = "scratch agent"
							}
							out = append(out, kit.Plural(n[k], what))
						}
					}
					if len(out) == 0 {
						return "none yet"
					}
					return strings.Join(out, ", ")
				})
			})
			f.mac()
		})
		m.Stale()
		f.setup(m)
	})
}

// offers are the facts a machine gives of itself.
func (f *feature) offers(m *forms.Machine, version func() string) {
	forms.Fact("Platform", func() { ui.Text(func() string { return or(m.Get().Platform, "…") }) })
	forms.Fact("Isolation", func() {
		ui.Dynamic(func() {
			v := m.Get()
			switch {
			case m.Loaded() && v.Default == "none":
				ui.Text("None: agents run as you, unless one is set otherwise").Style(s.TextColor(kit.Amber))
			case m.Loaded():
				ui.Text(forms.IsolationName(v, v.Default))
			case m.Err() != "":
				ui.Text("couldn't be read: "+m.Err()).Style(kit.Wide, s.TextColor(kit.Red)).Selectable()
			default:
				ui.Text("…")
			}
		})
	})
	forms.Fact("agentyard", func() { ui.Text(func() string { return or(version(), "…") }).Style(kit.Mono, s.FontSize(12)) })
}

// setup is what would isolate the machine's agents better, under one line
// until it's opened; when it has no isolation at all it's open.
func (f *feature) setup(m *forms.Machine) {
	line := func() string {
		if !m.Loaded() {
			return ""
		}
		v := m.Get()
		if all := forms.Upgrades(v, false); len(all) > 0 {
			t := all[0].Label + " needs one administrator's step"
			if n := len(all) - 1; n > 0 {
				t += " (or " + kit.Plural(n, "other choice") + ")"
			}
			return t
		}
		if why := forms.Missing(v); why != "" {
			return forms.IsolationName(v, "vm") + " isn't usable: " + why
		}
		return ""
	}
	open := ui.NewSignal(false)
	ui.Watch(func() bool { return m.Loaded() && m.Get().Default == "none" }, func(on, _ bool) {
		if on {
			open.Set(true)
		}
	})
	ui.DynamicOn(line, func(t string) {
		if t == "" {
			if ui.Untrack(m.Host) == "" {
				forms.CheckAgainStatus(f.a)
			}
			return
		}
		co := ui.CollapsibleBase(open)
		co.Trigger.Label(t).Style(kit.Row, s.Gap(6), s.FontSize(14), s.TextColor(kit.Amber), s.Radius(6), s.AlignSelf(s.Start), s.Hover(s.Underline(true))).Children(func() {
			ui.Icon(icon.TriangleAlert).Style(kit.I14)
			ui.Text(t)
			ui.Icon(icon.ChevronDown).Style(kit.I12)
		})
		co.Panel(func(p ui.Element) {
			p.Style(kit.Wide, s.Gap(8))
			ui.Dynamic(func() {
				if forms.Missing(m.Get()) != "" {
					forms.Containment(f.a, m)
				} else {
					forms.AdminSteps(f.a, m, false)
				}
			})
		})
	})
}

func (f *feature) link(host string) (l control.LinkInfo, ok bool) {
	for _, l := range f.a.Snap.Get().Links {
		if l.Host == host {
			return l, true
		}
	}
	return l, false
}

func (f *feature) host(h core.Host) {
	m := forms.NewMachine(f.a)
	up := func() bool { l, _ := f.link(h.Name); return l.Up }
	ui.Watch(func() string { l, _ := f.link(h.Name); return strconv.FormatBool(l.Up) + l.Build + l.Version }, func(string, string) {
		if ui.Untrack(up) {
			m.At(h.Name)
		}
	})
	card(icon.Machine, h.Name, func() string { return or(h.Target, "links in by itself") }, func() (s.Color, string) {
		snap := f.a.Snap.Get()
		l, ok := f.link(h.Name)
		return status(snap.Daemon != nil, l, ok, time.Now())
	}, func() {
		ui.Dynamic(func() {
			if l, ok := f.link(h.Name); ok && !l.Up && l.LastError != "" {
				trouble(l.LastError, or(h.Target, h.Name), h.Name, h.SSHArgs)
			}
		})
		ui.Dynamic(func() {
			l, _ := f.link(h.Name)
			if !l.Up || !l.Outdated {
				return
			}
			do := " It links in by itself: install this build on " + h.Name + "."
			if h.Target != "" {
				do = " Update copies this app's build there and restarts its daemon; its agents keep running."
			}
			kit.Note(kit.Warn, icon.TriangleAlert, Outdated(l, f.a.Core.Info().Version), "Something new here may not work there until it's updated."+do)
		})
		forms.Facts(96, func() {
			ui.Show(up, func() {
				f.offers(m, func() string { l, _ := f.link(h.Name); return or(l.Version, "older than build stamps") })
				f.versions(h.Name, m)
			})
			forms.Fact("Agents", func() { f.agents(h) })
			forms.Fact("Login", func() {
				ui.Dynamic(func() {
					switch by, _ := lentBy(m.Get()); {
					case by != "" && h.Space != "":
						ui.Text(by + "'s")
					case by != "":
						ui.Text("Its own, else " + by + "'s")
					case h.Space != "" && h.ForwardLogin:
						ui.Text("This computer's")
					case h.Space != "":
						ui.Text("Each agent's own: this computer's aren't used there")
					case h.ForwardLogin:
						ui.Text("Its own, else this computer's")
					case !m.Loaded():
						ui.Text("Its own")
					default:
						v, have := m.Get(), []string(nil)
						for _, l := range v.Logins {
							if l.Here {
								have = append(have, forms.HarnessName(v, l.Harness))
							}
						}
						if len(have) == 0 {
							ui.Text("None yet: open its isolation and login to sign in").Style(s.TextColor(kit.Amber))
						} else {
							ui.Text("Its own, for " + strings.Join(have, ", "))
						}
					}
				})
			})
			ui.Show(func() bool { l, _ := f.link(h.Name); return l.Outbox > 0 }, func() {
				forms.Fact("Waiting", func() {
					ui.Text(func() string {
						l, _ := f.link(h.Name)
						return kit.Plural(l.Outbox, "message") + " to deliver when it's linked"
					})
				})
			})
		})
		ui.Show(up, func() { f.setup(m) })
		ui.Row().Style(kit.Row, kit.Wide, s.Wrap(true), s.Gap(6)).Children(func() {
			if h.Target != "" {
				add := kit.Button(kit.Outline, kit.XS, icon.AddProject, "Add a project", func() { f.a.AddProject.Set(&app.AddProject{Host: h.Name}) }).
					Label("Add a project there: " + h.Name).Disabled(func() bool { return !up() })
				kit.Tip(add, "Its folder is on "+h.Name+", which has to be linked", "")
			}
			kit.Button(kit.Outline, kit.XS, icon.Isolation, "Isolation and login", func() { f.a.HostSheet.Set(h.Name) }).Label("Isolation and login: " + h.Name)
			if h.Target != "" {
				b := kit.Button(kit.Ghost, kit.XS, icon.Update, "Update", func() { f.update(h) }).Label("Update " + h.Name).Disabled(func() bool { return f.gone.under(h.Name) })
				kit.Tip(b, "Copy this build of agentyard there again and re-run its setup", "")
			}
			ui.Box().Style(kit.Grow)
			ui.Dynamic(func() {
				word := "Remove"
				if f.gone.under(h.Name) {
					word = "Removing…"
				}
				kit.Button(kit.Ghost, kit.XS, icon.Trash2, word, func() { f.remove(h) }).Label("Remove " + h.Name).Style(s.TextColor(kit.Red)).Disabled(func() bool { return f.settingUp(h.Name) })
			})
		})
	})
}

func (f *feature) update(h core.Host) {
	f.a.AddMachine.Set(&app.AddMachine{Name: h.Name, Target: h.Target, SSHArgs: h.SSHArgs, Update: true})
}

// agents are those listed here that run there, and those it says it has.
func (f *feature) agents(h core.Host) {
	ui.Dynamic(func() {
		known := []string{}
		for _, x := range f.a.Snap.Get().Agents {
			if app.Host(x.Card) == h.Name {
				known = append(known, x.Address)
			}
		}
		all := slices.Clone(known)
		for _, x := range h.Agents {
			if !slices.Contains(all, x) {
				all = append(all, x)
			}
		}
		if len(all) == 0 {
			ui.Text("none listed here yet").Style(kit.Muted)
			return
		}
		ui.Row().Style(kit.Row, s.Wrap(true), s.Gap(4)).Children(func() {
			for _, x := range all {
				ui.ButtonBase().Label("Show "+x).Disabled(!slices.Contains(known, x)).OnClick(func() { f.a.ShowAgent(x) }).
					Style(kit.Mono, s.FontSize(12), s.Padding(2, 6), s.Radius(8), s.Background(kit.Accent), s.Hover(s.Opacity(0.8))).Children(func() { ui.Text(x) })
			}
		})
	})
}

func (f *feature) remove(h core.Host) {
	if h.Space != "" {
		f.a.RemoveMachine.Set(h.Name)
		return
	}
	gone := ""
	if len(h.Agents) > 0 {
		gone = ", with " + strings.Join(h.Agents, ", ") + " and who they may message"
	}
	copies := ""
	if h.ForwardLogin {
		copies = " It deletes its copies of this computer's logins and keys now, and agents that use them can't go on."
		if l, _ := f.link(h.Name); !l.Up {
			copies = " It isn't linked now, so its copies of this computer's logins and keys stay until its agents no longer use them: link it first to have them deleted."
		}
	}
	file := or(f.a.Snap.Peek().MeshFile, "mesh.yaml")
	f.a.Confirm(app.Confirm{Title: "Remove " + h.Name + "?", Action: "Remove", Danger: true,
		Body: "This computer stops linking to " + h.Name + ", and " + file + " forgets it" + gone + ". Nothing changes on " + h.Name + ": its agentyard, agents and files stay there." + copies + " Add it again any time.",
		Run: func() {
			f.a.Act("Removing "+h.Name, func() error { _, err := f.a.Core.RemoveHost(h.Name, false); return err }, func() {
				delete(f.there, h.Name)
				f.hosts.Reload()
			})
		}})
}

// ---- words

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// status is how a machine's link is, for people.
func status(daemon bool, l control.LinkInfo, ok bool, now time.Time) (s.Color, string) {
	since := func(word string) string {
		if l.Since.IsZero() {
			return ""
		}
		return word + ago(l.Since, now)
	}
	switch {
	case !daemon:
		return s.Palette.TextMuted, "not linked: the daemon isn't running"
	case !ok:
		return s.Palette.TextMuted, "linking…"
	case l.Up:
		rtt := ""
		if l.RTTMs > 0 {
			rtt = " · " + strconv.Itoa(int(l.RTTMs+0.5)) + " ms"
		}
		return kit.Green, "linked" + rtt + since(" · since ")
	case l.Dials:
		return kit.Red, "not linked" + since(" since ")
	}
	return s.Palette.TextMuted, "waits for it to link in"
}

func ago(t, now time.Time) string {
	switch d := now.Sub(t); {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + " min ago"
	case d < 24*time.Hour:
		return t.Local().Format("15:04")
	}
	return t.Local().Format("Jan 2")
}

// Outdated says how a machine's agentyard differs from this app's.
func Outdated(l control.LinkInfo, mine string) string {
	older, newer := l.Version == "", false
	if !older {
		c := compare(l.Version, mine)
		older, newer = c < 0, c > 0
	}
	v := ""
	if l.Version != "" {
		v = " (" + l.Version + ")"
	}
	switch {
	case older:
		return l.Host + " runs an older agentyard" + v + " than this app"
	case newer:
		return l.Host + " runs a newer agentyard" + v + " than this app"
	}
	return l.Host + " runs another build of agentyard than this app"
}

// compare orders two version stamps: releases (v0.10.0) by their numbers,
// development builds (20261220-dev) by their dates. 0: they can't be ordered.
func compare(a, b string) int {
	release := func(v string) []int {
		parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
		var out []int
		for _, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil || len(parts) != 3 {
				return nil
			}
			out = append(out, n)
		}
		return out
	}
	if x, y := release(a), release(b); x != nil && y != nil {
		return slices.Compare(x, y)
	}
	x, xdev := strings.CutSuffix(a, "-dev")
	y, ydev := strings.CutSuffix(b, "-dev")
	if xdev && ydev && len(x) == 8 && len(y) == 8 {
		return strings.Compare(x, y)
	}
	return 0
}

// explain puts an error of ssh's in words: what happened, and what to do.
// "", "" for one it doesn't know. target is what ssh connects to.
func explain(err, target string) (what, do string) {
	e := strings.ToLower(err)
	has := func(all ...string) bool {
		return slices.ContainsFunc(all, func(x string) bool { return strings.Contains(e, x) })
	}
	switch {
	case has("identification has changed"):
		return target + " isn't the machine it was: its host key changed.",
			"If it was reinstalled, that's why: remove its old key (ssh-keygen -R and its host name), then connect once in a terminal. If you don't know why, don't connect."
	case has("host key verification failed", "authenticity of host"):
		return "This computer doesn't know " + target + " yet.", "Connect to it once in a terminal, check its key and accept it. Then try again."
	case has("permission denied", "publickey", "too many authentication failures"):
		return target + " didn't let you in: ssh found no key it accepts.", "It has to work without a password prompt: check the user name, and that your key is in your ssh agent or ~/.ssh/config."
	case has("could not resolve", "name or service not known", "nodename nor servname", "no such host"):
		return "There's no machine called " + target + " that this computer can find.", "Check the spelling, or connect to the VPN it's on."
	case has("connection refused"):
		return target + " is there, but takes no ssh connections.", "Check that its ssh server runs, and on which port."
	case has("timed out", "timeout", "no route to host", "network is unreachable", "host is down", "deadline exceeded"):
		return target + " doesn't answer.", "Check that it's on, and that this computer is on its network or VPN."
	case has("connection reset", "connection closed", "broken pipe", "closed by remote host", "eof"):
		return "The connection to " + target + " broke.", "agentyard keeps trying. If it goes on, check the network, and that the machine isn't restarting."
	case has("no space left"):
		return "The disk of " + target + " is full.", "Free some room there, then try again."
	case has("command not found", "no such file or directory", "not recognized"):
		return "agentyard isn't on " + target + " any more, or not where it was.", "Update puts it there again; its agents and settings stay."
	}
	return "", ""
}

// trouble shows an error with what it means, what to do, and the ssh command
// that shows whether it's gone.
func trouble(err, target, name string, args []string) {
	what, do := explain(err, target)
	if what == "" {
		kit.ErrorBox(func() string { return err })
		return
	}
	kit.Note(kit.Bad, icon.CircleAlert, what, do, func() {
		if !strings.Contains(what, "disk") && !strings.Contains(what, "agentyard isn't") {
			ui.Text("In a terminal, this should print the machine's name without asking for anything:").Style(s.Opacity(0.9))
			kit.CodeBox(checkCommand(target, args))
		}
		ui.Text(err).Style(kit.Mono, s.FontSize(11), s.Opacity(0.75)).Selectable()
	})
}

// checkCommand is ssh as agentyard runs it, to try by hand.
func checkCommand(target string, args []string) string {
	out := []string{"ssh -o BatchMode=yes"}
	for _, x := range args {
		if strings.ContainsAny(x, " '\"$") {
			x = strconv.Quote(x)
		}
		out = append(out, x)
	}
	return strings.Join(append(out, target, "hostname"), " ")
}
