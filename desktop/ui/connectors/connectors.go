// Package connectors is the services the user connects for their agents, such
// as mail and issues: signing in to each, what each agent may do with it, and
// adding one of their own, a script, once they saw what it can do.
package connectors

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	lua "github.com/guptap504/agentyard/internal/connectors"
)

const (
	howTo      = "https://github.com/guptap504/agentyard/wiki/Connectors"
	howGoogle  = howTo + "#gmail"
	whatTheyDo = "Services your agents can use, such as your mail or issues. You sign in here, once, and agentyard makes the calls: no agent gets the sign-in. Each agent can use only what you turn on for it."
)

// New is the feature.
func New(a *app.App) app.Feature {
	v := &view{a: a, at: ui.NewSignal(""), adding: ui.NewSignal[*core.ConnectorScript](nil), all: app.NewLoad(a, a.Core.Connectors), signing: map[string]*sign{}, letting: a.NewCall(), add: a.NewCall()}
	return app.Feature{Name: "connectors", Overlay: v.dialog,
		Commands: func() []app.Command {
			return []app.Command{{ID: "connectors", Group: "agentyard", Title: "Connectors…", Words: "services mail gmail github issues sign in mcp tools integrations lua", Icon: icon.Plug, Run: v.open}}
		},
		AgentMenu: func(agent string) []kit.MenuItem {
			if x := a.PeekAgent(agent); x == nil || app.Host(x.Card) != "" {
				return nil
			}
			return []kit.MenuItem{{Text: "Connectors…", Run: v.open}}
		},
		Settings: func() {
			kit.Section(icon.Plug, "Connectors", whatTheyDo, func() {
				ui.Row().Style(kit.Row, kit.Wide).Children(func() {
					kit.Button(kit.Outline, kit.SM, nil, "Connectors…", func() {
						a.Settings.Set(false) // one dialog at a time
						v.open()
					})
				})
			})
		},
	}
}

type view struct {
	a       *app.App
	at      *ui.Signal[string]                // the one that's open
	adding  *ui.Signal[*core.ConnectorScript] // a script to look at before it's added
	all     *app.Load[[]core.Connector]
	signing map[string]*sign
	letting *app.Call
	add     *app.Call
}

// sign is what's typed to sign in to one, and how that goes.
type sign struct {
	key, id, secret *ui.Signal[string]
	call            *app.Call
}

func (v *view) sign(name string) *sign {
	if v.signing[name] == nil {
		v.signing[name] = &sign{key: ui.NewSignal(""), id: ui.NewSignal(""), secret: ui.NewSignal(""), call: v.a.NewCall()}
	}
	return v.signing[name]
}

func (v *view) open() { v.a.Connectors.Set(true) }

func (v *view) dialog() {
	ui.Watch(v.a.Connectors.Get, func(on, _ bool) {
		if on {
			v.all.Reload()
			return
		}
		v.adding.Set(nil)
		v.letting.Err.Set("")
		v.add.Err.Set("")
		for _, x := range v.signing { // what's typed is secret: it doesn't stay
			x.key.Set("")
			x.id.Set("")
			x.secret.Set("")
			x.call.Err.Set("")
		}
	})
	kit.Dialog{Title: "Connectors", Icon: icon.Plug, Width: 680,
		TitleOf: func() string {
			if v.adding.Get() != nil {
				return "Add this connector?"
			}
			return "Connectors"
		},
		DescriptionOf: func() string {
			if v.adding.Get() != nil {
				return "It's a script. It can call the hosts below with your sign-in, and nothing else: no files, no programs."
			}
			return whatTheyDo
		},
		Body: func() {
			ui.DynamicOn(v.adding.Get, func(x *core.ConnectorScript) {
				if x != nil {
					v.review(x)
				} else {
					v.list()
				}
			})
		},
		Pinned: func() {
			kit.ErrorBox(func() string { return v.add.Err.Get() + v.letting.Err.Get() }, 4)
		},
		Footer: func() {
			ui.DynamicOn(v.adding.Get, func(x *core.ConnectorScript) {
				if x == nil {
					kit.Button(kit.Outline, kit.MD, icon.FolderOpen, "Add a script…", v.pick)
					ui.Spacer()
					kit.Button(kit.Default, kit.MD, nil, "Done", func() { v.a.Connectors.Set(false) })
					return
				}
				kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { v.adding.Set(nil); v.add.Err.Set("") })
				kit.BusyButton(kit.Default, kit.MD, nil, "Add", v.add.Busy, func() {
					v.add.Run(func() error { return v.a.Core.AddConnector(x.Source) }, func() {
						v.adding.Set(nil)
						v.at.Set(x.Name)
						v.all.Reload()
					})
				})
			})
		},
	}.Show(v.a.Connectors)
}

// pick asks for a script, and reads what it declares.
func (v *view) pick() {
	var x *core.ConnectorScript
	v.add.Run(func() error {
		files, err := v.a.Sys.PickFiles("A connector, a .lua file", "", false)
		if err != nil || len(files) == 0 {
			return err
		}
		x, err = v.a.Core.ReadConnector(files[0])
		return err
	}, func() { v.adding.Set(x) })
}

func (v *view) list() {
	kit.ErrorBox(v.all.Err.Get)
	ui.Show(func() bool { return !v.all.Ready.Get() && v.all.Err.Get() == "" }, func() { kit.Spinner(18) })
	names := func() string {
		var out []string
		for _, x := range v.all.Value.Get() {
			out = append(out, x.Name)
		}
		return strings.Join(out, " ")
	}
	ui.DynamicOn(names, func(all string) {
		for _, name := range strings.Fields(all) {
			v.one(name)
		}
	})
}

// of follows a part of the connector name.
func of[T comparable](v *view, name string, get func(core.Connector) T) func() T {
	m := ui.NewMemo(func() (zero T) {
		all := v.all.Value.Get()
		if i := slices.IndexFunc(all, func(x core.Connector) bool { return x.Name == name }); i >= 0 {
			return get(all[i])
		}
		return zero
	})
	return m.Get
}

func (v *view) peek(name string) core.Connector {
	all := v.all.Value.Peek()
	if i := slices.IndexFunc(all, func(x core.Connector) bool { return x.Name == name }); i >= 0 {
		return all[i]
	}
	return core.Connector{}
}

// one is a connector: a line, and all of it under that while it's open.
func (v *view) one(name string) {
	x := v.peek(name)
	isOpen := func() bool { return v.at.Get() == name }
	kit.Card(func() {
		ui.Column().Role(ui.RoleGroup).Label(x.Title).Style(kit.Wide, s.Gap(16)).Children(func() {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(12)).Children(func() {
				ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
					ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
						ui.Text(x.Title).Style(s.FontSize(14), s.FontWeight(s.Medium), kit.One)
						ui.DynamicOn(of(v, name, state), func(st [2]string) {
							if st[1] != "" {
								kit.Badge(tones[st[0]], st[1])
							}
						})
					})
					ui.Text(of(v, name, func(x core.Connector) string {
						if x.Broken != "" {
							return x.Broken
						}
						return x.About
					})).Style(kit.Small)
				})
				if x.Broken == "" {
					kit.TurnButton(kit.Outline, kit.SM, func() string {
						if isOpen() {
							return "Hide"
						}
						return "Set up"
					}, func() {
						if v.at.Peek() == name {
							v.at.Set("")
						} else {
							v.at.Set(name)
						}
					}).Label("Set up " + x.Title)
				}
				if x.Own {
					kit.IconButton(kit.SM, icon.Trash2, "Remove "+x.Title, "", func() { v.remove(x) })
				}
			})
			if x.Broken == "" {
				ui.Show(isOpen, func() {
					v.signIn(name)
					v.agents(name)
					does(x.Connector)
				})
			}
		})
	})
}

var tones = map[string]kit.Tone{"ok": kit.Good, "warn": kit.Warn, "": kit.Neutral}

func state(x core.Connector) [2]string {
	switch {
	case x.Broken != "":
		return [2]string{"warn", "Can't be used"}
	case x.Sign.Kind == lua.SignNone:
		return [2]string{}
	case x.Signed:
		return [2]string{"ok", "Signed in"}
	case x.Signing:
		return [2]string{"", "Signing in"}
	case x.Error != "":
		return [2]string{"warn", "Sign in again"}
	}
	return [2]string{"", "Not signed in"}
}

func (v *view) remove(x core.Connector) {
	v.a.Confirm(app.Confirm{Title: "Remove " + x.Title + "?", Body: "Its script and your sign-in are deleted here, and no agent can use it any more.", Action: "Remove", Danger: true, Run: func() {
		v.letting.Run(func() error { return v.a.Core.RemoveConnector(x.Name) }, v.all.Reload)
	}})
}

func (v *view) signIn(name string) {
	x, at := v.peek(name), v.sign(name)
	if x.Sign.Kind == lua.SignNone {
		return
	}
	run := func(fn func() error) {
		at.call.Run(fn, func() {
			at.key.Set("")
			at.id.Set("")
			at.secret.Set("")
			v.all.Reload()
		})
		v.all.Reload()
	}
	out := func() { v.letting.Run(func() error { return v.a.Core.SignOutConnector(name) }, v.all.Reload) }
	kit.Section(nil, "Sign-in", "", func() {
		type is struct{ signed, app bool }
		ui.DynamicOn(of(v, name, func(x core.Connector) is { return is{x.Signed, x.App} }), func(now is) {
			if now.signed {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
					ui.Text("You're signed in. The sign-in stays on this computer, in agentyard's folder.").Style(kit.Small, kit.Grow)
					kit.Button(kit.Outline, kit.SM, nil, "Sign out", out).Disabled(v.letting.Busy)
				})
				return
			}
			if x.Sign.Help != "" {
				help(v.a, x.Sign.Help)
			}
			if x.Sign.Kind == lua.SignKey {
				kit.Field{Label: "Key"}.Show(func() {
					ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
						ui.Column().Style(kit.Grow).Children(func() { kit.TextField(at.key, "Key", "").Password(true) })
						kit.BusyButton(kit.Default, kit.MD, nil, "Save", at.call.Busy, func() {
							key := at.key.Peek()
							run(func() error { return v.a.Core.SetConnectorKey(name, key) })
						}).Disabled(func() bool { return at.call.Busy.Get() || strings.TrimSpace(at.key.Get()) == "" })
					})
				})
				kit.ErrorBox(at.call.Err.Get, 4)
				return
			}
			if x.Sign.Google {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
					ui.Text("Google wants you to make an app of your own for this, once. It costs nothing, and it's only yours, so nobody has to approve it.").Style(kit.Small, kit.Grow)
					kit.Button(kit.Outline, kit.SM, icon.ExternalLink, "Show me how", func() { v.a.OpenLink(howGoogle) })
				})
			}
			kit.Field{Label: "Client ID", HintOf: func() string {
				if now.app && at.id.Get() == "" {
					return "Empty: the one you used last."
				}
				return ""
			}}.Show(func() { kit.TextField(at.id, "Client ID", "") })
			kit.Field{Label: "Client secret"}.Show(func() { kit.TextField(at.secret, "Client secret", "").Password(true) })
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
				if x.Sign.Google {
					kit.Button(kit.Outline, kit.MD, icon.FolderOpen, "From the file Google gave…", func() { v.client(at) }).Disabled(at.call.Busy)
				}
				ui.Spacer()
				ui.Show(at.call.Busy.Get, func() {
					ui.Text("Go on in your browser.").Style(kit.Small)
					kit.Button(kit.Ghost, kit.MD, nil, "Stop", out)
				})
				kit.BusyButton(kit.Default, kit.MD, nil, "Sign in", at.call.Busy, func() {
					id, secret := at.id.Peek(), at.secret.Peek()
					run(func() error { return v.a.Core.SignInConnector(name, id, secret) })
				}).Disabled(func() bool { return at.call.Busy.Get() || strings.TrimSpace(at.id.Get()) == "" && !now.app })
			})
			kit.ErrorBox(func() string {
				if e := at.call.Err.Get(); e != "" || at.call.Busy.Get() {
					return e
				}
				return of(v, name, func(x core.Connector) string { return x.Error })()
			}, 4)
		})
	})
}

// client fills in the app's ID and secret from the file.
func (v *view) client(at *sign) {
	var id, secret string
	at.call.Run(func() error {
		files, err := v.a.Sys.PickFiles("The file Google gave: client_secret_….json", "", false)
		if err != nil || len(files) == 0 {
			return err
		}
		id, secret, err = v.a.Core.ReadClient(files[0])
		return err
	}, func() {
		if id != "" {
			at.id.Set(id)
			at.secret.Set(secret)
		}
	})
}

// help is a script's words on where to get the key. Its links open, with
// where they go in sight.
func help(a *app.App, text string) {
	ui.Text(text).Style(kit.Small, kit.Wide).Selectable()
	for w := range strings.FieldsSeq(text) {
		w = strings.TrimRight(w, ".,;:)")
		if strings.HasPrefix(w, "https://") {
			ui.Row().Style(kit.Row).Children(func() {
				kit.Button(kit.Outline, kit.SM, icon.ExternalLink, w, func() { a.OpenLink(w) })
			})
		}
	}
}

// agents is what each of this computer's may do with it.
func (v *view) agents(name string) {
	x := v.peek(name)
	writes := slices.ContainsFunc(x.Tools, func(t lua.Tool) bool { return t.Write })
	kit.Section(nil, "Agents", "It applies at once; nothing has to restart.", func() {
		here := func() string {
			var out []string
			for _, x := range v.a.Snap.Get().Agents {
				if app.Host(x.Card) == "" {
					out = append(out, x.Address)
				}
			}
			slices.Sort(out)
			return strings.Join(out, " ")
		}
		ui.DynamicOn(here, func(all string) {
			if all == "" {
				ui.Text("There are no agents on this computer yet.").Style(kit.Small)
			}
			for _, agent := range strings.Fields(all) {
				may := kit.Bind(of(v, name, func(x core.Connector) string { return string(x.Access[agent]) }), func(to string) {
					v.letting.Run(func() error { return v.a.Core.LetUse(name, agent, to) }, v.all.Reload)
				})
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(12)).Children(func() {
					ui.Text(agent).Style(kit.Grow, kit.One, s.FontSize(14))
					ui.Column().Style(s.Width(260)).Children(func() {
						kit.Select(may, agent+" may", func() []kit.Option {
							out := []kit.Option{{Value: string(lua.None), Label: "Nothing"}, {Value: string(lua.Read), Label: "Read only"}}
							if writes {
								out = append(out, kit.Option{Value: string(lua.Ask), Label: "Read, and ask me to change", Detail: "You see exactly what it would do, and say yes or no."},
									kit.Option{Value: string(lua.Write), Label: "Everything, without asking"})
							}
							return out
						})
					})
				})
			}
		})
		if slices.ContainsFunc(v.a.Snap.Peek().Agents, func(x core.Agent) bool { return app.Host(x.Card) != "" }) {
			ui.Text("Agents on other machines can't use connectors yet.").Style(kit.Small)
		}
	})
}

// does is what it can do and where.
func does(x lua.Connector) {
	kit.Section(nil, "What it can do", "", func() {
		for _, t := range x.Tools {
			ui.Row().Style(s.Align(s.Start), kit.Wide, s.Gap(12)).Children(func() {
				ui.Column().Style(s.Width(76), s.NoShrink(true), s.Align(s.Start)).Children(func() {
					if t.Write {
						kit.Badge(kit.Warn, "Changes")
					} else {
						kit.Badge(kit.Neutral, "Reads")
					}
				})
				ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
					ui.Text(t.Name).Style(kit.Mono, s.FontSize(12))
					about := kit.Visible(t.About)
					if t.Posts && !t.Write {
						about += " (Its script says that it only reads, though it sends with POST.)"
					}
					ui.Text(about).Style(kit.Small)
				})
			})
		}
		ui.Text("It calls " + strings.Join(x.Hosts, ", ") + where(x.Sign) + ".").Style(kit.Small).Selectable()
	})
}

func where(sg lua.Sign) string {
	if sg.Kind != lua.SignOAuth {
		return ""
	}
	host := func(u string) string { return strings.SplitN(strings.TrimPrefix(u, "https://"), "/", 2)[0] }
	return ", and signs in at " + host(sg.Authorize) + " and " + host(sg.Token)
}

// review shows a script before it's added.
func (v *view) review(x *core.ConnectorScript) {
	ui.Column().Style(kit.Wide, s.Gap(2)).Children(func() {
		ui.Text(x.Title).Style(s.FontSize(14), s.FontWeight(s.Medium))
		if x.About != "" {
			ui.Text(x.About).Style(kit.Small)
		}
	})
	if x.Replaces {
		kit.Note(kit.Warn, icon.AlertTriangle, "It replaces the connector "+x.Name+" you have", "Agents that may use that one may use this one.")
	}
	does(x.Connector)
}
