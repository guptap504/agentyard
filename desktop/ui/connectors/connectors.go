// Package connectors is the services the user connects for their agents, such
// as mail and issues: signing in to each, what each agent may do with it, and
// the plugins they're made of: scripts, each added once the user saw what it
// can do. One plugin is as many connectors as the user has logins for it.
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

const whatTheyDo = "Services your agents can use, such as your mail or issues. You sign in here, once, and agentyard makes the calls: no agent gets the sign-in. Each agent can use only what you turn on for it. With several logins at one service, make a connector for each."

// New is the feature.
func New(a *app.App) app.Feature {
	v := &view{a: a, at: ui.NewSignal(""), adding: ui.NewSignal[*core.ConnectorScript](nil), naming: ui.NewSignal(false), name: ui.NewSignal(""), called: ui.NewSignal(""), calling: ui.NewSignal[*calling](nil), call: a.NewCall(), all: app.NewLoad(a, a.Core.Connectors), signing: map[string]*sign{}, letting: a.NewCall(), add: a.NewCall(), create: a.NewCall(),
		editing: ui.NewSignal(""), drafts: map[string]*draft{}, unsaved: ui.NewSet[string](), side: ui.NewSignal(core.Pref[float32](a.Core, sidePref, sideWidth))}
	v.plugins = app.NewLoad(a, func() (core.Plugins, error) { return a.Core.Plugins(v.now.Swap(false)) })
	return app.Feature{Name: "connectors", Overlay: v.overlay, Asks: []app.Request{app.Asked(v.adding), app.Asked(v.naming), app.Asked(v.calling)},
		Screens: map[app.Kind]app.Screen{app.Connectors: {Title: "Connectors", Header: v.header, Body: v.body}},
		Commands: func() []app.Command {
			out := []app.Command{{ID: "connectors", Group: "agentyard", Title: "Connectors", Words: "services mail gmail github issues sign in mcp tools integrations", Icon: icon.Plug, Run: v.open},
				{ID: "connector-new", Group: "agentyard", Title: "Write a plugin…", Words: "new connector lua script develop", Icon: icon.Plug, Run: func() { v.open(); v.naming.Set(true) }}}
			for _, x := range v.all.Value.Peek().Plugins {
				out = append(out, app.Command{ID: "connector-edit:" + x.Name, Group: "agentyard", Title: "Edit the plugin " + kit.Visible(x.Title), Words: x.Name + " connector lua script", Icon: icon.PencilLine, Run: func() { v.edit(x.Name) }})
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
	at      *ui.Signal[string]                // the ID of the one that's open
	adding  *ui.Signal[*core.ConnectorScript] // a script to look at before it's added
	naming  *ui.Signal[bool]                  // a new one's name is asked for
	name    *ui.Signal[string]
	calling *ui.Signal[*calling] // a connector's name is asked for
	called  *ui.Signal[string]   // what's typed there, or as a plugin is added
	call    *app.Call
	all     *app.Load[core.Connectors]
	plugins *app.Load[core.Plugins] // what people share
	goTo    string                  // the ID of one to scroll to
	now     atomic.Bool             // its next look is for newer ones, however old the last is
	signing map[string]*sign        // by ID
	letting *app.Call
	add     *app.Call
	create  *app.Call

	editing *ui.Signal[string] // the plugin in the editor, "" none
	drafts  map[string]*draft  // by name; they outlive the window
	unsaved *ui.Set[string]
	side    *ui.Signal[float32] // how wide the part to try it in is
}

// calling is a connector that gets a name: another of plugin, or the one id.
type calling struct{ plugin, title, id, was string }

// sign is what's typed to sign in to one, and how that goes.
type sign struct {
	key, id, secret *ui.Signal[string]
	call            *app.Call
}

func (v *view) sign(id string) *sign {
	if v.signing[id] == nil {
		v.signing[id] = &sign{key: ui.NewSignal(""), id: ui.NewSignal(""), secret: ui.NewSignal(""), call: v.a.NewCall()}
	}
	return v.signing[id]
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
		kit.Button(kit.Outline, kit.SM, icon.Plus, "Write a plugin…", func() { v.naming.Set(true) })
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
					v.scripts()
				})
			})
		})
	})
}

// overlay is the dialogs: a script to look at before it's added, the name of
// a new one, and a connector's.
func (v *view) overlay() {
	shown := kit.Bind(func() bool { return v.adding.Get() != nil }, func(on bool) {
		if !on {
			v.adding.Set(nil)
			v.add.Err.Set("")
			v.called.Set("")
		}
	})
	take := func() {
		x, called := v.adding.Peek(), strings.TrimSpace(v.called.Peek())
		if x == nil || v.add.Busy.Peek() || !x.Replaces && called == "" {
			return
		}
		if x.Replaces {
			called = "" // it's the same connectors'
		}
		var id string
		v.add.Run(func() (err error) { id, err = v.a.Core.AddPlugin(x.Source, called); return err }, func() {
			v.adding.Set(nil)
			v.called.Set("")
			v.all.Reload()
			if id != "" {
				v.show(id)
			}
		})
	}
	kit.Dialog{Title: "Add this plugin?", Icon: icon.Plug, Width: 620,
		Description: "It's a script. It can call the hosts below with your sign-in, and nothing else: no files, no programs.",
		Body: func() {
			ui.DynamicOn(v.adding.Get, func(x *core.ConnectorScript) {
				if x != nil {
					v.review(x, take)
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
			kit.BusyButton(kit.Default, kit.MD, nil, label, v.add.Busy, take).Disabled(func() bool {
				x := v.adding.Get()
				return v.add.Busy.Get() || x == nil || !x.Replaces && strings.TrimSpace(v.called.Get()) == ""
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
		v.create.Run(func() error { return v.a.Core.NewPlugin(name) }, func() {
			v.naming.Set(false)
			v.all.Reload()
			v.edit(name)
		})
	}
	kit.Dialog{Title: "Write a plugin", Icon: icon.Plug, Description: "It starts as a small one that works, for you to change, with a connector to try it.",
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

	asked := kit.Bind(func() bool { return v.calling.Get() != nil }, func(on bool) {
		if !on {
			v.calling.Set(nil)
			v.called.Set("")
			v.call.Err.Set("")
		}
	})
	title := func() string {
		switch x := v.calling.Get(); {
		case x == nil:
			return "Connector"
		case x.id != "":
			return "Rename " + x.was
		default:
			return "Add a connector for " + x.title
		}
	}
	done := func() {
		x, called := v.calling.Peek(), strings.TrimSpace(v.called.Peek())
		if x == nil || called == "" || v.call.Busy.Peek() {
			return
		}
		id := x.id
		v.call.Run(func() (err error) {
			if x.id != "" {
				return v.a.Core.RenameConnector(x.id, called)
			}
			id, err = v.a.Core.MakeConnector(x.plugin, called)
			return err
		}, func() {
			asked.Set(false)
			v.all.Reload()
			if x.id == "" {
				v.editing.Set("")
				v.show(id)
			}
		})
	}
	kit.Dialog{Title: "Connector", TitleOf: title, Icon: icon.Plug,
		Body: func() {
			hint := "Its login and its agents are its own."
			if v.calling.Peek() != nil && v.calling.Peek().id != "" {
				hint = "Its login and its agents stay. Agents see the new name the next time they look."
			}
			v.callField(hint, done)
		},
		Pinned: func() { kit.ErrorBox(v.call.Err.Get, 4) },
		Footer: func() {
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { asked.Set(false) })
			word := "Add"
			if x := v.calling.Peek(); x != nil && x.id != "" {
				word = "Rename"
			}
			kit.BusyButton(kit.Default, kit.MD, nil, word, v.call.Busy, done).Disabled(func() bool { return v.call.Busy.Get() || strings.TrimSpace(v.called.Get()) == "" })
		},
	}.Show(asked)
}

// callField is where a connector gets its name.
func (v *view) callField(hint string, done func()) {
	kit.Field{Label: "Name", Hint: "What you and your agents call it. " + hint}.Show(func() {
		kit.TextField(v.called, "Name", "Work mail").OnSubmit(done)
	})
}

// show opens a connector's row, once it's there, and scrolls to it.
func (v *view) show(id string) {
	v.at.Set(id)
	v.goTo = id
}

// free is what a plugin's connector is named unless the user says: after the
// service, but for a second one.
func (v *view) free(title string) string {
	if slices.ContainsFunc(v.all.Value.Peek().All, func(x core.Connector) bool { return strings.EqualFold(x.Called, title) }) {
		return ""
	}
	return title
}

// another asks for the name of one more connector of a plugin.
func (v *view) another(plugin, title string) {
	v.called.Set(v.free(title))
	v.calling.Set(&calling{plugin: plugin, title: title})
}

// users are the connectors of a plugin.
func (v *view) users(plugin string) []core.Connector {
	return slices.DeleteFunc(slices.Clone(v.all.Value.Get().All), func(x core.Connector) bool { return x.Name != plugin })
}

// names is "A, B and C".
func names(l []string) string {
	if len(l) < 2 {
		return strings.Join(l, "")
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

// pick asks for a script, and reads what it declares.
func (v *view) pick() {
	var x *core.ConnectorScript
	v.add.Run(func() error {
		files, err := v.a.Sys.PickFiles("A plugin, a .lua file", "", false)
		if err != nil || len(files) == 0 {
			return err
		}
		x, err = v.a.Core.ReadConnector(files[0])
		return err
	}, func() { v.ask(x) })
}

func (v *view) ask(x *core.ConnectorScript) {
	if x != nil && !x.Replaces {
		v.called.Set(v.free(x.Title))
	}
	v.adding.Set(x)
}

// look reads a plugin, for the user to see before they take it.
func (v *view) look(name string) {
	var x *core.ConnectorScript
	v.add.Run(func() (err error) { x, err = v.a.Core.ReadPlugin(name); return err }, func() { v.ask(x) })
}

// left is the shared plugins that aren't here.
func (v *view) left() []core.Plugin {
	have, all := v.all.Value.Get().Plugins, v.plugins.Value.Get().List
	return slices.DeleteFunc(slices.Clone(all), func(p core.Plugin) bool {
		return slices.ContainsFunc(have, func(x core.ConnectorPlugin) bool { return x.Name == p.Name })
	})
}

// scripts is the plugins: those that are here, then the others.
func (v *view) scripts() {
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
			return "What connectors are made of. People share them in " + strings.TrimPrefix(from(), "https://") + "; adding one copies it here. A newer one is yours when you choose Update, not before."
		}).Style(kit.Small)
		kit.ErrorBox(func() string { return cmp.Or(v.plugins.Err.Get(), v.plugins.Value.Get().Error) }, 4)
		ui.Show(func() bool { return !v.plugins.Ready.Get() && v.plugins.Err.Get() == "" }, func() { kit.Spinner(18) })
		ui.Show(func() bool { return len(v.left())+len(v.all.Value.Get().Plugins) > 0 }, func() {
			ui.Column().Style(kit.Wide, bordered).Children(func() {
				ui.For(func() []core.ConnectorPlugin { return v.all.Value.Get().Plugins }, func(x core.ConnectorPlugin) string {
					b, _ := json.Marshal(x)
					return string(b)
				}, v.here)
				ui.For(v.left, func(x core.Plugin) string {
					b, _ := json.Marshal(x)
					return string(b)
				}, func(x core.Plugin) {
					v.plugin(x.Name, x.Title, func() { ui.Text(kit.Visible(x.About)).Style(kit.Small) }, nil, func() {
						if x.Newer {
							ui.Text("Needs a newer agentyard").Style(kit.Small)
							return
						}
						kit.Button(kit.Outline, kit.SM, icon.Plus, "Add", func() { v.look(x.Name) }).Label("Add " + x.Title).Disabled(v.add.Busy)
					})
				})
			})
		})
	})
}

// plugin is a row with one: its title and badges, its text, and its buttons.
func (v *view) plugin(name, title string, text, badges, buttons func()) {
	ui.Row().Role(ui.RoleGroup).Label("The plugin "+title).Style(kit.Row, kit.Wide, s.NoShrink(true), s.Gap(8), s.Padding(14, 12, 14, 16), s.Dynamic(func() s.Attr {
		here, there := v.all.Value.Get().Plugins, v.left()
		if len(here) > 0 && here[0].Name == name || len(here) == 0 && len(there) > 0 && there[0].Name == name {
			return s.Of()
		}
		return s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border))
	})).Children(func() {
		ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
			ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
				ui.Text(kit.Visible(title)).Style(s.FontSize(14), s.FontWeight(s.Medium), kit.One)
				if badges != nil {
					badges()
				}
			})
			text()
		})
		buttons()
	})
}

// here is a plugin that's on this computer.
func (v *view) here(x core.ConnectorPlugin) {
	v.plugin(x.Name, x.Title, func() {
		if x.Broken != "" {
			ui.Text(x.Broken).Style(kit.Small)
			return
		}
		ui.Text(kit.Visible(x.About)).Style(kit.Small)
		used := "No connector uses it"
		if len(x.Used) > 0 {
			used = "Used by " + names(x.Used)
		}
		ui.Text(used).Style(kit.Small)
	}, func() {
		switch {
		case x.Changed:
			kit.Badge(kit.Neutral, "Your version")
		case !x.Plugin:
			kit.Badge(kit.Neutral, "Yours")
		}
		if x.Broken != "" {
			kit.Badge(kit.Warn, "Can't be used")
		}
		ui.Show(func() bool { return v.unsaved.Has(x.Name) }, func() { kit.Badge(kit.Warn, "Unsaved") })
	}, func() {
		if x.Update {
			kit.Button(kit.Outline, kit.SM, icon.Download, "Update", func() { v.look(x.Name) }).Label("Update " + x.Title).Disabled(v.add.Busy)
		}
		kit.IconButton(kit.SM, icon.Trash2, "Remove the plugin "+x.Title, "", func() { v.removePlugin(x) })
		kit.Button(kit.Outline, kit.SM, icon.PencilLine, "Edit", func() { v.edit(x.Name) }).Label("Edit " + x.Title)
		if x.Broken == "" {
			word := "Add"
			if len(x.Used) > 0 {
				word = "Add another"
			}
			kit.Button(kit.Outline, kit.SM, icon.Plus, word, func() { v.another(x.Name, x.Title) }).Label(word + " " + x.Title)
		}
	})
}

var bordered = s.Of(s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(12), s.Overflow(s.Clip), s.NoShrink(true))

func (v *view) list() {
	kit.ErrorBox(v.all.Err.Get)
	ui.Show(func() bool { return !v.all.Ready.Get() && v.all.Err.Get() == "" }, func() { kit.Spinner(18) })
	all := func() []core.Connector { return v.all.Value.Get().All }
	ui.Show(func() bool { return v.all.Ready.Get() && len(all()) == 0 }, func() {
		ui.Text("You have none yet. Add one from a plugin below.").Style(kit.Muted)
	})
	ui.Column().Style(kit.Wide, s.Dynamic(func() s.Attr {
		if len(all()) == 0 {
			return s.Of()
		}
		return bordered
	})).Children(func() {
		ui.For(all, func(x core.Connector) string { // made again when its script is another
			b, _ := json.Marshal(x.Connector)
			return fmt.Sprintf("%s\x00%s\x00%s\x00%s", x.ID, x.Called, x.Broken, b)
		}, v.one)
	})
}

// of follows a part of the connector id.
func of[T comparable](v *view, id string, get func(core.Connector) T) func() T {
	m := ui.NewMemo(func() (zero T) {
		all := v.all.Value.Get().All
		if i := slices.IndexFunc(all, func(x core.Connector) bool { return x.ID == id }); i >= 0 {
			return get(all[i])
		}
		return zero
	})
	return m.Get
}

func (v *view) peek(id string) core.Connector {
	all := v.all.Value.Peek().All
	if i := slices.IndexFunc(all, func(x core.Connector) bool { return x.ID == id }); i >= 0 {
		return all[i]
	}
	return core.Connector{}
}

func (v *view) peekPlugin(name string) core.ConnectorPlugin {
	all := v.all.Value.Peek().Plugins
	if i := slices.IndexFunc(all, func(x core.ConnectorPlugin) bool { return x.Name == name }); i >= 0 {
		return all[i]
	}
	return core.ConnectorPlugin{}
}

// one is a connector: a row, which opens and closes all of it under that.
func (v *view) one(x core.Connector) {
	id := x.ID
	isOpen := kit.Bind(func() bool { return v.at.Get() == id }, func(on bool) {
		if on {
			v.at.Set(id)
		} else if v.at.Peek() == id {
			v.at.Set("")
		}
	})
	row := ui.Column().Role(ui.RoleGroup).Label(x.Called).Style(kit.Wide, s.NoShrink(true), s.Dynamic(func() s.Attr {
		if all := v.all.Value.Get().All; len(all) > 0 && all[0].ID != id {
			return s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border))
		}
		return s.Of()
	})).Children(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Padding(0, 12, 0, 0), s.Gap(4), s.Hover(s.Background(kit.AccentHalf))).Children(func() {
			ui.CollapsibleBase(isOpen).Trigger.Label(x.Called).Style(kit.Row, kit.Grow, s.Gap(12), s.Padding(14, 8, 14, 16)).Children(func() {
				ui.DynamicOn(isOpen.Get, func(on bool) {
					ic := icon.ChevronRight
					if on {
						ic = icon.ChevronDown
					}
					ui.Icon(ic).Style(kit.I16, kit.Muted)
				})
				ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
					ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
						ui.Text(kit.Visible(x.Called)).Style(s.FontSize(14), s.FontWeight(s.Medium), kit.One)
						ui.DynamicOn(of(v, id, state), func(st [2]string) {
							if st[1] != "" {
								kit.Badge(tones[st[0]], st[1])
							}
						})
					})
					about := kit.Visible(x.About)
					if x.Broken != "" {
						about = x.Broken
					}
					if x.Title != x.Called {
						about = strings.TrimSuffix(kit.Visible(x.Title)+" · "+about, " · ")
					}
					ui.Text(about).Style(kit.Small)
				})
			})
			kit.IconButton(kit.SM, icon.MoreHorizontal, "More for "+x.Called, "", func() {}).Menu(kit.Menu(func() []kit.MenuItem {
				return []kit.MenuItem{
					{Text: "Rename…", Run: func() {
						v.called.Set(x.Called)
						v.calling.Set(&calling{id: id, was: x.Called})
					}},
					{Text: "Add another " + x.Title + "…", Disabled: x.Broken != "", Run: func() { v.another(x.Name, x.Title) }},
					{Text: "Edit the plugin", Run: func() { v.edit(x.Name) }},
					{},
					{Text: "Remove…", Danger: true, Run: func() { v.remove(x) }},
				}
			}))
		})
		ui.Show(isOpen.Get, func() {
			ui.Column().Style(kit.Wide, s.Gap(16), s.Padding(4, 16, 18, 44)).Children(func() {
				if x.Broken != "" {
					ui.Text("Agents can't use it until its plugin's script is right. Edit shows where the mistake is.").Style(kit.Small)
					kit.Button(kit.Outline, kit.SM, icon.PencilLine, "Edit the plugin", func() { v.edit(x.Name) })
					return
				}
				v.steps(x)
				v.signIn(id)
				v.agents(id)
				does(x.Connector)
			})
		})
	})
	if v.goTo == id {
		v.goTo = ""
		v.a.Post(func() {
			if row.Valid() {
				row.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Start})
			}
		})
	}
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
	body := "No agent can use it any more. Its plugin, " + x.Title + ", stays."
	if x.Sign.Kind != lua.SignNone && x.Broken == "" {
		body = "Your sign-in for it is deleted here. " + body
	}
	v.confirm(app.Confirm{Title: "Remove " + x.Called + "?", Body: body, Action: "Remove", Danger: true}, func() error { return v.a.Core.RemoveConnector(x.ID) }, func() { delete(v.signing, x.ID) })
}

func (v *view) removePlugin(x core.ConnectorPlugin) {
	body := "Its script is deleted here."
	if x.Plugin {
		body = "You can add it again."
	}
	if x.Changed {
		body += " What you changed in it is lost."
	}
	switch len(x.Used) {
	case 0:
	case 1:
		body = "The connector " + x.Used[0] + " goes with it, and your sign-in for that: no agent can use it any more. " + body
	default:
		body = "The connectors " + names(x.Used) + " go with it, and your sign-ins for them: no agent can use them any more. " + body
	}
	v.confirm(app.Confirm{Title: "Remove the plugin " + x.Title + "?", Body: body, Action: "Remove", Danger: true}, func() error { return v.a.Core.RemovePlugin(x.Name) }, func() { v.forget(x.Name) })
}

func (v *view) goBack(x core.ConnectorPlugin) {
	v.confirm(app.Confirm{Title: "Go back to the plugin's " + x.Title + "?", Body: "Your version of its script is deleted, and the plugin's newest is used. Your sign-ins and what agents may do stay.", Action: "Go back", Danger: true}, func() error { return v.a.Core.RestorePlugin(x.Name) }, func() { v.forget(x.Name) })
}

func (v *view) confirm(q app.Confirm, do func() error, then func()) {
	q.Run = func() {
		v.letting.Run(do, func() {
			then()
			v.all.Reload()
		})
	}
	v.a.Confirm(q)
}

func (v *view) signIn(id string) {
	x, at := v.peek(id), v.sign(id)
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
	out := func() { v.letting.Run(func() error { return v.a.Core.SignOutConnector(id) }, v.all.Reload) }
	kit.Section(nil, "Sign-in", "", func() {
		type is struct{ signed, app bool }
		ui.DynamicOn(of(v, id, func(x core.Connector) is { return is{x.Signed, x.App} }), func(now is) {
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
							run(func() error { return v.a.Core.SetConnectorKey(id, key) })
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
					client, secret := at.id.Peek(), at.secret.Peek()
					run(func() error { return v.a.Core.SignInConnector(id, client, secret) })
				}).Disabled(func() bool { return at.call.Busy.Get() || strings.TrimSpace(at.id.Get()) == "" && !now.app })
			})
			kit.ErrorBox(func() string {
				if e := at.call.Err.Get(); e != "" || at.call.Busy.Get() {
					return e
				}
				return of(v, id, func(x core.Connector) string { return x.Error })()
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
	ui.Watch(of(v, x.ID, func(x core.Connector) bool { return x.Signed }), func(in, was bool) {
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
func (v *view) agents(id string) {
	x := v.peek(id)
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
				may := kit.Bind(of(v, id, func(x core.Connector) string { return string(x.Access[agent]) }), func(to string) {
					v.letting.Run(func() error { return v.a.Core.LetUse(id, agent, to) }, v.all.Reload)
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

// review shows a script before it's added. take adds it.
func (v *view) review(x *core.ConnectorScript, take func()) {
	ui.Column().Style(kit.Wide, s.Gap(2)).Children(func() {
		ui.Text(x.Title).Style(s.FontSize(14), s.FontWeight(s.Medium))
		if x.About != "" {
			ui.Text(x.About).Style(kit.Small)
		}
	})
	if x.Replaces {
		used := v.peekPlugin(x.Name).Used
		text := "No connector uses it now."
		if len(used) > 0 {
			text = "It changes what " + names(used) + " can do. What agents may do with each stays, and so does your sign-in, unless it's for other hosts now."
		}
		kit.Note(kit.Warn, icon.AlertTriangle, "It replaces the plugin "+x.Name+" you have", text)
	} else {
		v.callField("For another login there, add another one later.", take)
	}
	does(x.Connector)
	if x.Setup != "" {
		kit.Section(nil, "How to set it up", "", func() { v.setup(func() string { return x.Setup }) })
	}
}
