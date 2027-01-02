// Package harnesses is the coding agents that the user's agents can be: those
// they have, each with the one version it has on all their machines, those
// there are to add, and the scripts agentyard runs them by.
package harnesses

import (
	"cmp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shelf"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/pluginindex"
	"github.com/guptap504/agentyard/internal/versions"
)

const whatTheyAre = "What your agents can be. One's program is downloaded when an agent first needs it. The version is for all your machines, from an agent's next start."

// New is the feature.
func New(a *app.App) app.Feature {
	v := &view{a: a, all: app.NewLoad(a, func() ([]core.CodingAgent, error) { return a.Core.CodingAgents("") }),
		tab: ui.NewSignal(tabInstalled), find: ui.NewSignal(""), folder: ui.NewSignal(""), pages: [2]*ui.Signal[int]{ui.NewSignal(0), ui.NewSignal(0)}, filters: [2]*ui.Signal[string]{ui.NewSignal(shelf.All), ui.NewSignal(shelf.All)},
		adding: ui.NewSignal[*adding](nil), add: a.NewCall(), do: a.NewCall(), look: a.NewCall(),
		asking: ui.NewSignal[*core.CodingAgent](nil), version: ui.NewSignal(""), set: a.NewCall(),
		editing: ui.NewSignal(""), drafts: map[string]*draft{}, unsaved: ui.NewSet[string]()}
	v.shared = app.NewLoad(a, func() (core.AgentShelf, error) { return a.Core.AgentShelf("", v.now.Swap(false)) })
	v.repos = shelf.Repos{Kind: "coding agent", Example: "acme/agentyard-harnesses",
		Description: "Where coding agents and their updates come from, on all your machines. If two have the same one, the upper one's is used. Their scripts run as you, and update by themselves: add only a repository you trust. A folder is for this computer alone.",
		All:         func() []pluginindex.Repo { return v.shared.Value.Get().Repos },
		Fixed: func() string {
			if l := v.shared.Value.Get(); l.Fixed {
				return l.From
			}
			return ""
		},
		Add: func(at string) error { return a.Core.AddAgentRepo("", at) }, Drop: func(at string) error { return a.Core.DropAgentRepo("", at) }, Then: v.reload}.New(a)
	return app.Feature{Name: "harnesses", Overlay: v.overlay, Asks: []app.Request{app.Asked(v.adding), app.Asked(v.asking), v.repos.Asks()},
		Screens: map[app.Kind]app.Screen{app.CodingAgents: {Title: "Coding agents", Header: v.header, Body: v.body}},
		Commands: func() []app.Command {
			var out []app.Command
			for _, x := range v.all.Value.Peek() {
				out = append(out, app.Command{ID: "coding-agent-edit:" + x.Name, Group: "agentyard", Title: "Edit the script of " + kit.Visible(x.Label), Words: x.Name + " harness lua", Icon: icon.PencilLine, Run: func() { v.edit(x.Name) }})
			}
			return out
		},
		Keys: v.keys(),
		Problems: func() (out []app.Note) {
			for _, x := range v.all.Value.Get() {
				if x.Broken != "" {
					out = append(out, app.Note{ID: "coding-agent:" + x.Name, Icon: icon.Harness, Title: kit.Visible(x.Label) + " can't be used", Detail: kit.Calm(x.Broken), Action: "Open", Run: v.open})
				}
			}
			return out
		},
		Unsaved: v.unsavedFiles,
		Quit:    v.quit,
	}
}

type view struct {
	a      *app.App
	all    *app.Load[[]core.CodingAgent]
	shared *app.Load[core.AgentShelf] // all there are
	repos  *shelf.Repos               // where they're from
	now    atomic.Bool                // its next look is for newer ones, however old the last is

	tab     *ui.Signal[int]
	find    *ui.Signal[string] // in both
	folder  *ui.Signal[string] // that's open, of all there are, "" none
	pages   [2]*ui.Signal[int]
	filters [2]*ui.Signal[string]

	adding *ui.Signal[*adding] // one to look at before it's added
	add    *app.Call
	do     *app.Call // what a row does
	look   *app.Call // for newer ones

	asking  *ui.Signal[*core.CodingAgent] // whose version is typed
	version *ui.Signal[string]
	set     *app.Call

	editing *ui.Signal[string] // whose script is in the editor, "" none
	drafts  map[string]*draft  // by name; they outlive the window
	unsaved *ui.Set[string]    // by name
}

func (v *view) open() {
	v.editing.Set("")
	v.a.Show(app.View{Kind: app.CodingAgents})
}

func (v *view) onScreen() bool { return v.a.View.Get().Kind == app.CodingAgents }

func (v *view) reload() {
	v.all.Reload()
	v.shared.Reload()
}

func (v *view) header() {
	ui.DynamicOn(v.editing.Get, func(name string) {
		if name != "" {
			v.editHeader(name)
			return
		}
		ui.Text("Coding agents").Role(ui.RoleHeading).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true), s.NoShrink(true))
		ui.Text("what your agents can be").Style(kit.One, kit.Grow, kit.Small)
	})
}

// follow is how often the list is read again while one of it is being tried.
const follow = 2 * time.Second

func (v *view) body() {
	ui.Watch(v.onScreen, func(on, _ bool) {
		if on {
			v.reload()
			return
		}
		v.do.Err.Set("")
		v.look.Err.Set("")
		v.find.Set("")
	})
	ui.Watch(func() bool {
		return v.onScreen() && !v.all.Busy.Get() && slices.ContainsFunc(v.all.Value.Get(), checking)
	}, func(on, _ bool) {
		if on {
			time.AfterFunc(follow, func() {
				v.a.Post(func() {
					if ui.Untrack(v.onScreen) {
						v.all.Reload()
					}
				})
			})
		}
	})
	ui.DynamicOn(v.editing.Get, func(name string) {
		if name != "" {
			v.editor(name)
			return
		}
		kit.Page(func() {
			ui.Column().Style(kit.Wide, s.Align(s.Center), s.Padding(24)).Children(func() {
				ui.Column().Style(kit.Wide, s.MaxWidth(960), s.Gap(12)).Children(func() {
					kit.ErrorBox(v.do.Err.Get)
					v.tabs()
				})
			})
		})
	})
}

func checking(x core.CodingAgent) bool {
	p := x.Program
	return p.State == versions.Checking || p.Plugin != nil && p.Plugin.State == versions.Checking
}

// wrong is what's the matter with one, "" nothing.
func wrong(x core.CodingAgent) (text, why string) {
	p := x.Program
	switch {
	case x.Broken != "":
		return x.Broken, ""
	case p.State == versions.Refused:
		return p.Text(), p.Failed.Why
	case p.Plugin != nil && p.Plugin.State == versions.Refused:
		return "A newer script for it: " + p.Plugin.Text(), p.Plugin.Failed.Why
	}
	return "", ""
}

// how is how one is, in a word or two.
func how(x core.CodingAgent) string {
	p := x.Program
	switch {
	case x.Broken != "":
		return "Can't be used"
	case p.State == versions.Checking, p.Plugin != nil && p.Plugin.State == versions.Checking:
		return "Being tried"
	case p.State == versions.Waiting:
		return "Waiting"
	case p.State == versions.Refused, p.Plugin != nil && p.Plugin.State == versions.Refused:
		return "Newest doesn't work"
	case !x.Ran:
		return "Not downloaded"
	case p.Kept:
		return "Kept"
	case p.Looked.IsZero():
		return "Not looked at yet"
	}
	return "Up to date"
}

// more is what one's state needs said besides, "" nothing.
func more(x core.CodingAgent) string {
	p := x.Program
	switch {
	case p.State == versions.Checking, p.State == versions.Waiting, p.Kept && p.Newest != "":
		return harness.Plain(p.Version) + ", " + p.Text()
	case p.Plugin != nil && p.Plugin.State == versions.Checking:
		return harness.Plain(p.Version) + ", checking its script"
	}
	return ""
}

// users are the agents that are one.
func (v *view) users(name string) (out []string) {
	for _, x := range app.Whole(v.a.Snap.Get().Agents) {
		if x.Harness == name {
			out = append(out, x.Address)
		}
	}
	return out
}

// act is something a row does, after which the lists are read again.
func (v *view) act(do func() error) {
	v.do.Run(do, v.reload)
}

func (v *view) restore(name, label string) {
	v.a.Confirm(app.Confirm{Title: "Go back to the shared script of " + label + "?", Body: "Yours is deleted, and the newest shared one is used from your agents' next start, on all your machines.", Action: "Go back", Danger: true, Run: func() {
		v.do.Run(func() error { return v.a.Core.RestoreCodingAgent("", name) }, func() {
			v.forget(name)
			v.reload()
		})
	}})
}

func (v *view) remove(x core.CodingAgent) {
	body := "Its program is deleted from this computer. Your sign-in to it stays. You can add it again."
	if x.Own {
		body = "Its program is deleted from this computer, and the script you wrote for it. Your sign-in to it stays."
	}
	v.a.Confirm(app.Confirm{Title: "Remove " + x.Label + "?", Body: body, Action: "Remove", Danger: true, Run: func() {
		v.do.Run(func() error { return v.a.Core.RemoveCodingAgent("", x.Name) }, func() {
			v.forget(x.Name)
			v.reload()
		})
	}})
}

// ---- its dialogs

// adding is one that the user looks at before it's added: of the shelf, or
// from a file.
type adding struct {
	core.SharedAgent
	script   *core.AgentScript // from a file
	replaces bool
	then     func(name string) // as it's added for a form
}

// pick asks for a script.
func (v *view) pick() {
	var x *core.AgentScript
	v.do.Run(func() error {
		files, err := v.a.Sys.PickFiles("A coding agent's script, a .lua file", "", false)
		if err != nil || len(files) == 0 {
			return err
		}
		x, err = v.a.Core.ReadCodingAgent("", files[0])
		return err
	}, func() {
		if x != nil {
			v.adding.Set(&adding{SharedAgent: x.Shared, script: x, replaces: x.Replaces})
		}
	})
}

func (v *view) overlay() {
	ui.Watch(func() bool { return v.a.View.Get().Kind == app.Home && v.a.Snap.Get().Daemon != nil }, func(on, _ bool) {
		if on { // Home says which can't be used
			v.all.Reload()
		}
	})
	v.moreDialog()
	v.addDialog()
	v.repos.Show()
	v.versionDialog()
}

func (v *view) addDialog() {
	shown := kit.Bind(func() bool { return v.adding.Get() != nil }, func(on bool) {
		if !on {
			v.adding.Set(nil)
			v.add.Err.Set("")
		}
	})
	broken := func(x *adding) bool { return x.script != nil && x.script.Problem != "" }
	take := func() {
		x := v.adding.Peek()
		if x == nil || broken(x) {
			return
		}
		v.add.Run(func() error {
			if x.script != nil {
				return v.a.Core.SaveCodingAgent("", x.Name, x.script.Files)
			}
			return v.a.Core.AddCodingAgent("", x.Name)
		}, func() {
			v.adding.Set(nil)
			if x.script != nil {
				v.forget(x.Name) // it isn't what was being edited
			}
			if x.then != nil {
				x.then(x.Name)
			} else {
				v.tab.Set(tabInstalled)
				v.find.Set("")
			}
			v.reload()
		})
	}
	kit.Dialog{Title: "Add this coding agent?", Icon: icon.Harness, Width: 560, Description: "Its program is downloaded when an agent first needs it, not now.",
		Body: func() {
			ui.DynamicOn(v.adding.Get, func(x *adding) {
				if x != nil {
					v.review(x)
				}
			})
		},
		Pinned: func() { kit.ErrorBox(v.add.Err.Get, 4) },
		Footer: func() {
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { shown.Set(false) })
			label := "Add"
			if x := v.adding.Peek(); x != nil && x.replaces {
				label = "Replace"
			}
			kit.BusyButton(kit.Default, kit.MD, nil, label, v.add.Busy, take).Disabled(func() bool {
				x := v.adding.Get()
				return v.add.Busy.Get() || x == nil || broken(x)
			})
		},
	}.Show(shown)
}

var isolations = map[string]string{harness.IsolationVM: "a microVM", harness.IsolationGVisor: "gVisor", harness.IsolationContainer: "a dev container", harness.IsolationNone: "no isolation"}

// review says what one is and does, before it's added.
func (v *view) review(x *adding) {
	ui.Column().Style(kit.Wide, s.Gap(2)).Children(func() {
		ui.Text(kit.Visible(x.Title)).Style(s.FontSize(14), s.FontWeight(s.Medium))
		if x.About != "" {
			ui.Text(kit.Visible(x.About)).Style(kit.Small)
		}
		if x.From != "" {
			ui.Text("From " + pluginindex.Called(x.From)).Style(kit.Small)
		}
	})
	if x.script != nil && x.script.Problem != "" {
		kit.Note(kit.Bad, icon.AlertCircle, "It can't be used", kit.Calm(x.script.Problem))
		return
	}
	if x.replaces {
		kit.Note(kit.Warn, icon.AlertTriangle, "You have a coding agent "+x.Name, "This script takes the place of its own, on all your machines. Your agents use it from their next start.")
	}
	if x.script != nil {
		kit.Note(kit.Warn, icon.AlertTriangle, "Add it only if you trust who wrote it", "Its script says which program agentyard downloads and how it's started. Without isolation, that runs as you.")
	}
	h := x.Harness
	if h == nil {
		return
	}
	fact := func(title, none string, l []string) {
		kit.Section(nil, title, "", func() {
			if len(l) == 0 {
				ui.Text(none).Style(kit.Small)
				return
			}
			ui.Text(kit.Calm(strings.Join(l, ", "))).Style(s.FontSize(14)).Selectable()
		})
	}
	fact("Sites it talks to", "It names none.", h.Hosts)
	fact("Where agentyard looks for your sign-in to it", "Nowhere: sign in inside the agent.", h.Logins)
	var in []string
	for _, i := range h.Isolations {
		in = append(in, cmp.Or(isolations[i], i))
	}
	fact("It runs in", "It doesn't say.", in)
}

// versionDialog asks for a version that isn't among those tried here.
func (v *view) versionDialog() {
	shown := kit.Bind(func() bool { return v.asking.Get() != nil }, func(on bool) {
		if !on {
			v.asking.Set(nil)
			v.version.Set("")
			v.set.Err.Set("")
		}
	})
	take := func() {
		x, to := v.asking.Peek(), strings.TrimSpace(v.version.Peek())
		if x == nil || to == "" {
			return
		}
		v.set.Run(func() error { return v.a.Core.SetCodingAgent("", x.Name, to) }, func() {
			v.asking.Set(nil)
			v.reload()
		})
	}
	kit.Dialog{Title: "Another version", TitleOf: func() string {
		if x := v.asking.Get(); x != nil {
			return "Another version of " + x.Label
		}
		return "Another version"
	}, Icon: icon.Harness, Description: "It's tried on each machine first. Your agents use it from their next start once it passed, and stay on it.",
		Body: func() {
			kit.Field{Label: "Version", Hint: "As its publisher numbers it."}.Show(func() { kit.TextField(v.version, "Version", "1.2.3").OnSubmit(take) })
		},
		Pinned: func() { kit.ErrorBox(v.set.Err.Get, 4) },
		Footer: func() {
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { shown.Set(false) })
			kit.BusyButton(kit.Default, kit.MD, nil, "Use it", v.set.Busy, take).Disabled(func() bool { return v.set.Busy.Get() || strings.TrimSpace(v.version.Get()) == "" })
		},
	}.Show(shown)
}

// moreDialog is the shelf over a form, for an agent that's to be one that
// isn't here yet.
func (v *view) moreDialog() {
	shown := kit.Bind(func() bool { return v.a.MoreAgents.Get() != nil }, func(on bool) {
		if !on {
			v.a.MoreAgents.Set(nil)
			v.find.Set("")
		}
	})
	ui.Watch(shown.Get, func(on, _ bool) {
		if on {
			v.reload()
		}
	})
	kit.Dialog{Title: "More coding agents", Icon: icon.Harness, Width: 640, Height: 560,
		Body: func() {
			kit.SearchField(v.find, "Search the coding agents", "Search by name")
			there := ui.NewMemoFunc(func() []entry { return v.available(shelf.New) }, nil)
			v.list(there.Get, nil, func(x core.SharedAgent) {
				v.adding.Set(&adding{SharedAgent: x, then: func(name string) {
					if m := v.a.MoreAgents.Peek(); m != nil {
						shown.Set(false)
						m.Then(name)
					}
				}})
			})
		},
		Footer: func() { kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { shown.Set(false) }) },
	}.Show(shown)
}
