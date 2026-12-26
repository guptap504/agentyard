package kit

import (
	"cmp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
)

// Pick is a search field over a list of things to choose from: the palette,
// the agent switcher. The field keeps the keyboard while Up, Down and Enter
// go through the list. (MyGo's ui/command has no groups and no row height.)
type Pick struct {
	Label, Placeholder string
	Empty              string        // when nothing matches
	EmptyOf            func() string // instead, for one that changes
	PlaceholderOf      func() string // read as it opens
	// Groups are what's shown for a search, best first; it follows the
	// signals it reads.
	Groups func(search string) []PickGroup
	// Chosen runs as one is chosen, before its Run: it closes the dialog.
	Chosen func()
	Footer func()
	// Key sees each key first: a dialog keeps the window's shortcuts from
	// what's under it, and the one that opened this closes it.
	Key func(mods ui.Modifiers, key ui.Key) bool
}

// PickGroup is a titled part of the list.
type PickGroup struct {
	Title string
	Items []PickItem
}

// PickItem is a row.
type PickItem struct {
	ID     string // its own among all the rows
	Title  string
	Label  string  // what it's called aloud, where the title needs its badge to say which ("": the title)
	Mark   string  // text after the title: "here"
	Badge  string  // a small box, with BadgeIcon
	Detail string  // muted, cut short
	Hint   string  // at the end: a shortcut, a state
	Icon   *ui.SVG // before the title, or
	Dot    func()  // what draws in its place
	DotKey string  // changes with what Dot draws
	Run    func()

	BadgeIcon *ui.SVG
}

func (it PickItem) key() string {
	return strings.Join([]string{it.ID, it.Title, it.Label, it.Mark, it.Badge, it.Detail, it.Hint, it.DotKey}, "\x1f")
}

// Show makes it with its field focused; q is the search.
func (p Pick) Show(q *ui.Signal[string]) {
	type row struct {
		PickItem
		head string
	}
	rows := func() []row {
		var out []row
		for _, g := range p.Groups(q.Get()) {
			for i, it := range g.Items {
				r := row{PickItem: it}
				if i == 0 {
					r.head = g.Title
				}
				out = append(out, r)
			}
		}
		return out
	}
	// Choosing sets the field to the item's value: it's cleared at once.
	var cb *ui.ComboboxParts
	placeholder := p.Placeholder
	if p.PlaceholderOf != nil {
		placeholder = ui.Untrack(p.PlaceholderOf)
	}
	ui.Row().Style(Row, Wide, s.Height(36), s.NoShrink(true), s.Gap(8), s.Padding(0, 8), s.Radius(10), s.Background(AccentHalf)).Children(func() {
		ui.Icon(icon.Search).Style(I16, Muted)
		cb = ui.ComboboxBase(q)
		cb.Input.Label(p.Label).Placeholder(placeholder).Style(bareInput).Focus()
	})
	cb.Inline(func(list ui.Element) {
		list.Label(p.Label).Style(Wide, s.Shrink(1), s.MinHeight(0), s.Overflow(s.Scroll))
		ui.For(rows, func(r row) string { return r.head + "\x1e" + r.key() }, func(r row) {
			if r.head != "" {
				ui.Text(r.head).Style(s.Padding(8, 8, 4, 8), s.FontSize(12), s.FontWeight(s.Medium), Muted)
			}
			cb.Item(r.ID).Label(cmp.Or(r.Label, r.Title)).Style(Row, Wide, s.Height(32), s.NoShrink(true), s.Gap(8), s.Padding(0, 14, 0, 8), s.Radius(8), s.FontSize(14), s.Checked(s.Background(Accent))).
				OnClick(func() {
					if p.Chosen != nil {
						p.Chosen()
					}
					r.Run()
				}).Children(func() {
				ui.Row().Style(Row, s.Justify(s.Center), s.Width(16), s.NoShrink(true)).Children(func() {
					if r.Dot != nil {
						r.Dot()
					} else if r.Icon != nil {
						ui.Icon(r.Icon).Style(I16, Muted)
					}
				})
				// The detail gives way first, all of it; then the title, which
				// can be as long as the row (an agent's name has up to 40
				// letters, a task's row two of them) and pushed the rest out
				// of it.
				ui.Text(r.Title).Style(One)
				if r.Mark != "" {
					ui.Text(r.Mark).Style(Small, s.NoShrink(true))
				}
				if r.Badge != "" {
					ui.Row().Style(Row, s.Gap(4), s.Padding(2, 6), s.Radius(4), s.Background(Accent), s.FontSize(11), Muted, s.NoShrink(true)).Children(func() {
						if r.BadgeIcon != nil {
							ui.Icon(r.BadgeIcon).Style(I12)
						}
						ui.Text(r.Badge).Style(s.SingleLine(true))
					})
				}
				ui.Text(r.Detail).Style(One, Grow, Small, s.Shrink(1e9))
				if r.Hint != "" {
					ui.Text(r.Hint).Style(Small, One, s.NoShrink(true), s.MaxWidth(240))
				}
			})
		})
		ui.Show(func() bool { return len(rows()) == 0 }, func() {
			empty := p.EmptyOf
			if empty == nil {
				empty = func() string { return p.Empty }
			}
			ui.Text(empty).Style(s.Padding(24), Wide, s.TextAlign(s.Center), s.FontSize(14))
		})
	})
	if p.Footer != nil {
		ui.Row().Style(Row, Wide, s.NoShrink(true), s.Gap(12), s.Padding(8, 12, 4, 12), s.BorderWidth(1, 0, 0, 0), s.BorderColor(Hairline), s.FontSize(11), Muted).Children(p.Footer)
	}
}

// Dialog shows it as a panel over the window while open is true, with an
// empty search each time.
func (p Pick) Dialog(open *ui.Signal[bool]) {
	q := ui.NewSignal("")
	ui.Watch(open.Get, func(bool, bool) { q.Set("") })
	p.Chosen = func() { open.Set(false) }
	const top = 120
	size := ui.Current().Size()
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(s.Background(s.Hex("#0000001a")), s.Justify(s.Start), s.Align(s.Center), s.PaddingTop(top))
		panel.Label(p.Label).Style(popLook, s.Radius(14), s.Width(512), s.MaxWidth(s.Percent(94)), s.Padding(4), s.Gap(4),
			s.Dynamic(func() s.Attr { return s.MaxHeight(min(420, size.Get().Height-top-12)) }))
		if p.Key != nil {
			panel.OnKey(func(e ui.KeyEvent) bool { return p.Key(e.Mods, e.Key) })
		}
		p.Show(q)
	})
}

// Ranked keeps what matches a search, best first; ties, and everything while
// there's no search, stay in their order. words is what's searched.
func Ranked[T any](xs []T, search string, words func(T) string) []T {
	if strings.TrimSpace(search) == "" {
		return xs
	}
	type hit struct {
		x T
		n int
	}
	var hits []hit
	for _, x := range xs {
		if n := matchWords(search, words(x)); n >= 0 {
			hits = append(hits, hit{x, n})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return b.n - a.n })
	out := make([]T, len(hits))
	for i, h := range hits {
		out[i] = h.x
	}
	return out
}

// matchWords takes the search whole, or else each of its words anywhere, as
// "web shell" finds "shell … web".
func matchWords(q, text string) int {
	best := Match(q, text)
	if f := strings.Fields(q); best < 1000 && len(f) > 1 {
		sum := 0
		for _, w := range f {
			n := Match(w, text)
			if n < 1000-400 {
				return best
			}
			sum += n
		}
		best = max(best, sum/len(f)-1)
	}
	return best
}
