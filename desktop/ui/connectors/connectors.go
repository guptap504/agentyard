// Package connectors is the services the user connects for their agents, such
// as mail and issues: signing in to each, what each agent may do with it, and
// the plugins they're made of: scripts, each added once the user saw what it
// can do. One plugin is as many connectors as the user has logins for it. It's
// a part of a machine's page: each machine has its own, which work while it's
// on, and nothing of it is shared with another.
package connectors

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shelf"
	lua "github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/pluginindex"
)

// whatTheyDo says what accounts are, and where a machine's are.
func whatTheyDo(host string) string {
	t := "Accounts that live here. They work while this computer is on, for agents on any machine."
	if host != "" {
		t = "Accounts that live on " + host + ". They work while " + host + " is on, for agents on any machine."
	}
	return t + " You sign in once, and agentyard makes the calls: no agent gets the sign-in. Each agent can use only what you turn on for it."
}

// New is the feature.
func New(a *app.App) app.Feature {
	f := &feature{a: a, of: map[string]*view{}, looks: looks{tab: ui.NewSignal(tabInstalled), find: ui.NewSignal(""), folder: ui.NewSignal(""), pages: [2]*ui.Signal[int]{ui.NewSignal(0), ui.NewSignal(0)}, filters: [2]*ui.Signal[string]{ui.NewSignal(shelf.All), ui.NewSignal(shelf.All)},
		side: ui.NewSignal(core.Pref[float32](a.Core, sidePref, sideWidth))}}
	f.on("") // Home says which of its want something
	return app.Feature{Name: "connectors", Overlay: f.overlay, Asks: []app.Request{f.asks()},
		MachinePages: map[app.Entry]func(string){app.Connectors: func(host string) { f.on(host).page() }},
		Commands: func() []app.Command {
			own := func() *view { return f.on(ui.Untrack(f.host)) }
			out := []app.Command{
				{ID: "connector-server", Group: "agentyard", Title: "Add an MCP server…", Words: "new connector url remote http oauth sign in", Icon: icon.Globe, Run: func() { v := own(); v.open(); v.serving.Set(true) }},
				{ID: "connector-new", Group: "agentyard", Title: "Write a connector…", Words: "new plugin lua script develop", Icon: icon.Plug, Run: func() { v := own(); v.open(); v.naming.Set(true) }}}
			for _, v := range f.views() {
				at := ""
				if v.host != "" {
					at = " on " + v.host
				}
				for _, x := range v.all.Value.Peek().Plugins {
					out = append(out, app.Command{ID: "connector-edit:" + x.Name + at, Group: "agentyard", Title: "Edit the connector " + kit.Visible(x.Title) + at, Words: x.Name + " plugin lua script", Icon: icon.PencilLine, Run: func() { v.edit(x.Name) }})
				}
			}
			return out
		},
		Keys: f.keys(),
		AgentMenu: func(agent string) []kit.MenuItem {
			x := a.PeekAgent(agent)
			if x == nil {
				return nil
			}
			return []kit.MenuItem{{Text: "Connectors", Run: f.on(app.Host(x.Card)).open}}
		},
		Problems: func() (out []app.Note) {
			v := f.on("")
			for _, x := range v.all.Value.Get().All {
				if st := state(x); st[0] == "warn" {
					out = append(out, app.Note{ID: "connector:" + x.ID, Icon: icon.Plug, Title: kit.Visible(x.Called) + ": " + strings.ToLower(st[1][:1]) + st[1][1:], Detail: kit.Calm(cmp.Or(x.Broken, x.Error, x.Trouble, talkTrouble(x))), Action: "Open", Run: func() {
						v.open()
						v.show(x.ID)
					}})
				}
			}
			return out
		},
		Unsaved: f.unsavedFiles,
		Quit:    f.quit,
	}
}

type feature struct {
	a  *app.App
	of map[string]*view // by machine, those that were looked at
	looks
}

// looks is what the page shows, which stays as the user goes to another
// machine's.
type looks struct {
	tab     *ui.Signal[int]    // tabInstalled, …
	find    *ui.Signal[string] // in both
	folder  *ui.Signal[string] // of theirs that's open, "" none
	pages   [2]*ui.Signal[int]
	filters [2]*ui.Signal[string] // of those that are here, and of the others
	side    *ui.Signal[float32]   // how wide the part to try one in is
}

// on is the machine's of that name, "" this computer's.
func (f *feature) on(host string) *view {
	if v := f.of[host]; v != nil {
		return v
	}
	a := f.a
	v := &view{a: a, host: host, looks: f.looks, at: ui.NewSignal(""), goTo: ui.NewSignal(""), moving: ui.NewSignal(""), moveTo: ui.NewSignal(nowhere), move: a.NewCall(), adding: ui.NewSignal[*core.ConnectorScript](nil), naming: ui.NewSignal(false), name: ui.NewSignal(""), called: ui.NewSignal(""), calling: ui.NewSignal[*calling](nil), call: a.NewCall(), all: app.NewLoad(a, func() (core.Connectors, error) { return a.Core.Connectors(host) }), signing: map[string]*sign{}, letting: a.NewCall(), add: a.NewCall(), create: a.NewCall(),
		picking: ui.NewSignal(false), findNew: ui.NewSignal(""), serving: ui.NewSignal(false), url: ui.NewSignal(""), how: ui.NewSignal(""), serve: a.NewCall(),
		choosing: ui.NewSignal(""), chosen: ui.NewSignalFunc(map[string]lua.Access{}, maps.Equal), findAgent: ui.NewSignal(""), fresh: ui.NewSignal(string(lua.Read)), choose: a.NewCall(),
		talking: ui.NewSignal(""), talkers: ui.NewSet[string](), findTalk: ui.NewSignal(""), setTalk: a.NewCall(), pairs: map[string]*pair{},
		editing: ui.NewSignal(""), drafts: map[string]*draft{}, unsaved: ui.NewSet[string]()}
	v.plugins = app.NewLoad(a, func() (core.Plugins, error) { return a.Core.Plugins(host, v.now.Swap(false)) })
	v.repos = shelf.Repos{Kind: "connector", Example: "acme/agentyard-plugins", Host: func() string { return host },
		Description: "Where the connectors under Available come from. If two have one of the same name, the upper one's is used. What you added stays when you remove its repository.",
		All:         func() []pluginindex.Repo { return v.plugins.Value.Get().Repos },
		Fixed: func() string {
			if p := v.plugins.Value.Get(); p.Fixed {
				return p.From
			}
			return ""
		},
		Add: func(at string) error { return a.Core.AddPluginRepo(host, at) }, Drop: func(at string) error { return a.Core.DropPluginRepo(host, at) },
		Everywhere: a.Core.PluginRepoEverywhere, Then: v.reload}.New(a)
	v.moved = func(to, id string) {
		v.at.Set("") // its sheet
		v.all.Reload()
		there := f.on(to)
		there.all.Reload()
		there.open()
		there.show(id)
	}
	f.of[host] = v
	return v
}

// views are those that were looked at, this computer's first.
func (f *feature) views() (out []*view) {
	for _, host := range slices.Sorted(maps.Keys(f.of)) {
		out = append(out, f.of[host])
	}
	return out
}

// host is the machine whose page is on screen, else this computer.
func (f *feature) host() string { return f.a.View.Get().Host }

// asks are what's open of the machine on screen.
func (f *feature) asks() app.Request {
	return app.Request{
		Asked: func() bool {
			return slices.ContainsFunc(f.on(f.host()).asks(), func(r app.Request) bool { return r.Asked() })
		},
		Take: func() (again func()) {
			for _, r := range f.on(ui.Untrack(f.host)).asks() {
				if fn := r.Take(); fn != nil {
					was := again
					again = func() {
						if was != nil {
							was()
						}
						fn()
					}
				}
			}
			return again
		},
	}
}

func (v *view) asks() []app.Request {
	return []app.Request{app.Asked(v.adding), app.Asked(v.naming), app.Asked(v.calling), app.Asked(v.picking), app.Asked(v.serving), app.Asked(v.choosing), app.Asked(v.talking), app.Asked(v.at), v.repos.Asks()}
}

// view is one machine's.
type view struct {
	a    *app.App
	host string // "" this computer
	looks

	at      *ui.Signal[string]                // the ID of the one that's open, in the sheet
	adding  *ui.Signal[*core.ConnectorScript] // a script to look at before it's added
	naming  *ui.Signal[bool]                  // a new one's name is asked for
	name    *ui.Signal[string]
	calling *ui.Signal[*calling] // a connector's name is asked for
	called  *ui.Signal[string]   // what's typed there, or as a plugin is added
	call    *app.Call
	all     *app.Load[core.Connectors]
	plugins *app.Load[core.Plugins] // what people share
	repos   *shelf.Repos            // where that's from
	goTo    *ui.Signal[string]      // the ID of one to scroll to
	moving  *ui.Signal[string]      // the ID of one to have on another machine
	moveTo  *ui.Signal[string]      // which that is
	move    *app.Call
	moved   func(to, id string)
	now     atomic.Bool      // its next look is for newer ones, however old the last is
	signing map[string]*sign // by ID
	letting *app.Call
	add     *app.Call
	create  *app.Call

	serving *ui.Signal[bool] // an MCP server's address is asked for
	url     *ui.Signal[string]
	how     *ui.Signal[string] // how it's signed in to, "" to find out
	serve   *app.Call

	picking *ui.Signal[bool] // what the new account is of is asked for
	findNew *ui.Signal[string]

	choosing  *ui.Signal[string]                // the connector whose agents are chosen, by ID
	chosen    *ui.Signal[map[string]lua.Access] // what each may, until it's saved
	findAgent *ui.Signal[string]
	first     map[string]lua.Access // those that could as it opened: they're on top
	fresh     *ui.Signal[string]    // what one may that's ticked
	choose    *app.Call

	talking  *ui.Signal[string] // the chat whose agents are chosen, by ID
	talkers  *ui.Set[string]    // those ticked
	findTalk *ui.Signal[string]
	talkOn   []string // those that were as it opened: they're on top
	setTalk  *app.Call
	pairs    map[string]*pair // by ID

	editing *ui.Signal[string] // the plugin in the editor, "" none
	drafts  map[string]*draft  // by name; they outlive the window
	unsaved *ui.Set[string]
}

// calling is a connector that gets a name: another of plugin, or the one id.
type calling struct{ plugin, title, id, was string }

// sign is what's typed to sign in to one, and how that goes.
type sign struct {
	key, second, id, secret *ui.Signal[string]
	call                    *app.Call
	look                    *app.Call // at its server, for its tools
}

func (v *view) sign(id string) *sign {
	if v.signing[id] == nil {
		v.signing[id] = &sign{key: ui.NewSignal(""), second: ui.NewSignal(""), id: ui.NewSignal(""), secret: ui.NewSignal(""), call: v.a.NewCall(), look: v.a.NewCall()}
	}
	return v.signing[id]
}

func (v *view) open() {
	v.editing.Set("")
	v.a.ShowMachine(v.host, app.Connectors)
}

func (v *view) onScreen() bool {
	at := v.a.View.Get()
	return at.Kind == app.Machine && at.Entry == app.Connectors && at.Host == v.host
}

func (v *view) reload() {
	v.plugins.Reload()
	v.all.Reload()
}

// gone is done as the user goes elsewhere.
func (v *view) gone() {
	v.at.Set("")
	v.letting.Err.Set("")
	v.add.Err.Set("")
	v.find.Set("")
	for _, x := range v.signing { // what's typed is secret: it doesn't stay
		x.key.Set("")
		x.id.Set("")
		x.secret.Set("")
		x.call.Err.Set("")
	}
}

func (v *view) page() {
	forms.Now(v.reload)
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
		kit.PageOf(960, 12, func() {
			ui.DynamicOn(func() string {
				if v.all.Ready.Get() {
					return ""
				}
				return v.all.Err.Get()
			}, func(err string) {
				if err != "" {
					forms.Unread(v.a, v.host, "connectors", err, v.reload)
					return
				}
				kit.ErrorBox(func() string {
					if v.at.Get() != "" {
						return v.add.Err.Get() // the sheet has the other
					}
					return v.add.Err.Get() + v.letting.Err.Get()
				})
				v.tabs()
			})
		})
	})
}

// overlay is the dialogs of the machine whose page is on screen.
func (f *feature) overlay() {
	// Home says which want something.
	ui.Watch(func() bool { return f.a.View.Get().Kind == app.Home && f.a.Snap.Get().Daemon != nil }, func(on, _ bool) {
		if on {
			f.on("").all.Reload()
		}
	})
	ui.Watch(func() *view {
		if v := f.on(f.host()); v.onScreen() {
			return v
		}
		return nil
	}, func(_, was *view) {
		if was != nil {
			was.gone()
		}
	})
	ui.DynamicOn(f.host, func(host string) { f.on(host).overlay() })
}

// overlay is the dialogs: a script to look at before it's added, the name of
// a new one, and a connector's.
func (v *view) overlay() {
	v.repos.Show()
	v.newDialog()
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
			called = "" // it's the same accounts'
		}
		var id string
		v.add.Run(func() (err error) { id, err = v.a.Core.AddPlugin(v.host, x.Source, called); return err }, func() {
			v.adding.Set(nil)
			v.called.Set("")
			v.all.Reload()
			if id != "" {
				v.show(id)
			}
		})
	}
	kit.Dialog{Title: "Add this connector?", Icon: icon.Plug, Width: 620,
		DescriptionOf: func() string {
			if x := v.adding.Get(); x != nil && x.MCP != "" {
				return "It's an MCP server on the web. agentyard calls it with your sign-in: agents get its tools, never the sign-in."
			}
			return "It's a script. It can call the hosts below with your sign-in, and nothing else: no files, no programs."
		},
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
		v.create.Run(func() error { return v.a.Core.NewPlugin(v.host, name) }, func() {
			v.naming.Set(false)
			v.all.Reload()
			v.edit(name)
		})
	}
	kit.Dialog{Title: "Write a connector", Icon: icon.Plug, Description: "It starts as a small one that works, for you to change, with an account to try it.",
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
			return "Account"
		case x.id != "":
			return "Rename " + x.was
		default:
			return "Add an account for " + x.title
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
				return v.a.Core.RenameConnector(v.host, x.id, called)
			}
			id, err = v.a.Core.MakeConnector(v.host, x.plugin, called)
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
	kit.Dialog{Title: "Account", TitleOf: title, Icon: icon.Plug,
		Body: func() {
			hint := "Its sign-in and its agents are its own."
			if v.calling.Peek() != nil && v.calling.Peek().id != "" {
				hint = "Its sign-in and its agents stay. Agents see the new name the next time they look."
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
	v.sheet()
	v.serverDialog()
	v.agentsDialog()
	v.moveDialog()
	v.talkDialog()
}

// callField is where an account gets its name.
func (v *view) callField(hint string, done func()) {
	kit.Field{Label: "Account name", Hint: "What you and your agents call it. " + hint}.Show(func() {
		kit.TextField(v.called, "Account name", "Work mail").OnSubmit(done)
	})
}

// show opens an account, once it's there, and scrolls to its row.
func (v *view) show(id string) {
	v.tab.Set(tabInstalled)
	v.find.Set("") // it may not match
	v.filters[tabInstalled].Set(shelf.All)
	v.at.Set(id)
	v.goTo.Set(id)
}

// free is what a plugin's account is named unless the user says: after the
// service, but for a second one.
func (v *view) free(title string) string {
	if slices.ContainsFunc(v.all.Value.Peek().All, func(x core.Connector) bool { return strings.EqualFold(x.Called, title) }) {
		return ""
	}
	return title
}

// another asks for the name of one more account of a plugin.
func (v *view) another(plugin, title string) {
	v.called.Set(v.free(title))
	v.calling.Set(&calling{plugin: plugin, title: title})
}

// users are the accounts of a plugin.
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
		files, err := v.a.Sys.PickFiles("A connector, a .lua file", "", false)
		if err != nil || len(files) == 0 {
			return err
		}
		x, err = v.a.Core.ReadConnector(v.host, files[0])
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
	v.add.Run(func() (err error) { x, err = v.a.Core.ReadPlugin(v.host, name); return err }, func() { v.ask(x) })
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

func (v *view) peek(id string) core.Connector { return byID(v.all.Value.Peek().All, id) }

// got is peek for a binding, which follows it.
func (v *view) got(id string) core.Connector { return byID(v.all.Value.Get().All, id) }

func byID(all []core.Connector, id string) core.Connector {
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

// badge is how the connector id's sign-in is.
func (v *view) badge(id string) {
	ui.DynamicOn(of(v, id, state), func(st [2]string) {
		if st[1] != "" {
			kit.Badge(tones[st[0]], st[1]).Style(s.NoShrink(true))
		}
	})
}

// about is what a connector is, in a line.
func about(x core.Connector) string {
	t := kit.Visible(x.About)
	if x.Broken != "" {
		t = x.Broken
	}
	if t == "" && x.MCP != "" {
		t = "The MCP server " + strings.Join(x.Hosts, "")
	}
	if x.Title != x.Called {
		t = strings.TrimSuffix(kit.Visible(x.Title)+" · "+t, " · ")
	}
	return t
}

// sheet is all of the connector that's open, beside the list: how it's set up
// and signed in to, who may use it, and what it can do.
func (v *view) sheet() {
	// By its script: made again when that's another; what else changes, it
	// follows. It keeps the last one as it closes, for its way out.
	type row struct{ id, called, broken, script string }
	var last row
	now := ui.NewMemo(func() row {
		if x := v.got(v.at.Get()); x.ID != "" {
			b, _ := json.Marshal(x.Connector)
			last = row{x.ID, x.Called, x.Broken, string(b)}
		}
		return last
	})
	open := kit.Bind(func() bool {
		return v.at.Get() != "" && v.onScreen() && v.editing.Get() == "" && v.got(v.at.Get()).ID != ""
	}, func(on bool) {
		if !on {
			v.at.Set("")
		}
	})
	of := func(fn func(core.Connector)) func() {
		return func() {
			ui.DynamicOn(now.Get, func(r row) {
				if x := v.peek(r.id); x.ID != "" {
					fn(x)
				}
			})
		}
	}
	kit.Dialog{Title: "Account", Width: 560, Of: v.at.Get,
		Heading: of(func(x core.Connector) {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
				ui.Icon(icon.Plug).Style(kit.I16, kit.Muted)
				ui.Text(kit.Visible(x.Called)).Role(ui.RoleHeading).Style(s.FontSize(16), s.FontWeight(s.Medium), kit.One)
				v.badge(x.ID)
			})
			ui.Text(about(x)).Style(s.FontSize(14), kit.Muted)
		}),
		Body: of(func(x core.Connector) {
			ui.Column().Style(kit.Wide, s.Gap(20)).Children(func() {
				kit.ErrorBox(v.letting.Err.Get)
				if x.Broken != "" {
					ui.Text("Agents can't use it until the connector's script is right. Edit shows where the mistake is.").Style(kit.Small)
					kit.Button(kit.Outline, kit.SM, icon.PencilLine, "Edit the connector", func() { v.edit(x.Name) }).Style(s.AlignSelf(s.Start))
					return
				}
				v.steps(x)
				v.signIn(x.ID)
				v.talk(x)
				v.agents(x)
				v.does(x)
			})
		}),
	}.Sheet(open)
}

var tones = map[string]kit.Tone{"ok": kit.Good, "warn": kit.Warn, "": kit.Neutral}

func state(x core.Connector) [2]string {
	switch {
	case x.Broken != "":
		return [2]string{"warn", "Can't be used"}
	case x.MCP != "" && x.Trouble != "" && len(x.Tools) == 0:
		return [2]string{"warn", "No tools"}
	case x.Sign.Kind == lua.SignNone:
		return [2]string{}
	case x.Signed && x.Talk != nil && x.Talk.Trouble != "":
		return [2]string{"warn", "The chat doesn't work"}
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
	body := "No agent can use it any more. The connector " + x.Title + " stays."
	if x.Sign.Kind != lua.SignNone && x.Broken == "" {
		body = "Your sign-in for it is deleted here. " + body
	}
	v.confirm(app.Confirm{Title: "Remove " + x.Called + "?", Body: body, Action: "Remove", Danger: true}, func() error { return v.a.Core.RemoveConnector(v.host, x.ID) }, func() {
		delete(v.signing, x.ID)
		if v.at.Peek() == x.ID {
			v.at.Set("")
		}
	})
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
		body = "Its account " + x.Used[0] + " goes with it, and your sign-in: no agent can use it any more. " + body
	default:
		body = "Its accounts " + names(x.Used) + " go with it, and your sign-ins for them: no agent can use them any more. " + body
	}
	v.confirm(app.Confirm{Title: "Remove the connector " + x.Title + "?", Body: body, Action: "Remove", Danger: true}, func() error { return v.a.Core.RemovePlugin(v.host, x.Name) }, func() { v.forget(x.Name) })
}

func (v *view) goBack(x core.ConnectorPlugin) {
	v.confirm(app.Confirm{Title: "Go back to the shared " + x.Title + "?", Body: "Your version of its script is deleted, and the newest shared one is used. Your sign-ins and what agents may do stay.", Action: "Go back", Danger: true}, func() error { return v.a.Core.RestorePlugin(v.host, x.Name) }, func() { v.forget(x.Name) })
}

// toAll copies a connector as it is here to all the other machines, once.
func (v *view) toAll(x core.ConnectorPlugin) {
	what := "Every machine gets this connector as it is on " + forms.Where(v.host) + ". It takes the place of the one of the same name that it has there now."
	v.confirm(app.Confirm{Title: "Use " + x.Title + " on all machines?", Action: "Use on all machines", Body: what + " Accounts aren't copied: you add them on each machine."}, func() error {
		if err := v.a.Core.PluginEverywhere(v.host, x.Name); err != nil {
			return fmt.Errorf("%s isn't the same on all machines. It couldn't be set on:\n%w", x.Title, err)
		}
		return nil
	}, func() { v.a.Hint(x.Title+" is now the same on all machines", "") })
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
			at.second.Set("")
			at.id.Set("")
			at.secret.Set("")
			v.all.Reload()
		})
		v.all.Reload()
	}
	out := func() { v.letting.Run(func() error { return v.a.Core.SignOutConnector(v.host, id) }, v.all.Reload) }
	kit.Section(nil, "Sign-in", "", func() {
		type is struct{ signed, app bool }
		ui.DynamicOn(of(v, id, func(x core.Connector) is { return is{x.Signed, x.App} }), func(now is) {
			if now.signed {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
					ui.Text("You're signed in. The sign-in stays on "+forms.Where(v.host)+", in agentyard's folder.").Style(kit.Small, kit.Grow)
					kit.Button(kit.Outline, kit.SM, nil, "Sign out", out).Disabled(v.letting.Busy)
				})
				return
			}
			if x.Sign.Kind == lua.SignKey {
				second := x.Second
				if second != nil {
					kit.Field{Label: kit.Visible(second.Title), Hint: kit.Visible(strings.TrimSpace(second.About + ". Only to chat with your agents."))}.Show(func() {
						kit.TextField(at.second, kit.Visible(second.Title), "").Password(true)
					})
				}
				kit.Field{Label: "Key"}.Show(func() {
					ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
						ui.Column().Style(kit.Grow).Children(func() { kit.TextField(at.key, "Key", "").Password(true) })
						kit.BusyButton(kit.Default, kit.MD, nil, "Save", at.call.Busy, func() {
							key, second := at.key.Peek(), at.second.Peek()
							run(func() error { return v.a.Core.SetConnectorKey(v.host, id, key, second) })
						}).Disabled(func() bool { return at.call.Busy.Get() || strings.TrimSpace(at.key.Get()) == "" })
					})
				})
				kit.ErrorBox(at.call.Err.Get, 4)
				return
			}
			fields := func() {
				kit.Field{Label: "Client ID", HintOf: func() string {
					if now.app && x.Sign.Register == "" && at.id.Get() == "" {
						return "Empty: the one you used last."
					}
					return ""
				}}.Show(func() { kit.TextField(at.id, "Client ID", "") })
				kit.Field{Label: "Client secret"}.Show(func() { kit.TextField(at.secret, "Client secret", "").Password(true) })
			}
			if x.Sign.Register == "" {
				fields()
			} else {
				ui.Text("You sign in there, in your browser. There's nothing to set up first.").Style(kit.Small)
				own := ui.NewSignal(false)
				kit.Checkbox(own, "With an app of my own", "Only if that doesn't work: some let only apps they know.")
				ui.Watch(own.Get, func(on, _ bool) {
					if !on {
						at.id.Set("")
						at.secret.Set("")
					}
				})
				ui.Show(own.Get, fields)
			}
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
					run(func() error { return v.a.Core.SignInConnector(v.host, id, client, secret) })
				}).Disabled(func() bool {
					return at.call.Busy.Get() || strings.TrimSpace(at.id.Get()) == "" && !now.app && x.Sign.Register == ""
				})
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
	return markdown.View(func() string { return code.Text(text()) }, v.a.Markdown(&markdown.Options{
		// No LoadImage: a picture from the network would tell the script's
		// writer that this was read.
		LinkColor: func(string) (s.Color, bool) { return kit.Sky, true },
	}, core.Link{})).Style(kit.Wide, s.FontSize(13))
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

func where(sg lua.Sign, hosts []string) string {
	if sg.Kind != lua.SignOAuth {
		return ""
	}
	host := func(u string) string { return strings.SplitN(strings.TrimPrefix(u, "https://"), "/", 2)[0] }
	if len(hosts) == 1 && host(sg.Authorize) == hosts[0] && host(sg.Token) == hosts[0] {
		return ", where you sign in too"
	}
	at := []string{host(sg.Authorize)}
	if t := host(sg.Token); t != at[0] {
		at = append(at, t)
	}
	return ", and signs in at " + names(at)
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
		text := "It has no account now."
		if len(used) > 0 {
			text = "It changes what " + names(used) + " can do. What agents may do with each stays, and so does your sign-in, unless it's for other hosts now."
		}
		kit.Note(kit.Warn, icon.AlertTriangle, "It replaces the connector "+x.Name+" you have", text)
	} else {
		v.callField("You can add more accounts later.", take)
	}
	v.does(core.Connector{Connector: x.Connector})
	if x.Setup != "" {
		kit.Section(nil, "How to set it up", "", func() { v.setup(func() string { return x.Setup }) })
	}
}
