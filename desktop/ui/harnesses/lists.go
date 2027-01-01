package harnesses

// The page's tabs, as the connectors' page has them: what the user has, in a
// table, and all there are, in folders. A search goes through both.

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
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

func (v *view) installed() (out []core.CodingAgent) {
	for _, x := range v.all.Value.Get() {
		text, _ := wrong(x)
		used := len(v.users(x.Name)) > 0
		switch f := v.filters[tabInstalled].Get(); {
		case f == shelf.Wrong && text == "", f == shelf.Used && !used, f == shelf.Idle && used:
			continue
		}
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

// left are those of all that filter leaves.
func (v *view) left(filter string) []core.SharedAgent {
	return slices.DeleteFunc(slices.Clone(v.shared.Value.Get().List), func(x core.SharedAgent) bool { return !shelf.Keeps(filter, v.has(x.Name)) })
}

func (v *view) has(name string) bool {
	return slices.ContainsFunc(v.all.Value.Get(), func(x core.CodingAgent) bool { return x.Name == name })
}

// in is the folder that's open.
func (v *view) in(filter string) string {
	return shelf.Open(v.folder.Get(), v.find.Get(), foldersOf(v.left(filter)))
}

func foldersOf(all []core.SharedAgent) (out []string) {
	for _, x := range all {
		out = append(out, x.Folder)
	}
	return out
}

func (v *view) available(filter string) (out []entry) {
	find, in, all := v.find.Get(), v.in(filter), v.left(filter)
	searching := strings.TrimSpace(find) != ""
	if in == "" && !searching {
		for _, f := range shelf.Folders(foldersOf(all)) {
			out = append(out, entry{Folder: f.Name, Count: f.Count})
		}
	}
	for _, x := range all {
		e := entry{Is: x, Have: v.has(x.Name)}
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

func (v *view) tabs() {
	filter := v.filters[tabAvailable]
	here, there := ui.NewMemoFunc(v.installed, nil), ui.NewMemoFunc(func() []entry { return v.available(filter.Get()) }, nil)
	ui.Watch(func() [2]string { return [2]string{v.find.Get(), v.filters[tabInstalled].Get()} }, func(_, _ [2]string) { v.pages[tabInstalled].Set(0) })
	ui.Watch(func() [3]string { return [3]string{v.find.Get(), filter.Get(), v.in(filter.Get())} }, func(_, _ [3]string) { v.pages[tabAvailable].Set(0) })
	ui.Watch(filter.Get, func(_, _ string) { v.folder.Set("") })
	kit.SearchField(v.find, "Search the coding agents", "Search by name")
	page := func(body func()) func() {
		return func() { ui.Column().Style(kit.Wide, s.Gap(12)).Children(body) }
	}
	kit.Tabs(v.tab, "Coding agents", []kit.Tab{
		{Label: "Installed", Count: func() int { return len(here.Get()) }, View: page(func() { v.table(here.Get) }),
			Marked: "something's wrong with one", Mark: func() bool {
				return slices.ContainsFunc(v.all.Value.Get(), func(x core.CodingAgent) bool { text, _ := wrong(x); return text != "" })
			}},
		{Label: "Available", Count: func() int {
			if strings.TrimSpace(v.find.Get()) == "" {
				return len(v.left(filter.Get())) // whatever folder is open
			}
			return len(there.Get())
		}, View: page(func() {
			v.list(there.Get, filter, func(x core.SharedAgent) { v.adding.Set(&adding{SharedAgent: x}) })
		})},
	})
}

// The table of those the user has. A row ends with its menu.
var columns = []kit.Column{{Title: "Coding agent"}, {Title: "Status", Width: 130, From: 600}, {Title: "Agents", Width: 52, From: 680}, {Title: "Version", Width: 215}}

const menuWidth = 28

func (v *view) table(here func() []core.CodingAgent) {
	shelf.Tools("Installed", func() string { return whatTheyAre }, v.filters[tabInstalled],
		[]kit.Option{{Value: shelf.All, Label: "All"}, {Value: shelf.Used, Label: "Used by agents"}, {Value: shelf.Idle, Label: "Not used"}, {Value: shelf.Wrong, Label: "With a problem"}}, func() {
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
	shelf.Nothing("coding agent", v.find, v.filters[tabInstalled], func() bool { return !none() && len(here()) == 0 })
	around := ui.Column().Style(kit.Wide, s.FontSize(14))
	size := around.Size()
	around.Children(func() {
		shelf.Pages[core.CodingAgent]{Title: "Installed", Head: func() { kit.Header(size, columns, func() float32 { return menuWidth + 12 }) },
			Page: v.pages[tabInstalled], All: here, Key: key, Row: func(x core.CodingAgent, _ bool) { v.row(x, size) }}.Show()
	})
}

// list is all there are that filter leaves (nil: those the user hasn't), each
// that they haven't with a button that calls add.
func (v *view) list(there func() []entry, filter *ui.Signal[string], add func(core.SharedAgent)) {
	from := func() string { return cmp.Or(v.shared.Value.Get().From, plugins.Repo) }
	what := func() string { return "Coding agents people share, in " + strings.TrimPrefix(from(), "https://") + "." }
	buttons := func() {
		kit.Button(kit.Outline, kit.SM, icon.FolderOpen, "From a file…", v.pick).Disabled(v.do.Busy).Tooltip("A .lua file, with what's beside it in a folder of its name")
		kit.BusyButton(kit.Outline, kit.SM, icon.RefreshCw, "Look for new ones", v.shared.Busy, func() {
			v.now.Store(true)
			v.shared.Reload()
		})
		kit.IconButton(kit.SM, icon.ExternalLink, "Where they're shared", "", func() {
			if at := ui.Untrack(from); strings.HasPrefix(at, "https://") {
				v.a.OpenLink(at)
			} else {
				v.a.Act("Showing the coding agents", func() error { return v.a.Sys.Reveal(at) })
			}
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
	kit.ErrorBox(func() string { return cmp.Or(v.shared.Err.Get(), v.shared.Value.Get().Error) }, 4)
	ui.Show(func() bool { return !v.shared.Ready.Get() && v.shared.Err.Get() == "" }, func() { kit.Spinner(18) })
	done := func() bool { return filter.Get() == shelf.New && len(v.left(shelf.New)) == 0 }
	ui.Show(func() bool { return v.shared.Ready.Get() && done() && v.shared.Value.Get().Error == "" }, func() { ui.Text("You have all of them.").Style(kit.Muted) })
	shelf.Nothing("coding agent", v.find, filter, func() bool { return v.shared.Ready.Get() && !done() && len(there()) == 0 })
	shelf.Within(func() string { return v.in(filter.Get()) }, func() { v.folder.Set("") })
	shelf.Pages[entry]{Title: "Available", Page: v.pages[tabAvailable], All: there, Key: key, Row: func(e entry, first bool) {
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
			switch {
			case e.Have:
				shelf.Installed()
			case x.Newer:
				ui.Text("Needs a newer agentyard").Style(kit.Small)
			default:
				kit.Button(kit.Outline, kit.SM, icon.Plus, "Add", func() { add(x) }).Label("Add " + x.Title).Disabled(v.add.Busy)
			}
		})
	}}.Show()
}

// row is one that the user has.
func (v *view) row(x core.CodingAgent, size ui.Reader[ui.Size]) {
	bad, why := wrong(x)
	cells := []func(){
		func() {
			ui.Column().Style(kit.Wide, s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
					ui.Text(kit.Visible(x.Label)).Style(s.FontWeight(s.Medium), kit.One).TooltipTruncated()
					if x.Own {
						kit.Badge(kit.Neutral, "Your version")
					}
					ui.Show(func() bool { return v.unsaved.Has(x.Name) }, func() { kit.Badge(kit.Warn, "Unsaved") })
				})
				switch said := more(x); {
				case bad != "":
					t := ui.Text(kit.Calm(bad)).Style(s.FontSize(12), s.TextColor(kit.Amber), s.MaxLines(3)).Selectable()
					if why != "" {
						kit.Tip(t, why, "")
					}
				case said != "":
					ui.Text(kit.Calm(said)).Style(kit.Small, s.MaxLines(3)).Selectable()
				default:
					ui.Text(kit.Visible(x.About)).Style(kit.Small, kit.One).TooltipTruncated()
				}
				ui.For(func() (out []core.AgentAway) {
					for _, y := range v.away.Value.Get() {
						if y.Name == x.Name {
							out = append(out, y)
						}
					}
					return out
				}, key, func(y core.AgentAway) {
					ui.Text(kit.Visible(y.Host)+" has "+harness.Plain(y.Is.Version)+": "+kit.Calm(y.Is.Text())).Style(kit.Small, s.MaxLines(3)).Selectable()
				})
			})
		},
		func() {
			t := ui.Text(how(x)).Role(ui.RoleStatus).Style(s.FontSize(12), kit.One).TooltipTruncated()
			if bad != "" {
				t.Style(s.TextColor(kit.Amber))
			} else {
				t.Style(kit.Muted)
			}
		},
		func() {
			ui.Text(func() string { return strconv.Itoa(len(v.users(x.Name))) }).Style(s.FontSize(12), kit.Muted)
		},
		func() {
			if x.Broken == "" {
				v.versionMenu(x)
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
