package connectors

// The chat of a connector that has one: the user writes to their agents there,
// and hears from them.

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shelf"
)

// pair is how connecting the user's account goes.
type pair struct {
	call *app.Call
	in   *ui.Signal[core.Invite]
}

func (v *view) pair(id string) *pair {
	if v.pairs[id] == nil {
		v.pairs[id] = &pair{v.a.NewCall(), ui.NewSignal(core.Invite{})}
	}
	return v.pairs[id]
}

func talkTrouble(x core.Connector) string {
	if x.Talk == nil {
		return ""
	}
	return x.Talk.Trouble
}

// talker are the agents the user can choose for a chat: whole ones, on every
// machine.
func (v *view) everywhere() []core.Agent {
	out := slices.Clone(app.Whole(v.a.Snap.Get().Agents))
	slices.SortFunc(out, func(a, b core.Agent) int { return strings.Compare(a.Address, b.Address) })
	return out
}

func (v *view) talk(x core.Connector) {
	if x.Chat == "" {
		return
	}
	id, at := x.ID, v.pair(x.ID)
	now := func() core.Talk {
		if t := v.got(id).Talk; t != nil {
			return t.Talk
		}
		return core.Talk{}
	}
	change := func(fn func(*core.Talk)) {
		t := ui.Untrack(now)
		t.Agents = slices.Clone(t.Agents)
		fn(&t)
		v.letting.Run(func() error { return v.a.Core.SetTalk(v.host, id, t) }, v.all.Reload)
	}
	ui.Show(of(v, id, func(x core.Connector) bool { return x.Signed }), func() {
		kit.Section(nil, "Chat with your agents", "Write to your agents in "+x.Title+", and hear there when one needs you. It listens to your account alone.", func() {
			ui.DynamicOn(of(v, id, func(x core.Connector) bool { return x.Talk != nil && x.Talk.User != nil }), func(paired bool) {
				if !paired {
					v.connect(x, at)
					return
				}
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
					ui.Text(func() string {
						t := v.got(id).Talk
						if t == nil || t.User == nil {
							return ""
						}
						who := "Connected to " + kit.Visible(t.User.Name)
						if t.Bot != "" {
							who += ", by " + kit.Visible(t.Bot)
						}
						return who + "."
					}).Style(kit.Small, kit.Grow)
					kit.Button(kit.Outline, kit.SM, nil, "Disconnect", func() {
						v.letting.Run(func() error { return v.a.Core.UnpairTalk(v.host, id) }, v.all.Reload)
					}).Disabled(v.letting.Busy)
				})
			})
			kit.ErrorBox(of(v, id, talkTrouble), 4)
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
				ui.Text(func() string {
					who := now().Agents
					switch n := len(who); {
					case n == 0:
						return "You can write to no agent there yet."
					case n > 4:
						who = append(slices.Clone(who[:3]), fmt.Sprintf("%d others", n-3))
					}
					return "With " + names(who) + ", and their subagents"
				}).Style(kit.Small, kit.Grow)
				kit.Button(kit.Outline, kit.SM, icon.Agent, "Choose who you can write to…", func() {
					v.talkOn = slices.Clone(ui.Untrack(now).Agents)
					v.talkers.Clear()
					for _, a := range v.talkOn {
						v.talkers.Add(a)
					}
					v.talking.Set(id)
				})
			})
			ui.Show(func() bool { return v.got(id).Talk != nil && v.got(id).Talk.User != nil }, func() {
				ui.Column().Style(kit.Wide, s.Gap(12), s.Padding(4, 0, 0, 0)).Children(func() {
					on := func(get func(*core.Talk) *bool, label, detail string) {
						kit.Switch(kit.Bind(func() bool { t := now(); return *get(&t) }, func(on bool) { change(func(t *core.Talk) { *get(t) = on }) }), label, detail)
					}
					on(func(t *core.Talk) *bool { return &t.Act }, "You can act from there", "Write to agents, answer them, and approve or deny. Off, it only tells you things.")
					on(func(t *core.Talk) *bool { return &t.Tell }, "Tell me when an agent needs me", "When one waits at a prompt, failed, or asks for your approval, and you don't see to it here within 20 seconds.")
					on(func(t *core.Talk) *bool { return &t.Screen }, "Show what's on an agent's screen", "So that you can answer its question there. "+x.Title+" can read what's sent, and a screen may have code in it.")
					on(func(t *core.Talk) *bool { return &t.Topics }, "A topic for each agent", "Off, all is in one chat, and @name says who a message is for.")
					ui.Show(func() bool { return v.got(id).Talk.Note != "" }, func() {
						ui.Text(func() string { return kit.Calm(v.got(id).Talk.Note) }).Style(kit.Small, s.TextColor(kit.Amber))
					})
					on(func(t *core.Talk) *bool { return &t.Between }, "Show what agents send each other", "")
					if v.host == "" {
						v.standby(id, now, change)
					}
				})
			})
		})
	})
}

// standby chooses the machine that listens while this computer is away.
func (v *view) standby(id string, now func() core.Talk, change func(func(*core.Talk))) {
	hosts := func() []string {
		var out []string
		for _, l := range v.a.Snap.Get().Links {
			if l.Dials {
				out = append(out, l.Host)
			}
		}
		if h := now().Standby; h != "" && !slices.Contains(out, h) {
			out = append(out, h)
		}
		slices.Sort(out)
		return out
	}
	ui.Show(func() bool { return len(hosts()) > 0 }, func() {
		at := kit.Bind(func() string { return now().Standby }, func(to string) { change(func(t *core.Talk) { t.Standby = to }) })
		ui.Column().Style(kit.Wide, s.Gap(6)).Children(func() {
			ui.Text("While this computer is asleep or off").Style(s.FontSize(14), s.FontWeight(500))
			kit.Select(at, "While this computer is asleep or off", func() []kit.Option {
				out := []kit.Option{{Value: "", Label: "Nobody answers", Detail: "What you write waits for up to 24 hours"}}
				for _, h := range hosts() {
					out = append(out, kit.Option{Value: h, Label: h + " answers", Icon: icon.Machine, Detail: "It keeps a copy of the bot's key"})
				}
				return out
			})
			ui.Show(func() bool { return now().Standby != "" }, func() {
				bad := func() bool { return v.got(id).Talk != nil && v.got(id).Talk.Standing != "" }
				ui.Text(func() string {
					h, t := now().Standby, v.got(id).Talk
					switch {
					case t == nil:
						return ""
					case t.Standing != "":
						return h + " isn't ready: " + kit.Calm(t.Standing)
					case t.Stands:
						return h + " takes over within a minute, for its own agents. What you write to others it keeps until this computer is back."
					}
					return "Asking " + h + "…"
				}).Style(kit.Small, s.Dynamic(func() s.Attr {
					if bad() {
						return s.TextColor(kit.Amber)
					}
					return s.Of()
				}))
			})
		})
	})
}

// connect is for an account that isn't connected yet.
func (v *view) connect(x core.Connector, at *pair) {
	id := x.ID
	lacks := of(v, id, func(x core.Connector) string {
		if x.Talk == nil {
			return ""
		}
		return x.Talk.Lacks
	})
	ui.Show(func() bool { return lacks() != "" }, func() {
		ui.Text(func() string {
			return "To chat, it needs the " + kit.Visible(lacks()) + " too. Sign out above, and paste both."
		}).Style(kit.Small, s.TextColor(kit.Amber))
	})
	ui.Show(func() bool { return !at.call.Busy.Get() }, func() {
		kit.Button(kit.Default, kit.SM, icon.Messages, "Connect your "+x.Title+" account…", func() {
			at.call.Run(func() error {
				return v.a.Core.PairTalk(v.host, id, func(in core.Invite) { v.a.Post(func() { at.in.Set(in) }) })
			}, v.all.Reload)
		}).Style(s.AlignSelf(s.Start))
	})
	ui.Show(at.call.Busy.Get, func() {
		ui.Show(func() bool { return at.in.Get().Code == "" }, func() {
			ui.Text("Press Start in " + x.Title + ", in the chat that opened. To do it on your phone, open the link there instead. It's for you alone and works once, for 10 minutes: whoever opens it can write to your agents.").Style(kit.Small)
		})
		ui.Show(func() bool { return at.in.Get().Code != "" }, func() {
			ui.Text(func() string { return strings.TrimSuffix(kit.Visible(at.in.Get().How), ".") + ":" }).Style(kit.Small)
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
				ui.Text(func() string { return at.in.Get().Code }).Style(kit.Mono, s.FontSize(16), kit.Grow).Selectable()
				kit.Button(kit.Outline, kit.SM, icon.Copy, "Copy the code", func() { v.a.Copy(at.in.Peek().Code) })
			})
			ui.Text("It's for you alone and works once, for 10 minutes: whoever writes it there can write to your agents.").Style(kit.Small)
		})
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			kit.Spinner(14)
			ui.Text("Waiting for you").Style(kit.Small, kit.Grow)
			kit.Button(kit.Outline, kit.SM, icon.Copy, "Copy the link", func() { v.a.Copy(at.in.Peek().URL) }).Disabled(func() bool { return at.in.Get().URL == "" })
			kit.Button(kit.Ghost, kit.SM, nil, "Stop", func() {
				v.letting.Run(func() error { return v.a.Core.UnpairTalk(v.host, id) }, v.all.Reload)
			})
		})
	})
	kit.ErrorBox(at.call.Err.Get, 4)
}

// talkDialog chooses which agents the user can write to.
func (v *view) talkDialog() {
	open := kit.Bind(func() bool { return v.talking.Get() != "" }, func(on bool) {
		if !on {
			v.talking.Set("")
			v.findTalk.Set("")
			v.setTalk.Err.Set("")
		}
	})
	type row struct{ who, about string }
	shown := func() []row {
		var on, off []row
		for _, x := range v.everywhere() {
			r := row{who: x.Address}
			if x.Description != nil {
				r.about = kit.Visible(*x.Description)
			}
			switch {
			case !shelf.Matches(v.findTalk.Get(), r.who, r.about):
			case slices.Contains(v.talkOn, r.who):
				on = append(on, r)
			default:
				off = append(off, r)
			}
		}
		return append(on, off...)
	}
	all := func() bool {
		return !slices.ContainsFunc(shown(), func(r row) bool { return !v.talkers.Has(r.who) })
	}
	save := func() {
		id := v.talking.Peek()
		if id == "" || v.setTalk.Busy.Peek() || v.peek(id).Talk == nil {
			return
		}
		t := v.peek(id).Talk.Talk
		t.Agents = []string{}
		for _, x := range ui.Untrack(v.everywhere) {
			if ui.Untrack(func() bool { return v.talkers.Has(x.Address) }) {
				t.Agents = append(t.Agents, x.Address)
			}
		}
		v.setTalk.Run(func() error { return v.a.Core.SetTalk(v.host, id, t) }, func() {
			open.Set(false)
			v.all.Reload()
		})
	}
	kit.Dialog{Title: "Who you can write to", Width: 560, Height: 560, Icon: icon.Agent,
		TitleOf:     func() string { return "Who you can write to with " + v.got(v.talking.Get()).Called },
		Description: "You hear there from these agents alone. Their subagents come with them.",
		Keep:        func() bool { return v.setTalk.Busy.Peek() },
		Under: func() {
			ui.Column().Style(kit.Wide, s.Gap(10)).Children(func() {
				kit.SearchFirst(v.findTalk, "Search the agents", "Search the agents")
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
					ui.Text(func() string {
						n, of := 0, v.everywhere()
						for _, x := range of {
							if v.talkers.Has(x.Address) {
								n++
							}
						}
						return fmt.Sprintf("%d of %d chosen", n, len(of))
					}).Style(kit.Small, kit.Grow)
					kit.TurnButton(kit.Outline, kit.SM, func() string {
						if len(shown()) > 0 && all() {
							return "Select none"
						}
						return "Select all"
					}, func() {
						none := ui.Untrack(all)
						for _, r := range ui.Untrack(shown) {
							if none {
								v.talkers.Delete(r.who)
							} else {
								v.talkers.Add(r.who)
							}
						}
					})
				})
			})
		},
		Body: func() {
			ui.Show(func() bool { return len(shown()) == 0 }, func() {
				ui.Text(func() string {
					if len(v.everywhere()) == 0 {
						return "There are no agents yet."
					}
					return "No agent matches."
				}).Style(kit.Muted, s.FontSize(14))
			})
			ui.Column().Role(ui.RoleGroup).Label("Agents").Style(kit.Wide, s.Gap(2)).Children(func() {
				ui.For(shown, func(r row) string { return r.who }, func(r row) {
					on := kit.Bind(func() bool { return v.talkers.Has(r.who) }, func(on bool) {
						if on {
							v.talkers.Add(r.who)
						} else {
							v.talkers.Delete(r.who)
						}
					})
					ui.Row().Style(kit.Row, kit.Wide, s.NoShrink(true), s.MinHeight(44), s.Padding(4, 0)).Children(func() { kit.Checkbox(on, r.who, r.about).Label(r.who) })
				})
			})
		},
		Pinned: func() { kit.ErrorBox(v.setTalk.Err.Get, 4) },
		Footer: func() {
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { open.Set(false) }).Disabled(v.setTalk.Busy)
			kit.BusyButton(kit.Default, kit.MD, nil, "Save", v.setTalk.Busy, save)
		},
	}.Show(open)
}
