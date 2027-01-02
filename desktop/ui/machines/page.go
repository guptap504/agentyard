package machines

import (
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/bugs"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/programs"
	"github.com/guptap504/agentyard/internal/versions"
)

// pageWidth is how wide the parts of a machine's page are at most.
const pageWidth = 960

// at is the machine of that name, "" this computer.
func (f *feature) at(name string) core.Host {
	h, _ := f.hostNamed(name)
	h.Name = name
	return h
}

func called(h core.Host) string { return or(h.Name, "This computer") }

func iconOf(host string) *ui.SVG {
	if host == "" {
		return icon.ThisComputer
	}
	return icon.Machine
}

// onPage is the machine whose page is being made.
func (f *feature) onPage() string { return ui.Untrack(f.a.View.Get).Host }

// pageHeader is a machine's name and state, and what can be done with all of it.
func (f *feature) pageHeader() {
	a, host := f.a, f.onPage()
	now := func() core.Host { return f.at(host) }
	ui.Icon(iconOf(host)).Style(kit.I16, kit.Muted, s.NoShrink(true), s.Margin(0, 0, 0, 4))
	ui.Text(called(core.Host{Name: host})).Role(ui.RoleHeading).Style(kit.One, s.Shrink(1), s.MinWidth(48), s.FontSize(14), s.FontWeight(s.Semibold)).TooltipTruncated()
	ui.Dynamic(func() {
		colour, text := app.HostStatus(a.Snap.Get(), host, time.Now())
		ui.Row().Style(kit.Row, s.Shrink(2), s.MinWidth(8), s.Gap(6)).Children(func() {
			kit.Dot(8, colour)
			ui.Text(text).Role(ui.RoleStatus).Style(kit.One, kit.Small, s.MinWidth(0)).TooltipTruncated()
		})
	})
	ui.Text(func() string { return address(a.Snap.Get(), now()) }).Style(kit.One, kit.Grow, s.Shrink(4), s.MinWidth(0), kit.Mono, kit.Small).TooltipTruncated()
	if host == "" {
		ui.Dynamic(func() {
			if text, do := a.NextUpdate(); f.toUpdate() {
				kit.Tip(kit.Button(kit.Outline, kit.SM, icon.Update, text, do), f.updateTip(), "")
			}
		})
	} else {
		ui.Show(func() bool { l, _ := f.link(host); return l.Up && l.Outdated && now().Target != "" }, func() {
			kit.Tip(kit.Button(kit.Outline, kit.SM, icon.Update, "Update", func() { f.update(ui.Untrack(now)) }).Disabled(func() bool { return f.gone.under(host) }), updates, "")
		})
	}
	kit.IconButton(kit.SM, icon.MoreHorizontal, "More for "+called(core.Host{Name: host}), "", func() {}).Menu(kit.Menu(func() []kit.MenuItem { return f.menu(ui.Untrack(now)) }))
}

const updates = "Copy this build of agentyard there again and re-run its setup"

// address is where a machine is, or what others call this one.
func address(m core.Snapshot, h core.Host) string {
	if h.Name != "" {
		return or(h.Target, "links in by itself")
	}
	for _, l := range m.Links {
		if l.Self != "" {
			return "known to others as " + l.Self
		}
	}
	return ""
}

// toUpdate says that agentyard here has an update to install, or to finish.
func (f *feature) toUpdate() bool {
	u := f.a.Update.Get()
	return u.Available != "" || u.Installed || f.a.Snap.Get().Relaunch
}

func (f *feature) updateTip() string {
	if f.a.Update.Get().Store {
		return "agentyard itself, by the Microsoft Store. Agents keep running."
	}
	return "agentyard itself, on this computer. Agents keep running."
}

// page is a machine's: the list of its parts, and the one on screen.
func (f *feature) page() {
	a, host := f.a, f.onPage()
	f.follows()
	f.leaves(host)
	var all []kit.SideItem
	for _, v := range app.MachineViews {
		all = append(all, kit.SideItem{Title: v.Title, Icon: v.Icon, On: func() bool { return a.View.Get().Entry == v.Entry }, Go: func() { a.ShowMachine(host, v.Entry) }})
	}
	last := app.Overview // as another view takes its place
	row := ui.Row().Style(kit.Fill, s.Align(s.Stretch))
	size := row.Size()
	row.Children(func() {
		kit.SideList("The page of "+called(core.Host{Name: host}), size, all)
		ui.Column().Style(s.Grow(1), s.Width(0), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			ui.Show(func() bool { return f.hosts.Err.Get() != "" }, func() {
				ui.Column().Style(kit.Wide, s.NoShrink(true), s.Padding(16, 24, 0, 24)).Children(f.unlisted)
			})
			ui.DynamicOn(func() app.Entry {
				if v := a.View.Get(); v.Kind == app.Machine && v.Host == host {
					last = v.Entry
				}
				return last
			}, func(at app.Entry) { f.part(host, at) })
		})
	})
}

// leaves has what's on screen of a machine go to the list of those that are
// left, once it's removed.
func (f *feature) leaves(host string) {
	ui.Watch(func() bool { _, ok := f.hostNamed(host); return ok || host == "" }, func(is, was bool) {
		if was && !is {
			f.a.Show(app.View{Kind: app.Machines})
			if !f.gones[host] {
				f.a.Hint(host+" isn't one of your machines any more", "It was removed elsewhere.")
			}
			delete(f.gones, host)
		}
	})
}

// part is one of a machine's page. All but the first ask the machine, and are
// made again as it's linked anew, as after an update.
func (f *feature) part(host string, at app.Entry) {
	name, view := f.a.MachinePage(at)
	show := func() { f.a.Part(bugs.Part(name), app.RoomFill, func() { view(host) }) }
	if at == app.Overview {
		show()
		return
	}
	type link struct {
		up    bool
		build string
	}
	ui.DynamicOn(func() link {
		if host == "" {
			return link{up: true, build: map[bool]string{true: "runs"}[f.a.Snap.Get().Daemon != nil]}
		}
		l, _ := f.link(host)
		return link{l.Up, l.Build + l.Version}
	}, func(l link) {
		if l.up {
			show()
			return
		}
		what := ""
		for _, v := range app.MachineViews {
			if v.Entry == at {
				what = "Its " + strings.ToLower(v.Title) + " show"
			}
		}
		kit.PageOf(pageWidth, 12, func() {
			ui.Text(host+" isn't linked now").Role(ui.RoleHeading).Style(s.FontSize(14), s.FontWeight(s.Medium))
			ui.Text(what + " here as soon as it's linked. agentyard keeps trying, so there's nothing to press.").Style(kit.Small)
			f.wrong(host)
		})
	})
}

// shellHeader says where the shells on screen are.
func (f *feature) shellHeader() {
	host := f.onPage()
	ui.Icon(icon.SquareTerminal).Style(kit.I16, kit.Muted, s.NoShrink(true), s.Margin(0, 0, 0, 4))
	ui.Text(called(core.Host{Name: host})).Role(ui.RoleHeading).Style(kit.One, s.Shrink(1), s.MinWidth(48), s.FontSize(14), s.FontWeight(s.Semibold)).TooltipTruncated()
	ui.Text("Shell").Style(kit.Small, s.NoShrink(true))
	ui.Spacer()
}

// shells are the user's on the machine itself. They're a view of their own, and
// no part of the machine's page: that's its settings.
func (f *feature) shells() {
	host := f.onPage()
	f.follows()
	f.leaves(host)
	ui.Column().Style(kit.Fill, s.Padding(12, 16, 16, 16)).Children(func() { f.terms.Page(func() string { return host }) })
}

// programs are what the machine's agents are run with.
func (f *feature) programs(host string) {
	m := f.follow(host)
	kit.PageOf(pageWidth, 12, func() {
		m.Stale()
		f.answer(m, host, func() { programs.Page(f.a, host, m) })
	})
}

// answer makes what depends on what a machine offers once it has said so, and
// until then says that it's asked, or why it can't be.
func (f *feature) answer(m *forms.Machine, host string, then func()) {
	ui.Show(func() bool { return m.Loaded() || m.Err() == "" }, func() {
		ui.Show(m.Loaded, then, func() {
			ui.Row().Style(kit.Row, s.Gap(8), kit.Small).Children(func() {
				kit.Spinner(16)
				ui.Text("Asking " + forms.Where(host) + "…")
			})
		})
	}, func() {
		ui.Dynamic(func() { trouble(m.Err(), forms.Where(host), host, nil) })
	})
	ui.Show(func() bool { return m.Err() != "" }, func() {
		kit.Button(kit.Outline, kit.SM, icon.RefreshCw, "Ask again", func() { m.At(host) }).Style(s.AlignSelf(s.Start))
	})
}

// fact is a line of a machine's card. The first has no line above it.
func fact(name string, first bool, fn func()) {
	row := ui.Row().Style(kit.Wide, s.Align(s.Start), s.NoShrink(true), s.Gap(12), s.Padding(8, 16), s.FontSize(14))
	if !first {
		row.Style(s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border))
	}
	row.Children(func() {
		ui.Row().Style(kit.Row, s.Width(96), s.MinHeight(28), s.NoShrink(true), kit.Muted).Children(func() { ui.Text(name) })
		ui.Row().Style(kit.Row, kit.Grow, s.MinHeight(28), s.MinWidth(0), s.Gap(8)).Children(fn)
	})
}

// overview is how a machine is, and what its agents run in and sign in with.
func (f *feature) overview(host string) {
	a, m := f.a, f.follow(host)
	now := func() core.Host { return f.at(host) } // its logins and agents change while it's open
	up := func() bool { return f.up(host) }
	kit.PageOf(pageWidth, 16, func() {
		ui.For(func() []*job {
			return slices.DeleteFunc(slices.Clone(f.jobs.Get()), func(j *job) bool { return j.name != host })
		}, func(j *job) *job { return j }, f.jobCard)
		f.wrong(host)
		ui.Column().Style(kit.Wide, s.NoShrink(true), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(12), s.Overflow(s.Clip)).Children(func() {
			fact("State", true, func() {
				ui.Dynamic(func() {
					colour, text := app.HostStatus(a.Snap.Get(), host, time.Now())
					if host != "" && f.gone.under(host) {
						text += ", being removed"
					}
					kit.Dot(8, colour)
					ui.Text(text).Role(ui.RoleStatus).Style(s.Shrink(1), s.MinWidth(0))
				})
			})
			ui.Show(up, func() {
				fact("Platform", false, func() { ui.Text(func() string { return or(m.Get().Platform, "…") }) })
			})
			fact("agentyard", false, func() { f.version(host) })
			fact("Agents", false, func() { f.agents(host) })
			ui.Show(func() bool { return up() && m.Loaded() && len(f.looksAfter(host, m)) > 0 }, func() {
				fact("Programs", false, func() {
					ui.Dynamic(func() {
						text, bad := programs.Line(f.looksAfter(host, m), false)
						t := ui.Text(text).Style(kit.One, kit.Grow, s.MinWidth(0)).TooltipTruncated()
						if bad {
							t.Style(s.TextColor(kit.Amber))
						}
					})
					forms.LinkButton("See them", func() { a.ShowMachine(host, app.Programs) }).Label("See the programs").Style(s.AlignSelf(s.Center), s.NoShrink(true))
				})
			})
			if host == "" {
				f.mac()
				return
			}
			fact("Login", false, func() {
				ui.Dynamic(func() {
					text, bad := login(now(), m.Get(), m.Loaded())
					t := ui.Text(text).Style(s.Shrink(1), s.MinWidth(0))
					if bad {
						t.Style(s.TextColor(kit.Amber))
					}
				})
			})
			ui.Show(func() bool { l, _ := f.link(host); return l.Outbox > 0 }, func() {
				fact("Waiting", false, func() {
					ui.Text(func() string {
						l, _ := f.link(host)
						return kit.Plural(l.Outbox, "message") + " to deliver when it's linked"
					})
				})
			})
		})
		ui.Show(up, func() { f.answer(m, host, func() { f.machine(m) }) }, func() {
			ui.Text("Its isolation and logins show here once it's linked.").Style(kit.Small)
		})
	})
}

// looksAfter are the programs that agentyard looks after there.
func (f *feature) looksAfter(host string, m *forms.Machine) []versions.Status {
	if host == "" {
		return programs.Of(programs.Runs, f.a.Snap.Get().Versions)
	}
	return programs.Of(programs.Runs, m.Get().Versions)
}

// version is the agentyard on a machine.
func (f *feature) version(host string) {
	look := s.Of(kit.Mono, s.FontSize(12))
	if host != "" {
		ui.Text(func() string {
			l, _ := f.link(host)
			if l.Version == "" && !l.Up {
				return "not known while it isn't linked"
			}
			return or(l.Version, "older than build stamps")
		}).Style(look)
		return
	}
	ui.Text(func() string {
		v := f.a.Core.Info().Version
		if u := f.a.Update.Get(); u.Available != "" && !u.Installed {
			v += " · " + u.Available + " is available"
		}
		return v
	}).Style(look, kit.Grow)
	ui.Dynamic(func() {
		if text, do := f.a.NextUpdate(); !f.toUpdate() { // else it's in the header
			kit.Tip(kit.Button(kit.Outline, kit.SM, icon.Update, text, do), f.updateTip(), "")
		}
	})
}

// agents are those on a machine, each of which a click shows, and the way to
// add one.
func (f *feature) agents(host string) {
	h := func() core.Host { return f.at(host) }
	ui.Row().Style(kit.Row, kit.Grow, s.MinWidth(0), s.Wrap(true), s.Gap(4)).Children(func() {
		type item struct {
			name  string
			known bool
		}
		list := func() (out []item) {
			all, known, _ := f.agentsOn(h())
			for _, x := range all {
				out = append(out, item{x, slices.Contains(known, x)})
			}
			return out
		}
		ui.For(list, func(x item) item { return x }, func(x item) {
			ui.ButtonBase().Label("Show "+x.name).Disabled(!x.known).OnClick(func() { f.a.ShowAgent(x.name) }).
				Style(kit.Mono, s.FontSize(12), s.Padding(2, 6), s.Radius(8), s.Background(kit.Accent), s.Hover(s.Opacity(0.8))).Children(func() { ui.Text(x.name) })
		})
		ui.Show(func() bool { return len(list()) == 0 }, func() { ui.Text("none yet").Style(kit.Muted) })
	})
	b := kit.Button(kit.Outline, kit.SM, icon.Plus, "Add an agent here", func() { f.a.AddProject.Set(&app.AddProject{Host: host}) }).Style(s.NoShrink(true)).Disabled(func() bool { return !f.up(host) })
	if host != "" {
		kit.Tip(b, "Its folder is on "+host+", which has to be linked", "")
	}
}

// wrong is what's amiss with a machine, and what to do about it.
func (f *feature) wrong(host string) {
	if host == "" {
		kit.ErrorBox(func() string { return f.a.Snap.Get().DaemonStartError })
		return
	}
	ui.Dynamic(func() {
		l, _ := f.link(host)
		switch h := f.at(host); {
		case !l.Up && l.LastError != "":
			trouble(l.LastError, or(h.Target, host), host, h.SSHArgs)
		case l.Up && l.Outdated:
			do := " It links in by itself: install this build on " + host + "."
			if h.Target != "" {
				do = " Update copies this app's build there and restarts its daemon; its agents keep running."
			}
			kit.Note(kit.Warn, icon.TriangleAlert, Outdated(l, f.a.Core.Info().Version), "Something new here may not work there until it's updated."+do)
		}
	})
}
