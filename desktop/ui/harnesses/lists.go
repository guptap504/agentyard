package harnesses

// The page's tabs, as the connectors' page has them: what the user has, and
// what there is to add, in folders. A search goes through both.

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shelf"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
)

const (
	tabInstalled = iota
	tabAvailable
)

// entry is a row of those to add: one, or a folder of them.
type entry struct {
	Is     core.SharedAgent
	Folder string
	Count  int
	In     string // the folder it's in, said while searching
}

func key[T any](x T) string {
	b, _ := json.Marshal(x)
	return string(b)
}

func (v *view) installed() (out []core.CodingAgent) {
	for _, x := range v.all.Value.Get() {
		if shelf.Matches(v.find.Get(), x.Name, x.Label, x.About) {
			out = append(out, x)
		}
	}
	// What's the matter with one is on the first page.
	slices.SortStableFunc(out, func(a, b core.CodingAgent) int {
		bad := func(x core.CodingAgent) int {
			if text, _ := wrong(x); text != "" {
				return 0
			}
			return 1
		}
		return bad(a) - bad(b)
	})
	return out
}

func (v *view) folders() (out []string) {
	for _, x := range v.shelf.Value.Get().List {
		out = append(out, x.Folder)
	}
	return out
}

func (v *view) in() string { return shelf.Open(v.folder.Get(), v.find.Get(), v.folders()) }

func (v *view) available() (out []entry) {
	find, in := v.find.Get(), v.in()
	searching := strings.TrimSpace(find) != ""
	if in == "" && !searching {
		for _, f := range shelf.Folders(v.folders()) {
			out = append(out, entry{Folder: f.Name, Count: f.Count})
		}
	}
	for _, x := range v.shelf.Value.Get().List {
		switch title := shelf.FolderTitle(x.Folder); {
		case !searching && x.Folder == in:
			out = append(out, entry{Is: x})
		case searching && shelf.Matches(find, x.Name, x.Title, x.About, title):
			out = append(out, entry{Is: x, In: title})
		}
	}
	return out
}

func (v *view) tabs() {
	here, there := ui.NewMemoFunc(v.installed, nil), ui.NewMemoFunc(v.available, nil)
	ui.Watch(func() [2]string { return [2]string{v.find.Get(), v.in()} }, func(now, was [2]string) {
		if now[0] != was[0] {
			v.pages[0].Set(0)
		}
		if now != was {
			v.pages[1].Set(0)
		}
	})
	kit.SearchField(v.find, "Search the coding agents", "Search by name")
	page := func(body func()) func() {
		return func() { ui.Column().Style(kit.Wide, s.Gap(12)).Children(body) }
	}
	kit.Tabs(v.tab, "Coding agents", []kit.Tab{
		{Label: "Installed", Count: func() int { return len(here.Get()) }, View: page(func() { v.list(here.Get) }),
			Marked: "something's wrong with one", Mark: func() bool {
				return slices.ContainsFunc(v.all.Value.Get(), func(x core.CodingAgent) bool { text, _ := wrong(x); return text != "" })
			}},
		{Label: "Available", Count: func() int {
			if strings.TrimSpace(v.find.Get()) == "" {
				return len(v.shelf.Value.Get().List) // whatever folder is open
			}
			return len(there.Get())
		}, View: page(func() {
			v.shared(there.Get, func(x core.SharedAgent) { v.adding.Set(&adding{SharedAgent: x}) })
		})},
	})
}

// list is those the user has.
func (v *view) list(here func() []core.CodingAgent) {
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(12), s.Align(s.Start)).Children(func() {
		ui.Text(whatTheyAre).Style(kit.Grow, kit.Small)
		kit.BusyButton(kit.Outline, kit.SM, icon.RefreshCw, "Look for updates", v.look.Busy, func() { v.look.Run(v.a.Core.LookForCodingAgents, v.reload) })
	})
	kit.ErrorBox(func() string { return cmp.Or(v.all.Err.Get(), v.look.Err.Get()) })
	ui.Show(func() bool { return !v.all.Ready.Get() && v.all.Err.Get() == "" }, func() { kit.Spinner(18) })
	none := func() bool { return len(v.all.Value.Get()) == 0 }
	ui.Show(func() bool { return v.all.Ready.Get() && none() }, func() {
		ui.Row().Style(kit.Row, s.Gap(10)).Children(func() {
			ui.Text("You have none, so no agent can start.").Style(kit.Muted)
			kit.Button(kit.Outline, kit.SM, nil, "See what's available", func() { v.tab.Set(tabAvailable) })
		})
	})
	shelf.Nothing("coding agent", v.find, func() bool { return !none() && len(here()) == 0 })
	shelf.Pages("Installed", true, v.pages[0], here, key, func(x core.CodingAgent, _ bool) { v.here(x) })
}

// shared is those to add, each with a button that calls add.
func (v *view) shared(there func() []entry, add func(core.SharedAgent)) {
	from := func() string { return cmp.Or(v.shelf.Value.Get().From, plugins.Repo) }
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
		ui.Text(func() string {
			return "Coding agents people share, in " + strings.TrimPrefix(from(), "https://") + "."
		}).Style(kit.Grow, kit.Small)
		kit.Button(kit.Outline, kit.SM, icon.FolderOpen, "From a file…", v.pick).Disabled(v.do.Busy).Tooltip("A .lua file, with what's beside it in a folder of its name")
		kit.BusyButton(kit.Outline, kit.SM, icon.RefreshCw, "Look for new ones", v.shelf.Busy, func() {
			v.now.Store(true)
			v.shelf.Reload()
		})
		kit.IconButton(kit.SM, icon.ExternalLink, "Where they're shared", "", func() {
			if at := ui.Untrack(from); strings.HasPrefix(at, "https://") {
				v.a.OpenLink(at)
			} else {
				v.a.Act("Showing the coding agents", func() error { return v.a.Sys.Reveal(at) })
			}
		})
	})
	kit.ErrorBox(func() string { return cmp.Or(v.shelf.Err.Get(), v.shelf.Value.Get().Error) }, 4)
	ui.Show(func() bool { return !v.shelf.Ready.Get() && v.shelf.Err.Get() == "" }, func() { kit.Spinner(18) })
	none := func() bool { return len(v.shelf.Value.Get().List) == 0 }
	ui.Show(func() bool { return v.shelf.Ready.Get() && none() && v.shelf.Value.Get().Error == "" }, func() { ui.Text("You have all of them.").Style(kit.Muted) })
	shelf.Nothing("coding agent", v.find, func() bool { return !none() && len(there()) == 0 })
	shelf.Within(v.in, func() { v.folder.Set("") })
	shelf.Pages("Available", false, v.pages[1], there, key, func(e entry, first bool) {
		if e.Folder != "" {
			shelf.Folder(e.Folder, kit.Plural(e.Count, "coding agent"), first, func() { v.folder.Set(e.Folder) })
			return
		}
		x := e.Is
		shelf.Row("The coding agent", x.Title, first, func() { ui.Text(kit.Visible(x.About)).Style(kit.Small) }, func() {
			if e.In != "" {
				kit.Badge(kit.Neutral, e.In)
			}
		}, func() {
			if x.Newer {
				ui.Text("Needs a newer agentyard").Style(kit.Small)
				return
			}
			kit.Button(kit.Outline, kit.SM, icon.Plus, "Add", func() { add(x) }).Label("Add " + x.Title).Disabled(v.add.Busy)
		})
	})
}

// here is one that the user has: its version, and below how it is, here and on
// machines where it's another.
func (v *view) here(x core.CodingAgent) {
	ui.Column().Style(kit.Wide, shelf.Box).Children(func() {
		shelf.Row("The coding agent", x.Label, true, func() {
			ui.Text(kit.Visible(x.About)).Style(kit.Small)
		}, func() {
			if x.Own {
				kit.Badge(kit.Neutral, "Your version")
			}
			if x.Broken != "" {
				kit.Badge(kit.Warn, "Can't be used")
			}
			ui.Show(func() bool { return v.unsaved.Has(x.Name) }, func() { kit.Badge(kit.Warn, "Unsaved") })
		}, func() {
			if x.Broken == "" {
				v.versionMenu(x)
			}
			kit.IconButton(kit.SM, icon.MoreHorizontal, "More for "+x.Label, "", func() {}).Menu(kit.Menu(func() []kit.MenuItem {
				out := []kit.MenuItem{{Text: "Edit its script", Run: func() { v.edit(x.Name) }}}
				if x.Own {
					out = append(out, kit.MenuItem{Text: "Go back to the shared script…", Run: func() { v.restore(x.Name, x.Label) }})
				}
				if by := ui.Untrack(func() []string { return v.users(x.Name) }); len(by) > 0 {
					return append(out, kit.MenuItem{}, kit.MenuItem{Text: "Remove: " + kit.Plural(len(by), "agent") + " would have to go first", Disabled: true})
				}
				return append(out, kit.MenuItem{}, kit.MenuItem{Text: "Remove…", Danger: true, Run: func() { v.remove(x) }})
			}))
		})
		ui.Column().Style(kit.Wide, shelf.Line, s.Padding(10, 16), s.Gap(4)).Children(func() {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(12), s.Align(s.Start)).Children(func() {
				text, why := wrong(x)
				look := s.TextColor(kit.Amber)
				if text == "" {
					text, look = how(x), kit.Muted
				}
				t := ui.Text(kit.Calm(text)).Role(ui.RoleStatus).Style(s.FontSize(12), look, kit.Grow, s.MaxLines(4)).Selectable()
				if why != "" {
					kit.Tip(t, why, "")
				}
				ui.Text(func() string {
					if n := len(v.users(x.Name)); n > 0 {
						return kit.Plural(n, "agent")
					}
					return "no agents"
				}).Style(kit.Small, s.NoShrink(true))
			})
			ui.For(func() (out []core.AgentAway) {
				for _, y := range v.away.Value.Get() {
					if y.Name == x.Name {
						out = append(out, y)
					}
				}
				return out
			}, key, func(y core.AgentAway) {
				ui.Text(kit.Visible(y.Host) + " has " + harness.Plain(y.Is.Version) + ": " + kit.Calm(y.Is.Text())).Style(kit.Small).Selectable()
			})
		})
	})
}

// other is the choice of a version that has to be typed.
const other = "\x00other"

// versionMenu chooses the version that agents are on, on all machines.
func (v *view) versionMenu(x core.CodingAgent) {
	p := x.Program
	now := x.Wanted
	if now == "" && p.Kept {
		now = p.Version
	}
	pick := ui.NewSignal(now)
	back := func() { v.a.Post(func() { pick.Set(now) }) }
	ui.Watch(pick.Get, func(to, _ string) {
		switch to {
		case now:
		case other:
			back()
			v.asking.Set(&x)
		default:
			v.act(func() error {
				err := v.a.Core.SetCodingAgent(x.Name, to)
				if err != nil {
					back()
				}
				return err
			})
		}
	})
	ui.Column().Style(s.Width(230), s.NoShrink(true)).Children(func() {
		kit.Select(pick, x.Label+"'s version", func() []kit.Option {
			out := []kit.Option{{Label: "Newest that works", Detail: "each new one is tried first"}}
			if now == "" {
				out[0].Detail = harness.Plain(p.Version)
			}
			for _, c := range p.Choices {
				o := kit.Option{Value: c, Label: "Stay on " + harness.Plain(c)}
				if c == p.Version && now == "" {
					o.Detail = "the one in use now"
				}
				out = append(out, o)
			}
			if now != "" && !slices.Contains(p.Choices, now) {
				out = append(out, kit.Option{Value: now, Label: "Stay on " + harness.Plain(now), Detail: "once it passed"})
			}
			if x.Any {
				out = append(out, kit.Option{Value: other, Label: "Another version…", Detail: "any that its publisher still has"})
			}
			return out
		})
	})
}
