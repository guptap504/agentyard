package harnesses

// The page's tabs, as the connectors' page has them: what the user has, in a
// table, and all there are, in folders. A search goes through both.

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shelf"
	"github.com/guptap504/agentyard/internal/harness"
)

const (
	tabInstalled = iota
	tabAvailable
)

// entry is a row of all there are: one, or a folder of them.
type entry struct {
	Is     core.SharedAgent
	Have   bool // the user has it
	Folder string
	Count  int
	In     string // the folder it's in, said while searching
}

func key[T any](x T) string {
	b, _ := json.Marshal(x)
	return string(b)
}

func (m *machine) installed() (out []core.CodingAgent) {
	for _, x := range m.all.Value.Get() {
		text, _ := wrong(x)
		used := len(m.users(x.Name)) > 0
		switch f := m.filters[tabInstalled].Get(); {
		case f == shelf.Wrong && text == "", f == shelf.Used && !used, f == shelf.Idle && used:
			continue
		}
		if shelf.Matches(m.find.Get(), x.Name, x.Label, x.About) {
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

// left are those of all that filter leaves.
func (m *machine) left(filter string) []core.SharedAgent {
	return slices.DeleteFunc(slices.Clone(m.shared.Value.Get().List), func(x core.SharedAgent) bool { return !shelf.Keeps(filter, m.has(x.Name)) })
}

func (m *machine) has(name string) bool {
	return slices.ContainsFunc(m.all.Value.Get(), func(x core.CodingAgent) bool { return x.Name == name })
}

// in is the folder that's open.
func (m *machine) in(filter string) string {
	return shelf.Open(m.folder.Get(), m.find.Get(), foldersOf(m.left(filter)))
}

func foldersOf(all []core.SharedAgent) (out []string) {
	for _, x := range all {
		out = append(out, x.Folder)
	}
	return out
}

func (m *machine) available(filter string) (out []entry) {
	find, in, all := m.find.Get(), m.in(filter), m.left(filter)
	searching := strings.TrimSpace(find) != ""
	if in == "" && !searching {
		for _, f := range shelf.Folders(foldersOf(all)) {
			out = append(out, entry{Folder: f.Name, Count: f.Count})
		}
	}
	for _, x := range all {
		e := entry{Is: x, Have: m.has(x.Name)}
		switch title := shelf.FolderTitle(x.Folder); {
		case !searching && x.Folder == in:
			out = append(out, e)
		case searching && shelf.Matches(find, x.Name, x.Title, x.About, title):
			e.In = title
			out = append(out, e)
		}
	}
	return out
}

func (m *machine) tabs() {
	filter := m.filters[tabAvailable]
	here, there := ui.NewMemoFunc(m.installed, nil), ui.NewMemoFunc(func() []entry { return m.available(filter.Get()) }, nil)
	ui.Watch(func() [2]string { return [2]string{m.find.Get(), m.filters[tabInstalled].Get()} }, func(_, _ [2]string) { m.pages[tabInstalled].Set(0) })
	ui.Watch(func() [3]string { return [3]string{m.find.Get(), filter.Get(), m.in(filter.Get())} }, func(_, _ [3]string) { m.pages[tabAvailable].Set(0) })
	ui.Watch(filter.Get, func(_, _ string) { m.folder.Set("") })
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
		ui.Column().Style(kit.Grow, s.MinWidth(200)).Children(func() { kit.SearchField(m.find, "Search the coding agents", "Search by name") })
		m.repos.Button()
	})
	page := func(body func()) func() {
		return func() { ui.Column().Style(kit.Wide, s.Gap(12)).Children(body) }
	}
	kit.Tabs(m.tab, "Coding agents", []kit.Tab{
		{Label: "Installed", Count: func() int { return len(here.Get()) }, View: page(func() { m.table(here.Get) }),
			Marked: "something's wrong with one", Mark: func() bool {
				return slices.ContainsFunc(m.all.Value.Get(), func(x core.CodingAgent) bool { text, _ := wrong(x); return text != "" })
			}},
		{Label: "Available", Count: func() int {
			if strings.TrimSpace(m.find.Get()) == "" {
				return len(m.left(filter.Get())) // whatever folder is open
			}
			return len(there.Get())
		}, View: page(func() {
			m.list(there.Get, filter, func(x core.SharedAgent) { m.adding.Set(&adding{on: m, SharedAgent: x}) })
		})},
	})
}

// loginFrom is the room from which the login has a column of its own; with less
// it's under the name.
const loginFrom = 620

// The table of those a machine has. A row ends with its menu.
var columns = []kit.Column{{Title: "Coding agent"}, {Title: "Login", Width: 215, From: loginFrom}, {Title: "Version", Width: 200}}

const menuWidth = 28

func (m *machine) table(here func() []core.CodingAgent) {
	shelf.Tools("Installed", func() string {
		return "What agents on " + forms.Where(m.host) + " can be. They are its own: its versions, scripts and repositories. One's program is downloaded when an agent first needs it."
	}, m.filters[tabInstalled],
		[]kit.Option{{Value: shelf.All, Label: "All"}, {Value: shelf.Used, Label: "Used by agents"}, {Value: shelf.Idle, Label: "Not used"}, {Value: shelf.Wrong, Label: "With a problem"}}, func() {
			kit.BusyButton(kit.Outline, kit.SM, icon.RefreshCw, "Look for updates", m.look.Busy, func() { m.look.Run(func() error { return m.a.Core.LookForCodingAgents(m.host) }, m.reload) })
		})
	kit.ErrorBox(func() string { return cmp.Or(m.all.Err.Get(), m.look.Err.Get()) })
	ui.Show(func() bool { return !m.all.Ready.Get() && m.all.Err.Get() == "" }, func() { kit.Spinner(18) })
	none := func() bool { return len(m.all.Value.Get()) == 0 }
	ui.Show(func() bool { return m.all.Ready.Get() && none() }, func() {
		ui.Row().Style(kit.Row, s.Gap(10)).Children(func() {
			ui.Text("You have none, so no agent can start.").Style(kit.Muted)
			kit.Button(kit.Outline, kit.SM, nil, "See what's available", func() { m.tab.Set(tabAvailable) })
		})
	})
	shelf.Nothing("coding agent", m.find, m.filters[tabInstalled], func() bool { return !none() && len(here()) == 0 })
	around := ui.Column().Style(kit.Wide, s.FontSize(14))
	size := around.Size()
	around.Children(func() {
		shelf.Pages[core.CodingAgent]{Title: "Installed", Head: func() { kit.Header(size, columns, func() float32 { return menuWidth + 12 }) },
			Page: m.pages[tabInstalled], All: here, Key: key, Row: func(x core.CodingAgent, _ bool) { m.row(x, size) }}.Show()
	})
}

// list is all there are that filter leaves (nil: those the user hasn't), each
// that they haven't with a button that calls add.
func (m *machine) list(there func() []entry, filter *ui.Signal[string], add func(core.SharedAgent)) {
	what := func() string {
		return "Coding agents people share, from " + shelf.From(m.repos.All(), m.repos.Fixed()) + "."
	}
	buttons := func() {
		kit.Button(kit.Outline, kit.SM, icon.FolderOpen, "From a file…", m.pick).Disabled(m.do.Busy).Tooltip("A .lua file, with what's beside it in a folder of its name")
		kit.BusyButton(kit.Outline, kit.SM, icon.RefreshCw, "Look for new ones", m.shared.Busy, func() {
			m.now.Store(true)
			m.shared.Reload()
		})
	}
	if filter != nil {
		shelf.Tools("Available", what, filter, shelf.Available, buttons)
	} else {
		filter = ui.NewSignal(shelf.New)
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
			ui.Text(what).Style(kit.Grow, kit.Small)
			buttons()
		})
	}
	kit.ErrorBox(func() string { return cmp.Or(m.shared.Err.Get(), m.shared.Value.Get().Error) }, 4)
	ui.Show(func() bool { return !m.shared.Ready.Get() && m.shared.Err.Get() == "" }, func() { kit.Spinner(18) })
	done := func() bool { return filter.Get() == shelf.New && len(m.left(shelf.New)) == 0 }
	ui.Show(func() bool { return m.shared.Ready.Get() && done() && m.shared.Value.Get().Error == "" }, func() { ui.Text("You have all of them.").Style(kit.Muted) })
	shelf.Nothing("coding agent", m.find, filter, func() bool { return m.shared.Ready.Get() && !done() && len(there()) == 0 })
	shelf.Within(func() string { return m.in(filter.Get()) }, func() { m.folder.Set("") })
	shelf.Pages[entry]{Title: "Available", Page: m.pages[tabAvailable], All: there, Key: key, Row: func(e entry, first bool) {
		if e.Folder != "" {
			shelf.Folder(e.Folder, kit.Plural(e.Count, "coding agent"), first, func() { m.folder.Set(e.Folder) })
			return
		}
		x := e.Is
		shelf.Row("The coding agent", x.Title, first, func() { ui.Text(kit.Visible(x.About)).Style(kit.Small) }, func() {
			if e.In != "" {
				kit.Badge(kit.Neutral, e.In)
			}
			if x.From != "" {
				kit.Badge(kit.Neutral, shelf.Called(x.From))
			}
		}, func() {
			switch {
			case e.Have:
				shelf.Installed()
			case x.Newer:
				ui.Text("Needs a newer agentyard").Style(kit.Small)
			default:
				kit.Button(kit.Outline, kit.SM, icon.Plus, "Add", func() { add(x) }).Label("Add " + x.Title).Disabled(m.add.Busy)
			}
		})
	}}.Show()
}

// row is one that the machine has.
func (m *machine) row(x core.CodingAgent, size ui.Reader[ui.Size]) {
	bad, why := wrong(x)
	cells := []func(){
		func() {
			ui.Column().Style(kit.Wide, s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
					ui.Text(kit.Visible(x.Label)).Style(s.FontWeight(s.Medium), kit.One).Tooltip(kit.Visible(x.About))
					if x.Own {
						kit.Badge(kit.Neutral, "Your version")
					}
					ui.Show(func() bool { return m.unsaved.Has(x.Name) }, func() { kit.Badge(kit.Warn, "Unsaved") })
				})
				t := ui.Text(func() string { return how(x) + " · " + m.usedBy(x.Name) }).Role(ui.RoleStatus).Style(kit.Small, s.MaxLines(2)).TooltipTruncated()
				switch said := more(x); {
				case bad != "":
					t.Style(s.TextColor(kit.Amber))
					t := ui.Text(kit.Calm(bad)).Style(s.FontSize(12), s.TextColor(kit.Amber), s.MaxLines(3)).Selectable()
					if why != "" {
						kit.Tip(t, why, "")
					}
				case said != "":
					ui.Text(kit.Calm(said)).Style(kit.Small, s.MaxLines(3)).Selectable()
				}
				ui.Show(func() bool { return size.Get().Width < loginFrom }, func() { m.login(x) })
			})
		},
		func() { m.login(x) },
		func() {
			if x.Broken == "" {
				m.versionMenu(x)
			}
		},
	}
	ui.Row().Role(ui.RoleRow).Label("The coding agent "+x.Label).Style(kit.Row, kit.Wide, shelf.Line, s.NoShrink(true), s.Gap(12), s.MinHeight(52), s.Padding(8, 8, 8, 16)).Children(func() {
		for i, c := range columns {
			c.Cell(size, func(look s.Attr) {
				ui.Row().Role(ui.RoleCell).Style(kit.Row, look).Children(cells[i])
			})
		}
		kit.IconButton(kit.SM, icon.MoreHorizontal, "More for "+x.Label, "", func() {}).Style(s.NoShrink(true)).Menu(kit.Menu(func() []kit.MenuItem {
			out := []kit.MenuItem{{Text: "Edit its script", Run: func() { m.edit(x.Name) }}}
			if x.Own {
				out = append(out, kit.MenuItem{Text: "Go back to the shared script…", Run: func() { m.restore(x.Name, x.Label) }})
			}
			if m.a.Machines() > 1 {
				out = append(out, kit.MenuItem{Text: "Use on all machines…", Run: func() { m.everywhere(x) }})
			}
			if by := ui.Untrack(func() []string { return m.users(x.Name) }); len(by) > 0 {
				return append(out, kit.MenuItem{}, kit.MenuItem{Text: "Remove: " + kit.Plural(len(by), "agent") + " would have to go first", Disabled: true})
			}
			return append(out, kit.MenuItem{}, kit.MenuItem{Text: "Remove…", Danger: true, Run: func() { m.remove(x) }})
		}))
	})
}

// usedBy says how many agents there are one.
func (m *machine) usedBy(name string) string {
	if n := len(m.users(name)); n > 0 {
		return "used by " + kit.Plural(n, "agent")
	}
	return "no agents yet"
}

// login is the cell with whose login agents that are one use, and the way to
// sign in where there's none.
func (m *machine) login(x core.CodingAgent) {
	ui.Dynamic(func() {
		v := m.offers.Get()
		l := forms.LoginOf(v, x.Name)
		switch {
		case !m.offers.Loaded() && m.offers.Err() == "":
			ui.Text("…").Style(kit.Muted)
			return
		case !m.offers.Loaded() || l == nil:
			ui.Text("not known").Style(kit.Small).Tooltip(m.offers.Err())
			return
		}
		ic, colour, text := forms.LoginState(*l)
		row := ui.Row().Style(kit.Row, kit.Wide, s.Wrap(true), s.MinWidth(0), s.Gap(6)).Children(func() {
			ui.Icon(ic).Style(kit.I14, s.NoShrink(true), s.TextColor(colour))
			ui.Text(text).Style(kit.Small, kit.Grow, s.MinWidth(80), s.MaxLines(2)).TooltipTruncated()
			forms.SignIn(m.a, m.offers, v, *l)
		})
		if tip := forms.LoginTip(*l); tip != "" {
			kit.Tip(row, tip, "")
		}
	})
}

// kept is the version that one stays on, "" for the newest that works.
func kept(x core.CodingAgent) string {
	if x.Wanted == "" && x.Program.Kept {
		return x.Program.Version
	}
	return x.Wanted
}

// other is the choice of a version that has to be typed.
const other = "\x00other"

// versionMenu chooses the version that the machine's agents are on.
func (m *machine) versionMenu(x core.CodingAgent) {
	p, now := x.Program, kept(x)
	pick := ui.NewSignal(now)
	back := func() { m.a.Post(func() { pick.Set(now) }) }
	ui.Watch(pick.Get, func(to, _ string) {
		switch to {
		case now:
		case other:
			back()
			m.asking.Set(&asking{m, x})
		default:
			m.act(func() error {
				err := m.a.Core.SetCodingAgent(m.host, x.Name, to)
				if err != nil {
					back()
				}
				return err
			})
		}
	})
	ui.Column().Style(kit.Wide).Children(func() {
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
