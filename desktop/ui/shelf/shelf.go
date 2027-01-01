// Package shelf is what the pages have in common where the user adds things
// that people share, such as connectors and coding agents: what's here, each
// in a box of its own, and what there is to add, in folders, each list a page
// at a time.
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

// Pages is a list, a page at a time. With boxes each is in one of its own,
// which row makes; else they're rows of one. first says which begins it.
func Pages[E any](title string, boxes bool, page *ui.Signal[int], all func() []E, key func(E) string, row func(e E, first bool)) {
	last := func() int { return max(len(all())-1, 0) / PerPage }
	at := func() int { return min(page.Get(), last()) }
	type item struct {
		is    E
		first bool
	}
	ui.Show(func() bool { return len(all()) > 0 }, func() {
		ui.Column().Role(ui.RoleGroup).Label(title).Style(kit.Wide, s.Gap(6)).Children(func() {
			look := Box
			if boxes {
				look = s.Gap(12)
			}
			ui.Column().Style(kit.Wide, look).Children(func() {
				ui.For(func() (out []item) {
					l, n := all(), at()*PerPage
					for i, e := range l[min(n, len(l)):min(n+PerPage, len(l))] {
						out = append(out, item{e, i == 0})
					}
					return out
				}, func(x item) string { return strconv.FormatBool(x.first) + key(x.is) }, func(x item) { row(x.is, x.first) })
			})
			ui.Show(func() bool { return last() > 0 }, func() {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
					ui.Text(func() string {
						n := at() * PerPage
						return fmt.Sprintf("%d–%d of %d", n+1, min(n+PerPage, len(all())), len(all()))
					}).Style(kit.Grow, kit.Small)
					kit.Button(kit.Outline, kit.XS, nil, "Previous", func() { page.Set(ui.Untrack(at) - 1) }).Label("Previous, " + title).Disabled(func() bool { return at() == 0 })
					kit.Button(kit.Outline, kit.XS, nil, "Next", func() { page.Set(ui.Untrack(at) + 1) }).Label("Next, " + title).Disabled(func() bool { return at() == last() })
				})
			})
		})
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

// Nothing says that none matches what's searched for. kind is as "connector".
func Nothing(kind string, find *ui.Signal[string], none func() bool) {
	ui.Show(func() bool { return strings.TrimSpace(find.Get()) != "" && none() }, func() {
		ui.Text(func() string { return "No " + kind + " here matches " + strings.TrimSpace(find.Get()) + "." }).Style(kit.Muted, s.FontSize(14))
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
