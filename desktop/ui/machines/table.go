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
	"github.com/guptap504/agentyard/desktop/ui/programs"
)

// column is one of the list's. It shows where the list is at least from wide:
// there's less room beside a machine's details.
type column struct {
	title       string
	width, from float32 // width 0: it shares what's left
}

var columns = []column{{title: "Machine"}, {title: "State"}, {"Agents", 110, 480}, {"Isolation", 130, 640}, {"agentyard", 110, 780}}

// The room of a row's buttons, beside its columns: all of them where the list
// is at least as wide as actionsFrom, and else only the menu, which has them too.
const (
	actionsWidth = 104
	moreWidth    = 32
	actionsFrom  = 480
)

// list is a row for each machine, this computer first, and a search.
func (f *feature) list() {
	find := ui.NewSignal("")
	rows := func() []core.Host {
		all := append([]core.Host{{}}, f.hosts.Value.Get()...)
		return slices.DeleteFunc(all, func(h core.Host) bool { return !f.matches(h, find.Get()) })
	}
	ui.Show(func() bool { return len(f.hosts.Value.Get()) > 0 }, func() {
		kit.SearchField(find, "Find a machine", "Find by name, address, state or agent")
	})
	table := ui.Column().Role(ui.RoleTable).Label("Machines").Style(kit.Wide, s.NoShrink(true), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(12), s.Overflow(s.Clip), s.FontSize(14))
	size := table.Size()
	cell := func(c column, fn func(look s.Attr)) {
		look := s.Of(s.Grow(1), s.Basis(0), s.MinWidth(0))
		if c.width > 0 {
			look = s.Of(s.Width(c.width), s.NoShrink(true))
		}
		ui.Show(func() bool { return size.Get().Width >= c.from }, func() { fn(look) })
	}
	room := func() float32 {
		if size.Get().Width >= actionsFrom {
			return actionsWidth
		}
		return moreWidth
	}
	table.Children(func() {
		ui.Row().Role(ui.RoleRow).Style(kit.Row, kit.Wide, s.Height(36), s.Gap(12), s.Background(kit.AccentHalf), s.Dynamic(func() s.Attr { return s.Padding(0, 8+room(), 0, 16) })).Children(func() {
			for _, c := range columns {
				cell(c, func(look s.Attr) {
					ui.Text(c.title).Role(ui.RoleColumnHeader).Style(look, kit.Small, s.FontWeight(s.Medium), s.SingleLine(true))
				})
			}
		})
		ui.For(rows, func(h core.Host) string {
			return h.Name + "\x00" + h.Target + "\x00" + strconv.FormatBool(h.ForwardLogin) + strings.Join(h.Agents, ",")
		}, func(h core.Host) { f.row(h, cell, room) })
		ui.Show(func() bool { return len(rows()) == 0 }, func() {
			ui.Text("No machine matches.").Role(ui.RoleStatus).Style(kit.Muted, s.Padding(16))
		})
	})
}

// matches says that each word of q is in what the machine's row says.
func (f *feature) matches(h core.Host, q string) bool {
	if strings.TrimSpace(q) == "" {
		return true
	}
	_, how := app.HostStatus(f.a.Snap.Get(), h.Name, time.Now())
	l, _ := f.link(h.Name)
	all, _, _ := f.agentsOn(h)
	in := strings.ToLower(strings.Join(append(all, called(h), h.Target, how, l.Version), " "))
	return !slices.ContainsFunc(strings.Fields(strings.ToLower(q)), func(w string) bool { return !strings.Contains(in, w) })
}

func (f *feature) row(h core.Host, cell func(column, func(s.Attr)), room func() float32) {
	m, id, name := f.follow(h.Name), or(h.Name, app.ThisComputer), called(h)
	open := func() bool { return f.a.HostSheet.Get() == id }
	details := func() { f.a.HostSheet.Set(id) }
	cells := []func(){
		func() {
			ic := icon.Machine
			if h.Name == "" {
				ic = icon.ThisComputer
			}
			ui.Icon(ic).Style(kit.I16, kit.Muted, s.NoShrink(true))
			ui.Column().Style(kit.Grow, s.MinWidth(0), s.Align(s.Start)).Children(func() {
				ui.Text(name).Style(kit.One, s.MaxWidth(s.Percent(100)), s.FontWeight(s.Medium)).TooltipTruncated()
				if h.Name != "" {
					ui.Text(or(h.Target, "links in by itself")).Style(kit.One, s.MaxWidth(s.Percent(100)), kit.Mono, kit.Small).TooltipTruncated()
				}
			})
		},
		func() {
			ui.Column().Style(kit.Wide, s.MinWidth(0), s.Align(s.Start)).Children(func() {
				ui.Dynamic(func() {
					colour, text := app.HostStatus(f.a.Snap.Get(), h.Name, time.Now())
					ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
						kit.Dot(8, colour)
						ui.Text(text).Role(ui.RoleStatus).Style(kit.One, s.MinWidth(0)).TooltipTruncated()
					})
				})
				ui.Dynamic(func() {
					if colour, text := f.issue(h, m); text != "" {
						ui.Text(text).Style(kit.One, s.MaxWidth(s.Percent(100)), s.PaddingLeft(16), s.FontSize(12), s.TextColor(colour)).TooltipTruncated()
					}
				})
			})
		},
		func() {
			ui.Text(func() string {
				all, _, running := f.agentsOn(h)
				switch {
				case len(all) == 0:
					return "none"
				case running == 0:
					return strconv.Itoa(len(all))
				}
				return strconv.Itoa(len(all)) + ", " + strconv.Itoa(running) + " running"
			}).Style(kit.One)
		},
		func() {
			ui.Dynamic(func() {
				v := m.Get()
				switch {
				case m.Loaded() && v.Default == "none":
					ui.Text("None").Style(s.TextColor(kit.Amber))
				case m.Loaded():
					ui.Text(forms.IsolationName(v, v.Default)).Style(kit.One).TooltipTruncated()
				case f.up(h.Name) && m.Err() == "":
					ui.Text("…").Style(kit.Muted)
				default:
					ui.Text("not known").Style(kit.Muted)
				}
			})
		},
		func() {
			ui.Dynamic(func() {
				l, _ := f.link(h.Name)
				if h.Name == "" {
					l.Version = f.a.Core.Info().Version
				}
				t := ui.Text(or(l.Version, "not known")).Style(kit.One, s.FontSize(12))
				switch {
				case l.Version == "":
					t.Style(kit.Muted)
				case l.Up && l.Outdated:
					t.Style(kit.Mono, s.TextColor(kit.Amber))
				default:
					t.Style(kit.Mono)
				}
			})
		},
	}
	ui.Row().Role(ui.RoleRow).Label(name).Style(kit.Row, kit.Wide, s.NoShrink(true), s.Padding(0, 8, 0, 0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border), s.Hover(s.Background(kit.AccentHalf)), s.Dynamic(func() s.Attr {
		if open() {
			return s.Background(kit.Accent)
		}
		return s.Of()
	})).ContextMenu(kit.Menu(func() []kit.MenuItem { return f.menu(h, details) })).Children(func() {
		ui.ButtonBase().Label("Details of "+name).Expanded(open).OnClick(func() {
			if ui.Untrack(open) {
				f.a.HostSheet.Set("")
			} else {
				details()
			}
		}).Style(kit.Row, kit.Grow, s.MinWidth(0), s.MinHeight(52), s.Justify(s.Start), s.Gap(12), s.Padding(6, 0, 6, 16)).Children(func() {
			for i, c := range columns {
				cell(c, func(look s.Attr) {
					ui.Row().Role(ui.RoleCell).Style(kit.Row, look, s.Gap(10), s.TextAlign(s.Start)).Children(cells[i])
				})
			}
		})
		ui.Row().Style(kit.Row, s.NoShrink(true), s.Justify(s.End), s.Gap(4), s.Dynamic(func() s.Attr { return s.Width(room()) })).Children(func() {
			ui.Show(func() bool { return room() == actionsWidth }, func() { f.quick(h) })
			kit.IconButton(kit.SM, icon.MoreHorizontal, "More for "+name, "", func() {}).Menu(kit.Menu(func() []kit.MenuItem { return f.menu(h, details) }))
		})
	})
}

// quick are a row's buttons for what's done most.
func (f *feature) quick(h core.Host) {
	switch {
	case h.Name == "":
		kit.IconButton(kit.SM, icon.Plus, "Add an agent on this computer", "", func() { f.a.AddProject.Set(&app.AddProject{}) })
	case h.Target != "":
		ui.DynamicOn(func() bool { l, _ := f.link(h.Name); return l.Up && l.Outdated }, func(old bool) {
			b := kit.IconButton(kit.SM, icon.Update, "Update "+h.Name, "", func() { f.update(h) }).Disabled(func() bool { return f.gone.under(h.Name) })
			if old {
				b.Style(s.TextColor(kit.Amber))
			}
		})
		kit.IconButton(kit.SM, icon.Plus, "Add a project on "+h.Name, "", func() { f.a.AddProject.Set(&app.AddProject{Host: h.Name}) }).Disabled(func() bool { return !f.up(h.Name) })
	}
}

// menu is a row's: what its buttons do, and the rest.
func (f *feature) menu(h core.Host, details func()) []kit.MenuItem {
	out := []kit.MenuItem{{Text: "Details", Run: details}}
	if h.Name == "" {
		up, do := f.a.NextUpdate()
		return append(out, kit.MenuItem{Text: "Add an agent…", Run: func() { f.a.AddProject.Set(&app.AddProject{}) }}, kit.MenuItem{Text: up, Run: do})
	}
	going, busy, up := ui.Untrack(func() bool { return f.gone.under(h.Name) }), ui.Untrack(func() bool { return f.settingUp(h.Name) }), ui.Untrack(func() bool { return f.up(h.Name) })
	if h.Target != "" {
		out = append(out, kit.MenuItem{Text: "Add a project…", Disabled: !up, Run: func() { f.a.AddProject.Set(&app.AddProject{Host: h.Name}) }},
			kit.MenuItem{Text: "Update", Disabled: going, Run: func() { f.update(h) }})
	}
	return append(out, kit.MenuItem{}, kit.MenuItem{Text: "Remove…", Danger: true, Disabled: busy, Run: func() { f.remove(h) }})
}

// issue is the one thing that's most worth knowing about a machine besides
// its state, in a line; its details have the rest. "" when all is well.
func (f *feature) issue(h core.Host, m *forms.Machine) (s.Color, string) {
	muted := s.Palette.TextMuted
	if h.Name == "" {
		if e := f.a.Snap.Get().DaemonStartError; e != "" {
			return kit.Red, kit.Calm(e)
		}
	} else {
		l, _ := f.link(h.Name)
		switch {
		case f.gone.under(h.Name):
			return muted, "being removed"
		case f.settingUp(h.Name):
			return muted, "being set up"
		case !l.Up && l.LastError != "":
			at := or(h.Target, h.Name)
			what, _ := explain(l.LastError, at)
			return kit.Red, or(strings.TrimPrefix(what, at+" "), kit.Calm(l.LastError))
		case l.Up && l.Outdated:
			return kit.Amber, strings.TrimPrefix(Outdated(l, f.a.Core.Info().Version), h.Name+" ")
		case l.Outbox > 0:
			return muted, kit.Plural(l.Outbox, "message") + " to deliver when it's linked"
		case !l.Up:
			return muted, ""
		}
	}
	if e := m.Err(); e != "" {
		return kit.Red, "what it offers couldn't be read: " + kit.Calm(e)
	}
	if !m.Loaded() {
		return muted, ""
	}
	v := m.Get()
	if h.Name != "" {
		if _, none := login(h, v, true); none {
			return kit.Amber, "no login yet for its agents"
		}
	}
	all := v.Versions
	if h.Name == "" {
		all = f.a.Snap.Get().Versions
	}
	if line, bad := programs.Line(programs.Of(programs.Runs, all), false); bad {
		return kit.Amber, line
	}
	return muted, stronger(v)
}
