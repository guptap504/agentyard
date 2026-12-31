package connectors

// The plugins: those on this computer, and those people share, in folders. A
// search goes through all of them.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	lua "github.com/guptap504/agentyard/internal/connectors"
)

const perPage = 10

// left is the shared plugins that aren't here.
func (v *view) left() []core.Plugin {
	have, all := v.all.Value.Get().Plugins, v.plugins.Value.Get().List
	return slices.DeleteFunc(slices.Clone(all), func(p core.Plugin) bool {
		return slices.ContainsFunc(have, func(x core.ConnectorPlugin) bool { return x.Name == p.Name })
	})
}

// folderTitle is a folder's name as people read it.
func folderTitle(name string) string {
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + strings.ReplaceAll(name[1:], "_", " ")
}

// matches says that each word of what's searched is in one of texts.
func matches(find string, texts ...string) bool {
	all := strings.ToLower(strings.Join(texts, "\n"))
	for w := range strings.FieldsSeq(strings.ToLower(find)) {
		if !strings.Contains(all, w) {
			return false
		}
	}
	return true
}

// entry is a row: a plugin that's here, one that isn't, or a folder of those.
type entry struct {
	First  bool
	Is     int // here, there or folder
	Here   core.ConnectorPlugin
	There  core.Plugin
	Folder string
	Count  int
	In     string // the folder it's in, said while searching
}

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
		words := []string{x.Name, x.Title, x.About, folderTitle(v.folderOf(x.Name))}
		for _, t := range x.Tools {
			words = append(words, t.Name)
		}
		if matches(find, words...) {
			out = append(out, entry{Is: isHere, Here: x})
		}
	}
	return out
}

// in is the folder that's open. One that everything was added from is no more.
func (v *view) in() string {
	at := v.folder.Get()
	if v.find.Get() != "" || !slices.ContainsFunc(v.left(), func(p core.Plugin) bool { return p.Folder == at }) {
		return ""
	}
	return at
}

func (v *view) available() (out []entry) {
	find, in := v.find.Get(), v.in()
	folders := map[string]int{}
	for _, p := range v.left() {
		if strings.TrimSpace(find) == "" {
			if p.Folder == in {
				out = append(out, entry{Is: isThere, There: p})
			} else if in == "" {
				folders[p.Folder]++
			}
			continue
		}
		words := []string{p.Name, p.Title, p.About, folderTitle(p.Folder)}
		if p.Connector != nil {
			for _, t := range p.Connector.Tools {
				words = append(words, t.Name)
			}
		}
		if matches(find, words...) {
			out = append(out, entry{Is: isThere, There: p, In: folderTitle(p.Folder)})
		}
	}
	var first []entry
	for name, n := range folders {
		first = append(first, entry{Is: isFolder, Folder: name, Count: n})
	}
	slices.SortFunc(first, func(a, b entry) int { return cmp.Compare(a.Folder, b.Folder) })
	return append(first, out...)
}

// scripts is the plugins: those that are here, then the others.
func (v *view) scripts() {
	from := func() string { return cmp.Or(v.plugins.Value.Get().From, lua.PluginsRepo) }
	here, there := ui.NewMemoFunc(v.installed, nil), ui.NewMemoFunc(v.available, nil)
	any := func() bool { return len(v.left())+len(v.all.Value.Get().Plugins) > 0 }
	ui.Watch(func() [2]string { return [2]string{v.find.Get(), v.in()} }, func(now, was [2]string) {
		if now[0] != was[0] {
			v.pages[0].Set(0)
		}
		if now != was {
			v.pages[1].Set(0)
		}
	})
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
		ui.Show(any, func() { kit.SearchField(v.find, "Search the plugins", "Search by name, service or tool") })
		ui.Show(func() bool { return !v.plugins.Ready.Get() && v.plugins.Err.Get() == "" }, func() { kit.Spinner(18) })
		ui.Show(func() bool {
			return strings.TrimSpace(v.find.Get()) != "" && any() && len(here.Get())+len(there.Get()) == 0
		}, func() {
			ui.Text(func() string { return "No plugin matches " + strings.TrimSpace(v.find.Get()) + "." }).Style(kit.Muted, s.FontSize(14))
		})
		v.shelf("On this computer", here.Get, v.pages[0], nil)
		v.shelf("Available", there.Get, v.pages[1], func() {
			ui.ButtonBase().Label("Back to all available").Style(s.Radius(4), s.Hover(s.Underline(true))).OnClick(func() { v.folder.Set("") }).Children(func() { ui.Text("Available").Style(kit.Small, s.FontWeight(s.Medium)) })
			ui.Icon(icon.ChevronRight).Style(kit.I14, kit.Muted)
			ui.Text(func() string { return folderTitle(v.in()) }).Style(kit.Small, s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))
		})
	})
}

// shelf is a list of them with a title, a page at a time. where, if any, is
// its title in a folder.
func (v *view) shelf(title string, all func() []entry, page *ui.Signal[int], where func()) {
	last := func() int { return max(len(all())-1, 0) / perPage }
	at := func() int { return min(page.Get(), last()) }
	ui.Show(func() bool { return len(all()) > 0 }, func() {
		ui.Column().Role(ui.RoleGroup).Label(title).Style(kit.Wide, s.Gap(6), s.Margin(4, 0, 0, 0)).Children(func() {
			ui.Row().Style(kit.Row, s.Gap(4), s.MinHeight(18)).Children(func() {
				name := func() { ui.Text(title).Style(kit.Small, s.FontWeight(s.Medium)) }
				if where == nil {
					name()
					return
				}
				ui.Show(func() bool { return v.in() != "" }, where, name)
			})
			ui.Column().Style(kit.Wide, bordered).Children(func() {
				ui.For(func() []entry {
					l, n := all(), at()*perPage
					l = slices.Clone(l[n:min(n+perPage, len(l))])
					l[0].First = true
					return l
				}, entry.key, v.entry)
			})
			ui.Show(func() bool { return last() > 0 }, func() {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
					ui.Text(func() string {
						n := at() * perPage
						return fmt.Sprintf("%d–%d of %d", n+1, min(n+perPage, len(all())), len(all()))
					}).Style(kit.Grow, kit.Small)
					kit.Button(kit.Outline, kit.XS, nil, "Previous", func() { page.Set(ui.Untrack(at) - 1) }).Label("Previous, " + title).Disabled(func() bool { return at() == 0 })
					kit.Button(kit.Outline, kit.XS, nil, "Next", func() { page.Set(ui.Untrack(at) + 1) }).Label("Next, " + title).Disabled(func() bool { return at() == last() })
				})
			})
		})
	})
}

var line = s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border))

func (v *view) entry(e entry) {
	switch e.Is {
	case isHere:
		v.here(e.Here, e.First)
	case isThere:
		x := e.There
		v.plugin(x.Title, e.First, func() {
			ui.Text(kit.Visible(x.About)).Style(kit.Small)
		}, func() {
			if e.In != "" {
				kit.Badge(kit.Neutral, e.In)
			}
		}, func() {
			if x.Newer {
				ui.Text("Needs a newer agentyard").Style(kit.Small)
				return
			}
			kit.Button(kit.Outline, kit.SM, icon.Plus, "Add", func() { v.look(x.Name) }).Label("Add " + x.Title).Disabled(v.add.Busy)
		})
	default:
		title := folderTitle(e.Folder)
		b := ui.ButtonBase().Label("The folder "+title).Style(kit.Row, kit.Wide, s.Justify(s.Start), s.NoShrink(true), s.Gap(10), s.Padding(14, 14, 14, 16), s.Hover(s.Background(kit.AccentHalf))).OnClick(func() { v.folder.Set(e.Folder) }).Children(func() {
			ui.Icon(icon.Folder).Style(kit.I16, kit.Muted)
			ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Medium), kit.Grow, kit.One)
			ui.Text(kit.Plural(e.Count, "plugin")).Style(kit.Small)
			ui.Icon(icon.ChevronRight).Style(kit.I16, kit.Muted)
		})
		if !e.First {
			b.Style(line)
		}
	}
}

// plugin is a row with one: its title and badges, its text, and its buttons.
func (v *view) plugin(title string, first bool, text, badges, buttons func()) {
	row := ui.Row().Role(ui.RoleGroup).Label("The plugin "+title).Style(kit.Row, kit.Wide, s.NoShrink(true), s.Gap(8), s.Padding(14, 12, 14, 16))
	if !first {
		row.Style(line)
	}
	row.Children(func() {
		ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
			ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
				ui.Text(kit.Visible(title)).Style(s.FontSize(14), s.FontWeight(s.Medium), kit.One)
				badges()
			})
			text()
		})
		buttons()
	})
}

// here is a plugin that's on this computer.
func (v *view) here(x core.ConnectorPlugin, first bool) {
	v.plugin(x.Title, first, func() {
		if x.Broken != "" {
			ui.Text(x.Broken).Style(kit.Small)
			return
		}
		about := kit.Visible(x.About)
		if x.MCP != "" {
			about = strings.TrimPrefix(about+" · The MCP server "+strings.Join(x.Hosts, ""), " · ")
		}
		ui.Text(about).Style(kit.Small)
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
