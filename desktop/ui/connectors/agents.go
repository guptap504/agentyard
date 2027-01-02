package connectors

// Which agents may use a connector, and what: chosen in a dialog, and kept
// once it's saved.

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shelf"
	lua "github.com/guptap504/agentyard/internal/connectors"
)

// agentsOf are the agents that may be given an account, by name: the machine's own first.
func (v *view) agentsOf() []core.Agent {
	out := slices.Clone(app.Whole(v.a.Snap.Get().Agents))
	slices.SortFunc(out, func(a, b core.Agent) int {
		if x, y := app.Host(a.Card) == v.host, app.Host(b.Card) == v.host; x != y {
			return map[bool]int{true: -1, false: 1}[x]
		}
		return strings.Compare(a.Address, b.Address)
	})
	return out
}

// may is an access as it's said after an agent's name.
var may = map[lua.Access]string{lua.Read: "read only", lua.Ask: "asks you to change", lua.Write: "everything"}

// who are the agents that may use the connector id, at most n by name.
func (v *view) who(id string, n int) string {
	has := v.got(id).Access
	var who []string
	for _, x := range v.agentsOf() {
		if a := has[x.Address]; a != lua.None {
			who = append(who, x.Address+" ("+may[a]+")")
		}
	}
	if more := len(who) - n + 1; more > 1 {
		who = append(who[:n-1:n-1], fmt.Sprintf("%d others", more))
	}
	return names(who)
}

// agents says who may use it, and has the button that changes that.
func (v *view) agents(x core.Connector) {
	id, title := x.ID, "Agents"
	if x.Chat != "" {
		title = "Agents that may use it themselves"
	}
	kit.Section(nil, title, "", func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			ui.Text(func() string {
				if who := v.who(id, 4); who != "" {
					return who
				}
				return "No agent can use it yet."
			}).Style(kit.Small, kit.Grow)
			kit.Button(kit.Outline, kit.SM, icon.Agent, "Choose agents…", func() {
				has := map[string]lua.Access{}
				for _, x := range ui.Untrack(v.agentsOf) {
					if a := v.peek(id).Access[x.Address]; a != lua.None {
						has[x.Address] = a
					}
				}
				v.first = has
				v.chosen.Set(has)
				v.choosing.Set(id)
			})
		})
	})
}

func (v *view) agentsDialog() {
	open := kit.Bind(func() bool { return v.choosing.Get() != "" }, func(on bool) {
		if !on {
			v.choosing.Set("")
			v.findAgent.Set("")
			v.choose.Err.Set("")
		}
	})
	shown := func() []core.Agent {
		find := v.findAgent.Get()
		out := slices.DeleteFunc(v.agentsOf(), func(x core.Agent) bool {
			about := ""
			if x.Description != nil {
				about = *x.Description
			}
			return !shelf.Matches(find, x.Address, about)
		})
		slices.SortStableFunc(out, func(a, b core.Agent) int {
			switch on := v.first[a.Address] != lua.None; {
			case on == (v.first[b.Address] != lua.None):
				return 0
			case on:
				return -1
			}
			return 1
		})
		return out
	}
	set := func(who []string, on bool) {
		has := maps.Clone(v.chosen.Peek())
		for _, x := range who {
			if !on {
				delete(has, x)
			} else if has[x] == lua.None {
				has[x] = lua.Access(v.fresh.Peek())
			}
		}
		v.chosen.Set(has)
	}
	save := func() {
		id := v.choosing.Peek()
		if id == "" || v.choose.Busy.Peek() {
			return
		}
		was, now, change := v.peek(id).Access, v.chosen.Peek(), map[string]lua.Access{}
		for _, x := range ui.Untrack(v.agentsOf) {
			if was[x.Address] != now[x.Address] {
				change[x.Address] = now[x.Address]
			}
		}
		v.choose.Run(func() error { return v.a.Core.LetAll(v.host, id, change) }, func() {
			open.Set(false)
		})
	}
	ui.Watch(v.choose.Busy.Get, func(busy, was bool) {
		if was && !busy {
			v.all.Reload() // some may have changed even if it failed
		}
	})
	options := func() []kit.Option {
		out := []kit.Option{{Value: string(lua.Read), Label: "Read only"}}
		x := v.got(v.choosing.Get())
		// An MCP server whose tools aren't known yet may have some that write.
		if len(x.Tools) == 0 || slices.ContainsFunc(x.Tools, func(t lua.Tool) bool { return t.Write }) || slices.ContainsFunc(slices.Collect(maps.Values(v.chosen.Get())), func(a lua.Access) bool { return a != lua.Read }) {
			out = append(out, kit.Option{Value: string(lua.Ask), Label: "Read, and ask me to change", Detail: "You see exactly what it would do, and say yes or no."},
				kit.Option{Value: string(lua.Write), Label: "Everything, without asking"})
		}
		return out
	}
	kit.Dialog{Title: "Agents", Width: 660, Height: 560, Icon: icon.Agent,
		TitleOf: func() string {
			return "Agents that may use " + v.got(v.choosing.Get()).Called
		},
		DescriptionOf: func() string {
			t := "It applies as you save; nothing has to restart."
			if slices.ContainsFunc(v.a.Snap.Get().Agents, func(x core.Agent) bool { return app.Host(x.Card) != v.host }) {
				t += " Those on other machines use it on " + forms.Where(v.host) + ", so it has to be on."
			}
			return t
		},
		Keep: func() bool { return v.choose.Busy.Peek() },
		Under: func() {
			ui.Column().Style(kit.Wide, s.Gap(10)).Children(func() {
				kit.SearchFirst(v.findAgent, "Search the agents", "Search the agents")
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
					ui.Text(func() string {
						n := 0
						all := v.agentsOf()
						for _, x := range all {
							if v.chosen.Get()[x.Address] != lua.None {
								n++
							}
						}
						return fmt.Sprintf("%d of %d chosen", n, len(all))
					}).Style(kit.Small, kit.Grow)
					ui.Text("New ones may").Style(kit.Small)
					ui.Column().Style(s.Width(275)).Children(func() { kit.Select(v.fresh, "What new ones may do", options) })
					all := func() bool {
						has := v.chosen.Get()
						return !slices.ContainsFunc(shown(), func(x core.Agent) bool { return has[x.Address] == lua.None })
					}
					kit.TurnButton(kit.Outline, kit.SM, func() string {
						if len(shown()) > 0 && all() {
							return "Select none"
						}
						return "Select all"
					}, func() {
						var who []string
						for _, x := range ui.Untrack(shown) {
							who = append(who, x.Address)
						}
						set(who, !ui.Untrack(all))
					})
				})
			})
		},
		Body: func() {
			ui.Show(func() bool { return len(shown()) == 0 }, func() {
				ui.Text(func() string {
					if len(v.agentsOf()) == 0 {
						return "There are no agents yet."
					}
					return "No agent matches."
				}).Style(kit.Muted, s.FontSize(14))
			})
			ui.Column().Role(ui.RoleGroup).Label("All agents").Style(kit.Wide, s.Gap(2)).Children(func() {
				// By what a row shows: agents change all the time, and a row
				// made anew would close its menu.
				type row struct{ who, about string }
				ui.For(func() (out []row) {
					for _, x := range shown() {
						r := row{who: x.Address}
						if x.Description != nil {
							r.about = kit.Visible(*x.Description)
						}
						out = append(out, r)
					}
					return out
				}, func(x row) string { return x.who }, func(x row) {
					who := x.who
					on := kit.Bind(func() bool { return v.chosen.Get()[who] != lua.None }, func(on bool) { set([]string{who}, on) })
					ui.Row().Style(kit.Row, kit.Wide, s.NoShrink(true), s.MinHeight(48), s.Gap(12), s.Padding(4, 0)).Children(func() {
						ui.Column().Style(kit.Grow).Children(func() { kit.Checkbox(on, who, x.about).Label(who) })
						ui.Show(on.Get, func() {
							can := kit.Bind(func() string { return string(v.chosen.Get()[who]) }, func(to string) {
								has := maps.Clone(v.chosen.Peek())
								has[who] = lua.Access(to)
								v.chosen.Set(has)
							})
							ui.Column().Style(s.Width(275), s.NoShrink(true)).Children(func() { kit.Select(can, who+" may", options) })
						})
					})
				})
			})
		},
		Pinned: func() { kit.ErrorBox(v.choose.Err.Get, 4) },
		Footer: func() {
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { open.Set(false) }).Disabled(v.choose.Busy)
			kit.BusyButton(kit.Default, kit.MD, nil, "Save", v.choose.Busy, save)
		},
	}.Show(open)
}
