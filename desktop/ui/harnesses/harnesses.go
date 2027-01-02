// Package harnesses is the coding agents that the agents on a machine can be:
// those it has, each with its version and login there, those there are to add,
// and the scripts agentyard runs them by. It's a part of the machine's page:
// nothing of it is shared with another, unless the user copies a choice to all.
package harnesses

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shelf"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/pluginindex"
	"github.com/guptap504/agentyard/internal/versions"
)

// New is the feature.
func New(a *app.App) app.Feature {
	v := &view{a: a, of: map[string]*machine{},
		tab: ui.NewSignal(tabInstalled), find: ui.NewSignal(""), folder: ui.NewSignal(""), pages: [2]*ui.Signal[int]{ui.NewSignal(0), ui.NewSignal(0)}, filters: [2]*ui.Signal[string]{ui.NewSignal(shelf.All), ui.NewSignal(shelf.All)},
		adding: ui.NewSignal[*adding](nil), add: a.NewCall(), asking: ui.NewSignal[*asking](nil), version: ui.NewSignal(""), set: a.NewCall()}
	v.repos = shelf.Repos{Kind: "coding agent", Example: "acme/agentyard-harnesses", Host: func() string { return v.here().host },
		Description: "Where the coding agents of this machine and their updates come from. If two have the same one, the upper one's is used. Their scripts run as you, and update by themselves: add only a repository you trust.",
		All:         func() []pluginindex.Repo { return v.here().shared.Value.Get().Repos },
		Fixed: func() string {
			if l := v.here().shared.Value.Get(); l.Fixed {
				return l.From
			}
			return ""
		},
		Add: func(at string) error { return a.Core.AddAgentRepo(v.repoHost, at) }, Drop: func(at string) error { return a.Core.DropAgentRepo(v.repoHost, at) },
		Everywhere: a.Core.AgentRepoEverywhere, Then: func() { ui.Untrack(v.here).reload() }}.New(a)
	return app.Feature{Name: "harnesses", Overlay: v.overlay, Asks: []app.Request{app.Asked(v.adding), app.Asked(v.asking), v.repos.Asks()},
		MachinePages: map[app.Entry]func(string){app.CodingAgents: func(host string) { v.on(host).page() }},
		Commands: func() []app.Command {
			var out []app.Command
			for _, m := range v.machines() {
				at := ""
				if m.host != "" {
					at = " on " + m.host
				}
				for _, x := range m.all.Value.Peek() {
					out = append(out, app.Command{ID: "coding-agent-edit:" + x.Name + at, Group: "agentyard", Title: "Edit the script of " + kit.Visible(x.Label) + at, Words: x.Name + " harness lua", Icon: icon.PencilLine, Run: func() { m.edit(x.Name) }})
				}
			}
			return out
		},
		Keys: v.keys(),
		Problems: func() (out []app.Note) {
			m := v.on("")
			for _, x := range m.all.Value.Get() {
				if x.Broken != "" {
					out = append(out, app.Note{ID: "coding-agent:" + x.Name, Icon: icon.Harness, Title: kit.Visible(x.Label) + " can't be used", Detail: kit.Calm(x.Broken), Action: "Open", Run: m.open})
				}
			}
			return out
		},
		Unsaved: v.unsavedFiles,
		Quit:    v.quit,
	}
}

type view struct {
	a        *app.App
	of       map[string]*machine // by name, those that were looked at
	repos    *shelf.Repos        // where a machine's are from
	repoHost string              // whose that dialog is, for its calls

	// What the page shows stays as the user goes to another machine's.
	tab     *ui.Signal[int]
	find    *ui.Signal[string] // in both
	folder  *ui.Signal[string] // that's open, of all there are, "" none
	pages   [2]*ui.Signal[int]
	filters [2]*ui.Signal[string]

	adding *ui.Signal[*adding] // one to look at before it's added
	add    *app.Call

	asking  *ui.Signal[*asking] // whose version is typed
	version *ui.Signal[string]
	set     *app.Call
}

// machine is one machine's coding agents.
type machine struct {
	*view
	host   string // "" this computer
	all    *app.Load[[]core.CodingAgent]
	shared *app.Load[core.AgentShelf] // all there are
	now    atomic.Bool                // its next look is for newer ones, however old the last is
	offers *forms.Machine             // its logins
	do     *app.Call                  // what a row does
	look   *app.Call                  // for newer ones

	editing *ui.Signal[string] // whose script is in the editor, "" none
	drafts  map[string]*draft  // by name; they outlive the window
	unsaved *ui.Set[string]    // by name
}

// asking is a coding agent whose version is asked for.
type asking struct {
	on *machine
	core.CodingAgent
}

// on is the machine of that name.
func (v *view) on(host string) *machine {
	m := v.of[host]
	if m == nil {
		m = &machine{view: v, host: host, offers: forms.NewMachine(v.a), do: v.a.NewCall(), look: v.a.NewCall(), editing: ui.NewSignal(""), drafts: map[string]*draft{}, unsaved: ui.NewSet[string]()}
		m.all = app.NewLoad(v.a, func() ([]core.CodingAgent, error) { return v.a.Core.CodingAgents(host) })
		m.shared = app.NewLoad(v.a, func() (core.AgentShelf, error) { return v.a.Core.AgentShelf(host, m.now.Swap(false)) })
		v.of[host] = m
	}
	return m
}

// here is the machine whose page is on screen.
func (v *view) here() *machine { return v.on(v.a.View.Get().Host) }

// machines are those that were looked at, this computer first.
func (v *view) machines() (out []*machine) {
	for _, host := range slices.Sorted(maps.Keys(v.of)) {
		out = append(out, v.of[host])
	}
	return out
}

func (m *machine) open() {
	m.editing.Set("")
	m.a.ShowMachine(m.host, app.CodingAgents)
}

// shown is the machine whose coding agents are on screen, or nil.
func (v *view) shown() *machine {
	if at := v.a.View.Get(); at.Kind == app.Machine && at.Entry == app.CodingAgents {
		return v.on(at.Host)
	}
	return nil
}

func (m *machine) onScreen() bool { return m.shown() == m }

func (m *machine) reload() {
	m.all.Reload()
	m.shared.Reload()
}

// follow is how often the list is read again while one of it is being tried.
const follow = 2 * time.Second

func (m *machine) page() {
	forms.Now(func() {
		m.reload()
		if m.offers.Ready() {
			m.offers.Reload()
		} else {
			m.offers.At(m.host)
		}
	})
	ui.Watch(func() bool {
		return m.onScreen() && !m.all.Busy.Get() && slices.ContainsFunc(m.all.Value.Get(), checking)
	}, func(on, _ bool) {
		if on {
			time.AfterFunc(follow, func() {
				m.a.Post(func() {
					if ui.Untrack(m.onScreen) {
						m.all.Reload()
					}
				})
			})
		}
	})
	ui.DynamicOn(m.editing.Get, func(name string) {
		if name != "" {
			m.editor(name)
			return
		}
		kit.PageOf(960, 12, func() {
			ui.DynamicOn(func() string {
				if m.all.Ready.Get() {
					return ""
				}
				return m.all.Err.Get()
			}, func(err string) {
				if err != "" {
					forms.Unread(m.a, m.host, "coding agents", err, m.reload)
					return
				}
				kit.ErrorBox(m.do.Err.Get)
				m.tabs()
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

// users are the agents there that are one.
func (m *machine) users(name string) (out []string) {
	for _, x := range app.Whole(m.a.Snap.Get().Agents) {
		if x.Harness == name && app.Host(x.Card) == m.host {
			out = append(out, x.Address)
		}
	}
	return out
}

// act is something a row does, after which the lists are read again.
func (m *machine) act(do func() error) {
	m.do.Run(do, m.reload)
}

func (m *machine) restore(name, label string) {
	m.a.Confirm(app.Confirm{Title: "Go back to the shared script of " + label + "?", Body: "Yours is deleted, and the newest shared one is used from your agents' next start.", Action: "Go back", Danger: true, Run: func() {
		m.do.Run(func() error { return m.a.Core.RestoreCodingAgent(m.host, name) }, func() {
			m.forget(name)
			m.reload()
		})
	}})
}

func (m *machine) remove(x core.CodingAgent) {
	body := "Its program is deleted from " + forms.Where(m.host) + ". Your sign-in to it stays. You can add it again."
	if x.Own {
		body = "Its program is deleted from " + forms.Where(m.host) + ", and the script you wrote for it. Your sign-in to it stays."
	}
	m.a.Confirm(app.Confirm{Title: "Remove " + x.Label + "?", Body: body, Action: "Remove", Danger: true, Run: func() {
		m.do.Run(func() error { return m.a.Core.RemoveCodingAgent(m.host, x.Name) }, func() {
			m.forget(x.Name)
			m.reload()
		})
	}})
}

// everywhere copies what the machine has of one to all the others, once.
func (m *machine) everywhere(x core.CodingAgent) {
	what := "the newest version that works"
	if v := kept(x); v != "" {
		what = "version " + harness.Plain(v)
	}
	if x.Own {
		what += ", with your script"
	}
	m.a.Confirm(app.Confirm{Title: "Use " + x.Label + " like this on all machines?", Action: "Use on all machines",
		Body: "Every machine gets it as it is on " + forms.Where(m.host) + ": " + what + ". This takes the place of the version, and of a script of yours, that it has there now. You can change each machine again later.",
		Run: func() {
			m.do.Run(func() error {
				if err := m.a.Core.CodingAgentEverywhere(m.host, x.Name); err != nil {
					return fmt.Errorf("%s isn't the same on all machines. It couldn't be set on:\n%w", x.Label, err)
				}
				return nil
			}, func() { m.a.Hint(x.Label+" is now the same on all machines", "") })
		}})
}

// ---- its dialogs

// adding is one that the user looks at before it's added: of the shelf, or
// from a file.
type adding struct {
	on *machine
	core.SharedAgent
	script   *core.AgentScript // from a file
	replaces bool
	then     func(name string) // as it's added for a form
}

// pick asks for a script.
func (m *machine) pick() {
	var x *core.AgentScript
	m.do.Run(func() error {
		files, err := m.a.Sys.PickFiles("A coding agent's script, a .lua file", "", false)
		if err != nil || len(files) == 0 {
			return err
		}
		x, err = m.a.Core.ReadCodingAgent(m.host, files[0])
		return err
	}, func() {
		if x != nil {
			m.adding.Set(&adding{on: m, SharedAgent: x.Shared, script: x, replaces: x.Replaces})
		}
	})
}

func (v *view) overlay() {
	ui.Watch(func() bool { return v.a.View.Get().Kind == app.Home && v.a.Snap.Get().Daemon != nil }, func(on, _ bool) {
		if on { // Home says which can't be used
			v.on("").all.Reload()
		}
	})
	ui.Watch(v.shown, func(m, was *machine) {
		if m != nil {
			v.repoHost = m.host
		}
		if was != nil { // its errors are said, and its search is over
			was.do.Err.Set("")
			was.look.Err.Set("")
			v.find.Set("")
			v.folder.Set("")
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
				return v.a.Core.SaveCodingAgent(x.on.host, x.Name, x.script.Files)
			}
			return v.a.Core.AddCodingAgent(x.on.host, x.Name)
		}, func() {
			v.adding.Set(nil)
			if x.script != nil {
				x.on.forget(x.Name) // it isn't what was being edited
			}
			if x.then != nil {
				x.then(x.Name)
			} else {
				v.tab.Set(tabInstalled)
				v.find.Set("")
			}
			x.on.reload()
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
		kit.Note(kit.Warn, icon.AlertTriangle, "There is a coding agent "+x.Name+" already", "This script takes the place of its own. Your agents use it from their next start.")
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
		v.set.Run(func() error { return v.a.Core.SetCodingAgent(x.on.host, x.Name, to) }, func() {
			v.asking.Set(nil)
			x.on.reload()
		})
	}
	kit.Dialog{Title: "Another version", TitleOf: func() string {
		if x := v.asking.Get(); x != nil {
			return "Another version of " + x.Label
		}
		return "Another version"
	}, Icon: icon.Harness, Description: "It's tried on that machine first. Your agents use it from their next start once it passed, and stay on it.",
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
	to := func() *machine { // whose form it's over
		if q := v.a.MoreAgents.Peek(); q != nil {
			return v.on(q.Host)
		}
		return v.on("")
	}
	ui.Watch(shown.Get, func(on, _ bool) {
		if on {
			to().reload()
		}
	})
	kit.Dialog{Title: "More coding agents", Icon: icon.Harness, Width: 640, Height: 560,
		Body: func() {
			m := to()
			kit.SearchField(v.find, "Search the coding agents", "Search by name")
			kit.ErrorBox(m.do.Err.Get)
			there := ui.NewMemoFunc(func() []entry { return m.available(shelf.New) }, nil)
			m.list(there.Get, nil, func(x core.SharedAgent) {
				v.adding.Set(&adding{on: m, SharedAgent: x, then: func(name string) {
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
