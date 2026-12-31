// Package connectors is the services the user connects for their agents, such
// as mail and issues: signing in to each, what each agent may do with it, and
// adding one of their own, a script, once they saw what it can do.
package connectors

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	lua "github.com/guptap504/agentyard/internal/connectors"
)

const whatTheyDo = "Services your agents can use, such as your mail or issues. You sign in here, once, and agentyard makes the calls: no agent gets the sign-in. Each agent can use only what you turn on for it."

// New is the feature.
func New(a *app.App) app.Feature {
	v := &view{a: a, at: ui.NewSignal(""), adding: ui.NewSignal[*core.ConnectorScript](nil), naming: ui.NewSignal(false), name: ui.NewSignal(""), all: app.NewLoad(a, a.Core.Connectors), signing: map[string]*sign{}, letting: a.NewCall(), add: a.NewCall(), create: a.NewCall(),
		editing: ui.NewSignal(""), drafts: map[string]*draft{}, unsaved: ui.NewSet[string](), side: ui.NewSignal(core.Pref[float32](a.Core, sidePref, sideWidth))}
	v.plugins = app.NewLoad(a, func() (core.Plugins, error) { return a.Core.Plugins(v.now.Swap(false)) })
	return app.Feature{Name: "connectors", Overlay: v.overlay, Asks: []app.Request{app.Asked(v.adding), app.Asked(v.naming)},
		Screens: map[app.Kind]app.Screen{app.Connectors: {Title: "Connectors", Header: v.header, Body: v.body}},
		Commands: func() []app.Command {
			out := []app.Command{{ID: "connectors", Group: "agentyard", Title: "Connectors", Words: "services mail gmail github issues sign in mcp tools integrations", Icon: icon.Plug, Run: v.open},
				{ID: "connector-new", Group: "agentyard", Title: "New connector…", Words: "write lua script develop", Icon: icon.Plug, Run: func() { v.open(); v.naming.Set(true) }}}
			for _, x := range v.all.Value.Peek() {
				out = append(out, app.Command{ID: "connector-edit:" + x.Name, Group: "agentyard", Title: "Edit the connector " + kit.Visible(x.Title), Words: x.Name + " lua script", Icon: icon.PencilLine, Run: func() { v.edit(x.Name) }})
			}
			return out
		},
		Keys: v.keys(),
		AgentMenu: func(agent string) []kit.MenuItem {
			if x := a.PeekAgent(agent); x == nil || app.Host(x.Card) != "" {
				return nil
			}
			return []kit.MenuItem{{Text: "Connectors", Run: v.open}}
		},
		Settings: func() {
			kit.Section(icon.Plug, "Connectors", whatTheyDo, func() {
				ui.Row().Style(kit.Row, kit.Wide).Children(func() {
					kit.Button(kit.Outline, kit.SM, nil, "Connectors…", func() {
						a.Settings.Set(false)
						v.open()
					})
				})
			})
		},
		Unsaved: v.unsavedFiles,
		Quit:    v.quit,
	}
}

type view struct {
	a       *app.App
	at      *ui.Signal[string]                // the one that's open
	adding  *ui.Signal[*core.ConnectorScript] // a script to look at before it's added
	naming  *ui.Signal[bool]                  // a new one's name is asked for
	name    *ui.Signal[string]
	all     *app.Load[[]core.Connector]
	plugins *app.Load[core.Plugins] // what people share
	now     atomic.Bool             // its next look is for newer ones, however old the last is
	signing map[string]*sign
	letting *app.Call
	add     *app.Call
	create  *app.Call

	editing *ui.Signal[string] // the one in the editor, "" none
	drafts  map[string]*draft  // by name; they outlive the window
	unsaved *ui.Set[string]
	side    *ui.Signal[float32] // how wide the part to try it in is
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

func (v *view) open() {
	v.editing.Set("")
	v.a.Show(app.View{Kind: app.Connectors})
}

func (v *view) onScreen() bool { return v.a.View.Get().Kind == app.Connectors }

func (v *view) header() {
	ui.DynamicOn(v.editing.Get, func(name string) {
		if name != "" {
			v.editHeader(name)
			return
		}
		ui.Text("Connectors").Role(ui.RoleHeading).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true), s.NoShrink(true))
		ui.Text("services your agents can use").Style(kit.One, kit.Grow, kit.Small)
		kit.Button(kit.Outline, kit.SM, icon.Plus, "New connector…", func() { v.naming.Set(true) })
	})
}

func (v *view) body() {
	ui.Watch(v.onScreen, func(on, _ bool) {
		if on {
			v.all.Reload()
			v.plugins.Reload()
			return
		}
		v.letting.Err.Set("")
		v.add.Err.Set("")
		for _, x := range v.signing { // what's typed is secret: it doesn't stay
			x.key.Set("")
			x.id.Set("")
			x.secret.Set("")
			x.call.Err.Set("")
		}
	})
	ui.Watch(v.plugins.Busy.Get, func(busy, was bool) {
		if was && !busy {
			v.all.Reload()
		}
	}) // some may have a newer one now
	ui.DynamicOn(v.editing.Get, func(name string) {
		if name != "" {
			v.editor(name)
			return
		}
		kit.Page(func() {
			ui.Column().Style(kit.Wide, s.Align(s.Center), s.Padding(24)).Children(func() {
				ui.Column().Style(kit.Wide, s.MaxWidth(768), s.Gap(12)).Children(func() {
					ui.Text(whatTheyDo).Style(kit.Small)
					kit.ErrorBox(func() string { return v.add.Err.Get() + v.letting.Err.Get() })
					v.list()
					v.shared()
				})
			})
		})
	})
}

// overlay is the dialogs: a script to look at before it's added, and the
// name of a new one.
func (v *view) overlay() {
	shown := kit.Bind(func() bool { return v.adding.Get() != nil }, func(on bool) {
		if !on {
			v.adding.Set(nil)
			v.add.Err.Set("")
		}
	})
	kit.Dialog{Title: "Add this connector?", Icon: icon.Plug, Width: 620,
		Description: "It's a script. It can call the hosts below with your sign-in, and nothing else: no files, no programs.",
		Body: func() {
			ui.DynamicOn(v.adding.Get, func(x *core.ConnectorScript) {
				if x != nil {
					v.review(x)
				}
			})
		},
		Pinned: func() {
			kit.ErrorBox(func() string {
				if v.adding.Get() == nil {
					return ""
				}
				return v.add.Err.Get()
			}, 4)
		},
		Footer: func() {
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { shown.Set(false) })
			label := "Add"
			if x := v.adding.Peek(); x != nil && x.Replaces {
				label = "Replace"
			}
			kit.BusyButton(kit.Default, kit.MD, nil, label, v.add.Busy, func() {
				x := v.adding.Peek()
				if x == nil {
					return
				}
				v.add.Run(func() error { return v.a.Core.AddConnector(x.Source) }, func() {
					v.adding.Set(nil)
					v.at.Set(x.Name)
					v.all.Reload()
				})
			})
		},
	}.Show(shown)

	ui.Watch(v.naming.Get, func(on, _ bool) {
		if !on {
			v.name.Set("")
			v.create.Err.Set("")
		}
	})
	make := func() {
		name := strings.TrimSpace(v.name.Peek())
		if name == "" || v.create.Busy.Peek() {
			return
		}
		v.create.Run(func() error { return v.a.Core.NewConnector(name) }, func() {
			v.naming.Set(false)
			v.all.Reload()
			v.edit(name)
		})
	}
	kit.Dialog{Title: "New connector", Icon: icon.Plug, Description: "It starts as a small one that works, for you to change.",
		Body: func() {
			kit.Field{Label: "Name", Hint: "Lower case letters, digits and _. It can't be changed later; what people see can."}.Show(func() {
				kit.TextField(v.name, "Name", "tracker").OnSubmit(make)
			})
		},
		Pinned: func() { kit.ErrorBox(v.create.Err.Get, 4) },
		Footer: func() {
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { v.naming.Set(false) })
			kit.BusyButton(kit.Default, kit.MD, nil, "Create", v.create.Busy, make).Disabled(func() bool { return v.create.Busy.Get() || strings.TrimSpace(v.name.Get()) == "" })
		},
	}.Show(v.naming)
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

// look reads a plugin, for the user to see before they take it.
func (v *view) look(name string) {
	var x *core.ConnectorScript
	v.add.Run(func() (err error) { x, err = v.a.Core.ReadPlugin(name); return err }, func() { v.adding.Set(x) })
}

// shared is the plugins that aren't here.
func (v *view) shared() {
	left := func() []core.Plugin {
		have, all := v.all.Value.Get(), v.plugins.Value.Get().List
		return slices.DeleteFunc(slices.Clone(all), func(p core.Plugin) bool {
			return slices.ContainsFunc(have, func(x core.Connector) bool { return x.Name == p.Name })
		})
	}
	from := func() string { return cmp.Or(v.plugins.Value.Get().From, lua.PluginsRepo) }
	ui.Column().Role(ui.RoleGroup).Label("Plugins").Style(kit.Wide, s.Gap(10), s.Margin(16, 0, 0, 0)).Children(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
			ui.Text("Plugins").Role(ui.RoleHeading).Style(s.FontSize(14), s.FontWeight(s.Semibold), kit.Grow)
			kit.Button(kit.Ghost, kit.SM, icon.FolderOpen, "Add a script…", v.pick).Disabled(v.add.Busy).Tooltip("A .lua file somebody gave you")
			kit.BusyButton(kit.Ghost, kit.SM, icon.RefreshCw, "Look for new ones", v.plugins.Busy, func() {
				v.now.Store(true)
				v.plugins.Reload()
			})
			kit.IconButton(kit.SM, icon.ExternalLink, "The plugins repository", "", func() {
				if at := v.plugins.Value.Peek().From; at == "" || strings.HasPrefix(at, "https://") {
					v.a.OpenLink(cmp.Or(at, lua.PluginsRepo))
				} else {
					v.a.Act("Showing the plugins", func() error { return v.a.Sys.Reveal(at) })
				}
			})
		})
		ui.Text(func() string {
			return "Connectors people share, in " + strings.TrimPrefix(from(), "https://") + ". Adding one copies it here. A newer one is yours when you choose Update, not before."
		}).Style(kit.Small)
		kit.ErrorBox(func() string { return cmp.Or(v.plugins.Err.Get(), v.plugins.Value.Get().Error) }, 4)
		ui.Show(func() bool { return !v.plugins.Ready.Get() && v.plugins.Err.Get() == "" }, func() { kit.Spinner(18) })
		ui.DynamicOn(func() [2]bool {
			return [2]bool{len(left()) > 0, len(v.plugins.Value.Get().List) > 0}
		}, func(has [2]bool) {
			switch {
			case has[0]:
				ui.Column().Style(kit.Wide, bordered).Children(func() {
					ui.For(left, func(x core.Plugin) string {
						b, _ := json.Marshal(x)
						return string(b)
					}, func(x core.Plugin) {
						ui.Row().Style(kit.Row, kit.Wide, s.Gap(12), s.Padding(14, 12, 14, 16)).Children(func() {
							ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
								ui.Text(kit.Visible(x.Title)).Style(s.FontSize(14), s.FontWeight(s.Medium), kit.One)
								ui.Text(kit.Visible(x.About)).Style(kit.Small)
							})
							if x.Newer {
								ui.Text("Needs a newer agentyard").Style(kit.Small)
								return
							}
							kit.Button(kit.Outline, kit.SM, icon.Plus, "Add", func() { v.look(x.Name) }).Label("Add " + x.Title).Disabled(v.add.Busy)
						})
					})
				})
			case has[1]:
				ui.Text("You have all of them.").Style(kit.Small)
			}
		})
	})
}

var bordered = s.Of(s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(12), s.Overflow(s.Clip), s.NoShrink(true))

func (v *view) list() {
	kit.ErrorBox(v.all.Err.Get)
	ui.Show(func() bool { return !v.all.Ready.Get() && v.all.Err.Get() == "" }, func() { kit.Spinner(18) })
	ui.Show(func() bool { return v.all.Ready.Get() && len(v.all.Value.Get()) == 0 }, func() {
		ui.Text("You have none yet. Add a plugin below, or write one.").Style(kit.Muted)
	})
	ui.Column().Style(kit.Wide, s.Dynamic(func() s.Attr {
		if len(v.all.Value.Get()) == 0 {
			return s.Of()
		}
		return bordered
	})).Children(func() {
		ui.For(v.all.Value, func(x core.Connector) string { // made again when its script is another
			b, _ := json.Marshal(x.Connector)
			return fmt.Sprintf("%s\x00%s\x00%s", x.Name, x.Broken, b)
		}, v.one)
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

// one is a connector: a row, which opens and closes all of it under that.
func (v *view) one(x core.Connector) {
	name := x.Name
	isOpen := kit.Bind(func() bool { return v.at.Get() == name }, func(on bool) {
		if on {
			v.at.Set(name)
		} else if v.at.Peek() == name {
			v.at.Set("")
		}
	})
	ui.Column().Role(ui.RoleGroup).Label(x.Title).Style(kit.Wide, s.NoShrink(true), s.Dynamic(func() s.Attr {
		if all := v.all.Value.Get(); len(all) > 0 && all[0].Name != name {
			return s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border))
		}
		return s.Of()
	})).Children(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Padding(0, 12, 0, 0), s.Gap(4), s.Hover(s.Background(kit.AccentHalf))).Children(func() {
			ui.CollapsibleBase(isOpen).Trigger.Label(x.Title).Style(kit.Row, kit.Grow, s.Gap(12), s.Padding(14, 8, 14, 16)).Children(func() {
				ui.DynamicOn(isOpen.Get, func(on bool) {
					ic := icon.ChevronRight
					if on {
						ic = icon.ChevronDown
					}
					ui.Icon(ic).Style(kit.I16, kit.Muted)
				})
				ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
					ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
						ui.Text(kit.Visible(x.Title)).Style(s.FontSize(14), s.FontWeight(s.Medium), kit.One)
						ui.DynamicOn(of(v, name, state), func(st [2]string) {
							if st[1] != "" {
								kit.Badge(tones[st[0]], st[1])
							}
						})
						ui.DynamicOn(of(v, name, func(x core.Connector) string {
							switch {
							case x.Changed:
								return "Your version"
							case !x.Plugin:
								return "Yours"
							}
							return ""
						}), func(whose string) {
							if whose != "" {
								kit.Badge(kit.Neutral, whose)
							}
						})
						ui.Show(func() bool { return v.unsaved.Has(name) }, func() { kit.Badge(kit.Warn, "Unsaved") })
					})
					about := kit.Visible(x.About)
					if x.Broken != "" {
						about = x.Broken
					}
					ui.Text(about).Style(kit.Small)
				})
			})
			ui.Show(of(v, name, func(x core.Connector) bool { return x.Update }), func() {
				kit.Button(kit.Outline, kit.SM, icon.Download, "Update", func() { v.look(name) }).Label("Update " + x.Title).Disabled(v.add.Busy)
			})
			kit.IconButton(kit.SM, icon.Trash2, "Remove "+x.Title, "", func() { v.remove(x) })
			kit.Button(kit.Outline, kit.SM, icon.PencilLine, "Edit", func() { v.edit(name) }).Label("Edit " + x.Title)
		})
		ui.Show(isOpen.Get, func() {
			ui.Column().Style(kit.Wide, s.Gap(16), s.Padding(4, 16, 18, 44)).Children(func() {
				if x.Broken != "" {
					ui.Text("Agents can't use it until its script is right. Edit shows where the mistake is.").Style(kit.Small)
					return
				}
				v.steps(x)
				v.signIn(name)
				v.agents(name)
				does(x.Connector)
			})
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
	body := "Its script and your sign-in are deleted here, and no agent can use it any more."
	if x.Plugin {
		body = "Your sign-in is deleted here, and no agent can use it any more. You can add it again from the plugins."
	}
	if x.Changed {
		body += " What you changed in it is lost."
	}
	v.confirm(x, app.Confirm{Title: "Remove " + x.Title + "?", Body: body, Action: "Remove", Danger: true}, v.a.Core.RemoveConnector)
}

func (v *view) goBack(x core.Connector) {
	v.confirm(x, app.Confirm{Title: "Go back to the plugin's " + x.Title + "?", Body: "Your version of its script is deleted, and the plugin's newest is used. Your sign-in and what agents may do stay.", Action: "Go back", Danger: true}, v.a.Core.RestoreConnector)
}

func (v *view) confirm(x core.Connector, q app.Confirm, do func(name string) error) {
	q.Run = func() {
		v.letting.Run(func() error { return do(x.Name) }, func() {
			v.forget(x.Name)
			v.all.Reload()
		})
	}
	v.a.Confirm(q)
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

// setup is the script's own words on what to do first.
func (v *view) setup(text func() string) ui.Element {
	return markdown.View(func() string { return code.Text(text()) }, &markdown.Options{
		// No LoadImage: a picture from the network would tell the script's
		// writer that this was read.
		LinkColor: func(string) (s.Color, bool) { return kit.Sky, true },
		OnLink:    func(url string) bool { v.a.OpenLink(url); return true },
	}).Style(kit.Wide, s.FontSize(13))
}

// steps shows setup: open until the user is signed in, and there after.
func (v *view) steps(x core.Connector) {
	if x.Setup == "" {
		return
	}
	open := ui.NewSignal(!x.Signed)
	ui.Watch(of(v, x.Name, func(x core.Connector) bool { return x.Signed }), func(in, was bool) {
		if in != was {
			open.Set(!in)
		}
	})
	ui.Column().Style(kit.Wide, s.Gap(8)).Children(func() {
		ui.CollapsibleBase(open).Trigger.Label("How to set it up").Style(kit.Row, s.Gap(6), s.Radius(6), s.AlignSelf(s.Start), s.Hover(s.Underline(true))).Children(func() {
			ui.DynamicOn(open.Get, func(on bool) {
				ui.Icon(map[bool]*ui.SVG{true: icon.ChevronDown, false: icon.ChevronRight}[on]).Style(kit.I14, kit.Muted)
			})
			ui.Text("How to set it up").Style(s.FontSize(14), s.FontWeight(s.Medium))
		})
		ui.Show(open.Get, func() { v.setup(func() string { return x.Setup }) })
	})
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
	if x.Setup != "" {
		kit.Section(nil, "How to set it up", "", func() { v.setup(func() string { return x.Setup }) })
	}
}
