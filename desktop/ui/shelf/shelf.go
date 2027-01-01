// Package shelf is what the pages have in common where the user adds things
// that people share, such as connectors and coding agents: what's here, and
// all there is, in folders, each list filtered and a page at a time.
package shelf

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// PerPage is how many a page of a list has.
const PerPage = 10

var (
	// Box is around what's here, and around the list of what isn't.
	Box = s.Of(s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(12), s.Overflow(s.Clip), s.NoShrink(true))
	// Line is above a row in one, but for the first.
	Line = s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border))
)

// FolderTitle is a folder's name as people read it.
func FolderTitle(name string) string {
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + strings.ReplaceAll(name[1:], "_", " ")
}

// Matches says that each word of what's searched is in one of texts.
func Matches(find string, texts ...string) bool {
	all := strings.ToLower(strings.Join(texts, "\n"))
	for w := range strings.FieldsSeq(strings.ToLower(find)) {
		if !strings.Contains(all, w) {
			return false
		}
	}
	return true
}

// Pages is a list, a page at a time, as rows of one box under Head if it has
// one. With Boxes each is in a box of its own, which Row makes.
type Pages[E any] struct {
	Title string
	Boxes bool
	Head  func()
	Page  *ui.Signal[int]
	All   func() []E
	Key   func(E) string
	Row   func(e E, first bool) // first: nothing is above it in the box
}

// Show makes it, or nothing if it's empty.
func (p Pages[E]) Show() {
	last := func() int { return max(len(p.All())-1, 0) / PerPage }
	at := func() int { return min(p.Page.Get(), last()) }
	type item struct {
		is    E
		first bool
	}
	ui.Show(func() bool { return len(p.All()) > 0 }, func() {
		ui.Column().Role(ui.RoleGroup).Label(p.Title).Style(kit.Wide, s.Gap(8)).Children(func() {
			look := Box
			if p.Boxes {
				look = s.Gap(12)
			}
			list := ui.Column().Style(kit.Wide, look)
			if p.Head != nil {
				list.Role(ui.RoleTable).Label(p.Title)
			}
			list.Children(func() {
				if p.Head != nil {
					p.Head()
				}
				ui.For(func() (out []item) {
					l, n := p.All(), at()*PerPage
					for i, e := range l[min(n, len(l)):min(n+PerPage, len(l))] {
						out = append(out, item{e, i == 0 && p.Head == nil})
					}
					return out
				}, func(x item) string { return strconv.FormatBool(x.first) + p.Key(x.is) }, func(x item) { p.Row(x.is, x.first) })
			})
			ui.Show(func() bool { return last() > 0 }, func() {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
					ui.Text(func() string {
						n := at() * PerPage
						return fmt.Sprintf("%d–%d of %d", n+1, min(n+PerPage, len(p.All())), len(p.All()))
					}).Style(kit.Grow, kit.Small)
					kit.Button(kit.Outline, kit.XS, nil, "Previous", func() { p.Page.Set(ui.Untrack(at) - 1) }).Label("Previous, " + p.Title).Disabled(func() bool { return at() == 0 })
					kit.Button(kit.Outline, kit.XS, nil, "Next", func() { p.Page.Set(ui.Untrack(at) + 1) }).Label("Next, " + p.Title).Disabled(func() bool { return at() == last() })
				})
			})
		})
	})
}

// What a list's filter leaves.
const (
	All   = ""
	Wrong = "wrong" // those to look at
	Used  = "used"
	Idle  = "idle"
	New   = "new" // those the user doesn't have
	Have  = "have"
)

// Available are the filters of those that people share.
var Available = []kit.Option{{Value: All, Label: "All"}, {Value: New, Label: "Not installed"}, {Value: Have, Label: "Installed"}}

// Keeps says whether filter, of Available, leaves one that the user has or not.
func Keeps(filter string, have bool) bool { return filter == All || (filter == Have) == have }

// Tools is what stands over a list: what it is, which of it shows, and buttons.
func Tools(title string, what func() string, filter *ui.Signal[string], filters []kit.Option, buttons func()) {
	ui.Text(what).Style(kit.Wide, kit.Small)
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
		ui.Column().Style(s.Width(190), s.Shrink(1), s.MinWidth(0)).Children(func() {
			kit.Select(filter, "Which to show, "+title, func() []kit.Option { return filters })
		})
		ui.Box().Style(kit.Grow)
		buttons()
	})
}

// Installed stands in the place of Add for one that the user has.
func Installed() {
	ui.Row().Style(kit.Row, s.Gap(6), s.NoShrink(true), s.Padding(0, 8)).Children(func() {
		ui.Icon(icon.Check).Style(kit.I14, kit.Muted)
		ui.Text("Installed").Style(kit.Small)
	})
}

// Row is one of them: its title and badges, its text, and its buttons. kind
// is what it is, as "The connector".
func Row(kind, title string, first bool, text, badges, buttons func()) {
	row := ui.Row().Role(ui.RoleGroup).Label(kind+" "+title).Style(kit.Row, kit.Wide, s.NoShrink(true), s.Gap(8), s.Padding(14, 12, 14, 16))
	if !first {
		row.Style(Line)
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

// Folder is a folder of those to add. holds is what it has, as "3 connectors".
func Folder(name, holds string, first bool, open func()) {
	title := FolderTitle(name)
	b := ui.ButtonBase().Label("The folder "+title).Style(kit.Row, kit.Wide, s.Justify(s.Start), s.NoShrink(true), s.Gap(10), s.Padding(14, 14, 14, 16), s.Hover(s.Background(kit.AccentHalf))).OnClick(open).Children(func() {
		ui.Icon(icon.Folder).Style(kit.I16, kit.Muted)
		ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Medium), kit.Grow, kit.One)
		ui.Text(holds).Style(kit.Small)
		ui.Icon(icon.ChevronRight).Style(kit.I16, kit.Muted)
	})
	if !first {
		b.Style(Line)
	}
}

// Within is the way back from the folder that's open ("": none).
func Within(folder func() string, back func()) {
	ui.Show(func() bool { return folder() != "" }, func() {
		ui.Row().Style(kit.Row, s.Gap(4), s.MinHeight(18)).Children(func() {
			ui.ButtonBase().Label("Back to all available").Style(s.Radius(4), s.Hover(s.Underline(true))).OnClick(back).Children(func() { ui.Text("Available").Style(kit.Small, s.FontWeight(s.Medium)) })
			ui.Icon(icon.ChevronRight).Style(kit.I14, kit.Muted)
			ui.Text(func() string { return FolderTitle(folder()) }).Style(kit.Small, s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))
		})
	})
}

// Nothing says that there's none of what's searched for, or that filter
// leaves. kind is as "connector".
func Nothing(kind string, find, filter *ui.Signal[string], none func() bool) {
	what := func() string { return strings.TrimSpace(find.Get()) }
	ui.Show(func() bool { return (what() != "" || filter.Get() != All) && none() }, func() {
		ui.Text(func() string {
			if what() == "" {
				return "No " + kind + " here is one of those."
			}
			return "No " + kind + " here matches " + what() + "."
		}).Style(kit.Muted, s.FontSize(14))
	})
}

// Open is the folder that's open of those in. One that everything was added
// from is no more, and a search goes through all.
func Open(at, find string, in []string) string {
	if strings.TrimSpace(find) != "" || !slices.Contains(in, at) {
		return ""
	}
	return at
}

// Foldered is a folder, and how many it has.
type Foldered struct {
	Name  string
	Count int
}

// Folders are those of in, with how many are in each.
func Folders(in []string) (out []Foldered) {
	for _, f := range slices.Compact(slices.Sorted(slices.Values(in))) {
		if f == "" {
			continue
		}
		n := 0
		for _, x := range in {
			if x == f {
				n++
			}
		}
		out = append(out, Foldered{f, n})
	}
	return out
}
