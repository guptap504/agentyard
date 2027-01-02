package connectors

// The page's tabs: the connectors that are here, each with its accounts, and
// all that people share, in folders. A search goes through both.
//
// People read two words: a connector is what they install (here a plugin: a
// script), an account is that with a login of theirs (here a connector).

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
	lua "github.com/guptap504/agentyard/internal/connectors"
)

// left is the shared plugins that their filter leaves.
func (v *view) left() []core.Plugin {
	return slices.DeleteFunc(slices.Clone(v.plugins.Value.Get().List), func(p core.Plugin) bool {
		return !shelf.Keeps(v.filters[tabAvailable].Get(), v.has(p.Name))
	})
}

func (v *view) has(name string) bool {
	return slices.ContainsFunc(v.all.Value.Get().Plugins, func(x core.ConnectorPlugin) bool { return x.Name == name })
}

// wrong says whether one is to be looked at: there's an update, or something's
// the matter with it or an account of it.
func (v *view) wrong(x core.ConnectorPlugin) bool {
	return x.Update || x.Broken != "" || slices.ContainsFunc(v.users(x.Name), func(c core.Connector) bool { return state(c)[0] == "warn" })
}

// entry is a row: a plugin that's here, a shared one, or a folder of those.
type entry struct {
	Is     int // here, there or folder
	Here   core.ConnectorPlugin
	Of     []account // Here's
	There  core.Plugin
	Have   bool // There is here too
	Folder string
	Count  int
	In     string // the folder it's in, said while searching
}

// account is what a row of one is made of; what else changes, it follows.
type account struct{ ID, Called string }

const (
	isHere = iota
	isThere
	isFolder
)

func (e entry) key() string {
	b, _ := json.Marshal(e)
	return string(b)
}

// folderOf is where a plugin that's here is among the shared ones.
func (v *view) folderOf(name string) string {
	for _, p := range v.plugins.Value.Get().List {
		if p.Name == name {
			return p.Folder
		}
	}
	return ""
}

func (v *view) installed() (out []entry) {
	find := v.find.Get()
	for _, x := range v.all.Value.Get().Plugins {
		if v.filters[tabInstalled].Get() == shelf.Wrong && !v.wrong(x) {
			continue
		}
		words := []string{x.Name, x.Title, x.About, shelf.FolderTitle(v.folderOf(x.Name))}
		for _, t := range x.Tools {
			words = append(words, t.Name)
		}
		e := entry{Is: isHere, Here: x}
		for _, a := range v.users(x.Name) {
			e.Of, words = append(e.Of, account{a.ID, a.Called}), append(words, a.Called)
			for _, t := range a.Tools { // an MCP server's are its account's
				words = append(words, t.Name)
			}
		}
		if shelf.Matches(find, words...) {
			out = append(out, e)
		}
	}
	// What can be updated is on the first page.
	slices.SortStableFunc(out, func(a, b entry) int {
		switch {
		case a.Here.Update == b.Here.Update:
			return 0
		case a.Here.Update:
			return -1
		}
		return 1
	})
	return out
}

// folders are those that what's left is in.
func (v *view) folders() (out []string) {
	for _, p := range v.left() {
		out = append(out, p.Folder)
	}
	return out
}

func (v *view) in() string { return shelf.Open(v.folder.Get(), v.find.Get(), v.folders()) }

func (v *view) available() (out []entry) {
	find, in := v.find.Get(), v.in()
	for _, p := range v.left() {
		if strings.TrimSpace(find) == "" {
			if p.Folder == in {
				out = append(out, entry{Is: isThere, There: p, Have: v.has(p.Name)})
			}
			continue
		}
		words := []string{p.Name, p.Title, p.About, shelf.FolderTitle(p.Folder)}
		if p.Connector != nil {
			for _, t := range p.Connector.Tools {
				words = append(words, t.Name)
			}
		}
		if shelf.Matches(find, words...) {
			out = append(out, entry{Is: isThere, There: p, Have: v.has(p.Name), In: shelf.FolderTitle(p.Folder)})
		}
	}
	if in != "" || strings.TrimSpace(find) != "" {
		return out
	}
	var first []entry
	for _, f := range shelf.Folders(v.folders()) {
		first = append(first, entry{Is: isFolder, Folder: f.Name, Count: f.Count})
	}
	return append(first, out...)
}

// The page's tabs.
const (
	tabInstalled = iota // what's here, with its accounts
	tabAvailable        // what people share
)

// tabs is the page: a search that goes through both.
func (v *view) tabs() {
	here, there := ui.NewMemoFunc(v.installed, nil), ui.NewMemoFunc(v.available, nil)
	ui.Watch(func() [2]string { return [2]string{v.find.Get(), v.filters[tabInstalled].Get()} }, func(_, _ [2]string) { v.pages[tabInstalled].Set(0) })
	ui.Watch(func() [3]string { return [3]string{v.find.Get(), v.filters[tabAvailable].Get(), v.in()} }, func(_, _ [3]string) { v.pages[tabAvailable].Set(0) })
	ui.Watch(v.filters[tabAvailable].Get, func(_, _ string) { v.folder.Set("") })
	ui.Watch(func() int { // after the one above, which goes to the first page
		if id := v.goTo.Get(); id != "" {
			if i := slices.IndexFunc(here.Get(), func(e entry) bool { return slices.ContainsFunc(e.Of, func(a account) bool { return a.ID == id }) }); i >= 0 {
				return i / shelf.PerPage
			}
		}
		return -1
	}, func(page, _ int) {
		if page >= 0 {
			v.pages[0].Set(page)
		}
	})
	ui.Row().Style(kit.Row, kit.Wide, s.Wrap(true), s.Gap(8)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(300)).Children(func() {
			kit.SearchField(v.find, "Search the connectors", "Search by name, account or tool")
		})
		kit.Button(kit.Outline, kit.SM, icon.Plus, "Add account…", func() { v.picking.Set(true) }).Style(s.NoShrink(true))
		v.repos.Button()
	})
	page := func(body func()) func() {
		return func() { ui.Column().Style(kit.Wide, s.Gap(12)).Children(body) }
	}
	kit.Tabs(v.tab, "Connectors", []kit.Tab{
		{Label: "Installed", Count: func() int { return len(here.Get()) }, View: page(func() { v.list(here.Get) }),
			Marked: "there's an update, or something's wrong with one", Mark: func() bool {
				return slices.ContainsFunc(v.all.Value.Get().Plugins, v.wrong)
			}},
		{Label: "Available", Count: func() int {
			if strings.TrimSpace(v.find.Get()) == "" {
				return len(v.left()) // whatever folder is open
			}
			return len(there.Get())
		}, View: page(func() { v.shared(there.Get) })},
	})
}

// refresh is the button that looks at what people share, and how that went.
func (v *view) refresh(label string) {
	kit.BusyButton(kit.Outline, kit.SM, icon.RefreshCw, label, v.plugins.Busy, func() {
		v.now.Store(true)
		v.plugins.Reload()
	})
}

func (v *view) wentWrong() {
	kit.ErrorBox(func() string { return cmp.Or(v.plugins.Err.Get(), v.plugins.Value.Get().Error) }, 4)
}

// list is what's on the machine.
func (v *view) list(here func() []entry) {
	shelf.Tools("Installed", func() string { return whatTheyDo(v.host) }, v.filters[tabInstalled],
		[]kit.Option{{Value: shelf.All, Label: "All"}, {Value: shelf.Wrong, Label: "Updates and problems"}}, func() { v.refresh("Look for updates") })
	kit.ErrorBox(v.all.Err.Get)
	v.wentWrong()
	ui.Show(func() bool { return !v.all.Ready.Get() && v.all.Err.Get() == "" }, func() { kit.Spinner(18) })
	none := func() bool { return len(v.all.Value.Get().Plugins) == 0 }
	ui.Show(func() bool { return v.all.Ready.Get() && none() }, func() {
		ui.Row().Style(kit.Row, s.Gap(10)).Children(func() {
			ui.Text("No accounts live on " + forms.Where(v.host) + " yet. Add one that's available, or an MCP server.").Style(kit.Muted)
			kit.Button(kit.Outline, kit.SM, nil, "See what's available", func() { v.tab.Set(tabAvailable) })
		})
	})
	shelf.Nothing("connector", v.find, v.filters[tabInstalled], func() bool { return !none() && len(here()) == 0 })
	shelf.Pages[entry]{Title: "Installed", Boxes: true, Page: v.pages[tabInstalled], All: here, Key: entry.key, Row: v.entry}.Show()
}

// shared is the plugins people share, in folders.
func (v *view) shared(there func() []entry) {
	shelf.Tools("Available", func() string {
		return "Connectors people share, from " + shelf.From(v.repos.All(), v.repos.Fixed()) + ". Adding one copies it to " + forms.Where(v.host) + ". It changes only when you choose Update."
	}, v.filters[tabAvailable], shelf.Available, func() {
		v.own(kit.SM)
		v.refresh("Look for new ones")
	})
	v.wentWrong()
	ui.Show(func() bool { return !v.plugins.Ready.Get() && v.plugins.Err.Get() == "" }, func() { kit.Spinner(18) })
	shelf.Nothing("connector", v.find, v.filters[tabAvailable], func() bool { return v.plugins.Ready.Get() && len(there()) == 0 })
	shelf.Within(v.in, func() { v.folder.Set("") })
	shelf.Pages[entry]{Title: "Available", Page: v.pages[tabAvailable], All: there, Key: entry.key, Row: v.entry}.Show()
}

func (v *view) entry(e entry, first bool) {
	switch e.Is {
	case isHere:
		v.here(e.Here, e.Of)
	case isThere:
		x := e.There
		shelf.Row("The connector", x.Title, first, func() {
			ui.Text(kit.Visible(x.About)).Style(kit.Small)
		}, func() {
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
				kit.Button(kit.Outline, kit.SM, icon.Plus, "Add", func() { v.look(x.Name) }).Label("Add " + x.Title).Disabled(v.add.Busy)
			}
		})
	default:
		shelf.Folder(e.Folder, kit.Plural(e.Count, "connector"), first, func() { v.folder.Set(e.Folder) })
	}
}

// here is a plugin that's on the machine, with its accounts under it.
func (v *view) here(x core.ConnectorPlugin, accounts []account) {
	ui.Column().Style(kit.Wide, shelf.Box).Children(func() {
		shelf.Row("The connector", x.Title, true, func() {
			if x.Broken != "" {
				ui.Text(x.Broken).Style(kit.Small)
				return
			}
			about := kit.Visible(x.About)
			if x.MCP != "" {
				about = strings.TrimPrefix(about+" · The MCP server "+strings.Join(x.Hosts, ""), " · ")
			}
			ui.Text(about).Style(kit.Small)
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
				kit.Button(kit.Default, kit.SM, icon.Download, "Update", func() { v.look(x.Name) }).Label("Update " + x.Title).Disabled(v.add.Busy)
			}
			// Without a sign-in, a second is as the first.
			if x.Broken == "" && (x.Sign.Kind != lua.SignNone || len(accounts) == 0) {
				kit.Button(kit.Outline, kit.SM, icon.Plus, "Add account", func() { v.another(x.Name, x.Title) }).Label("Add account for " + x.Title)
			}
			kit.IconButton(kit.SM, icon.MoreHorizontal, "More for the connector "+x.Title, "", func() {}).Menu(kit.Menu(func() []kit.MenuItem {
				out := []kit.MenuItem{{Text: "Edit its script", Run: func() { v.edit(x.Name) }}}
				if x.Changed {
					out = append(out, kit.MenuItem{Text: "Go back to the shared version…", Run: func() { v.goBack(x) }})
				}
				if x.Broken == "" && v.a.Machines() > 1 {
					out = append(out, kit.MenuItem{Text: "Use on all machines…", Run: func() { v.toAll(x) }})
				}
				return append(out, kit.MenuItem{}, kit.MenuItem{Text: "Remove the connector…", Danger: true, Run: func() { v.removePlugin(x) }})
			}))
		})
		for _, a := range accounts {
			v.account(a)
		}
		if len(accounts) == 0 && x.Broken == "" {
			ui.Text("It has no account yet, so no agent can use it.").Style(kit.Wide, kit.Small, shelf.Line, s.Padding(10, 16))
		}
	})
}

// account is a row under its connector, which opens it in a sheet beside the
// list.
func (v *view) account(a account) {
	id := a.ID
	row := ui.Row().Role(ui.RoleGroup).Label("The account "+a.Called).Style(kit.Row, kit.Wide, s.NoShrink(true), s.Padding(0, 12, 0, 0), s.Gap(4), shelf.Line, s.Hover(s.Background(kit.AccentHalf)), s.Dynamic(func() s.Attr {
		if v.at.Get() == id {
			return s.Background(kit.Accent)
		}
		return s.Attr{}
	})).Children(func() {
		ui.ButtonBase().Label(a.Called).Expanded(func() bool { return v.at.Get() == id }).OnClick(func() {
			if v.at.Peek() == id {
				v.at.Set("")
			} else {
				v.at.Set(id)
			}
		}).Style(kit.Row, kit.Grow, s.Justify(s.Start), s.Gap(10), s.Padding(10, 8, 10, 16)).Children(func() {
			ui.Icon(icon.KeyRound).Style(kit.I14, kit.Muted)
			ui.Text(kit.Visible(a.Called)).Style(s.FontSize(14), kit.One)
			v.badge(id)
			ui.Text(func() string {
				if who := v.who(id, 2); who != "" || !v.got(id).Signed {
					return who
				}
				return "no agents yet"
			}).Style(kit.Small, kit.One, kit.Grow, s.TextAlign(s.End))
			ui.Icon(icon.ChevronRight).Style(kit.I16, kit.Muted)
		})
		kit.IconButton(kit.SM, icon.MoreHorizontal, "More for "+a.Called, "", func() {}).Menu(kit.Menu(func() []kit.MenuItem {
			out := []kit.MenuItem{{Text: "Rename…", Run: func() {
				v.called.Set(a.Called)
				v.calling.Set(&calling{id: id, was: a.Called})
			}}}
			if len(ui.Untrack(v.elsewhere)) > 0 {
				out = append(out, kit.MenuItem{Text: "Move to another machine…", Run: func() { v.askWhere(id) }})
			}
			return append(out, kit.MenuItem{}, kit.MenuItem{Text: "Remove the account…", Danger: true, Run: func() { v.remove(v.peek(id)) }})
		}))
	})
	scroll := func() {
		v.a.Post(func() {
			if row.Valid() && v.goTo.Peek() == id {
				v.goTo.Set("")
				row.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Start})
			}
		})
	}
	ui.Watch(func() bool { return v.goTo.Get() == id }, func(on, _ bool) {
		if on {
			scroll()
		}
	})
	if v.goTo.Peek() == id {
		scroll()
	}
}
