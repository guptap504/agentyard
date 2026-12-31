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

	// Search, unless nil, is the search itself, which Dialog then leaves as
	// it was the last time: selected, to type over or go on from.
	Search *ui.Signal[string]
	// Tools draws after the search field, in its row: a search's options.
	// field gives the keyboard back to the field.
	Tools func(field func())
	// Fresh, unless nil, changes as the list becomes another without the
	// search having changed (what was looked for has come): its first row
	// is the one Enter takes again.
	Fresh func() int
	// Width is Dialog's panel's, 512 unless set.
	Width float32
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
	Label  string // what it's called aloud, where the title needs its badge to say which ("": the title)
	Mark   string // text after the title: "here"
	Badge  string // a small box, with BadgeIcon
	Detail string // muted, cut short
	Hint   string // at the end: a shortcut, a state
	// Spans is Detail in runs of their own look, as a line with what was
	// found in it marked, in code's letters; DotKey changes with them.
	Spans  []ui.Span
	Icon   *ui.SVG // before the title, or
	Dot    func()  // what draws in its place
	DotKey string  // changes with what Dot draws, and Kind
	Kind   *ui.SVG // what it is, in grey before the title, after Dot
	Run    func()

	BadgeIcon *ui.SVG
}

func (it PickItem) key() string {
	return strings.Join([]string{it.ID, it.Title, it.Label, it.Mark, it.Badge, it.Detail, it.Hint, it.DotKey}, "\x1f")
}

// draw is what's in its row.
func (it PickItem) draw() {
	ui.Row().Style(Row, s.Justify(s.Center), s.Width(16), s.NoShrink(true)).Children(func() {
		if it.Dot != nil {
			it.Dot()
		} else if it.Icon != nil {
			ui.Icon(it.Icon).Style(I16, Muted)
		}
	})
	if it.Kind != nil {
		ui.Icon(it.Kind).Style(I14, s.TextColor(Muted70), s.NoShrink(true))
	}
	// The detail gives way first, all of it; then the title, which
	// can be as long as the row (an agent's name has up to 40
	// letters, a task's row two of them) and pushed the rest out
	// of it.
	ui.Text(it.Title).Style(One)
	if it.Mark != "" {
		ui.Text(it.Mark).Style(Small, s.NoShrink(true))
	}
	if it.Badge != "" {
		ui.Row().Style(Row, s.Gap(4), s.Padding(2, 6), s.Radius(4), s.Background(Accent), s.FontSize(11), Muted, s.NoShrink(true)).Children(func() {
			if it.BadgeIcon != nil {
				ui.Icon(it.BadgeIcon).Style(I12)
			}
			ui.Text(it.Badge).Style(s.SingleLine(true))
		})
	}
	if it.Spans != nil {
		ui.Spans(it.Spans).Style(One, Grow, Small, Mono, s.Shrink(1e9))
	} else {
		ui.Text(it.Detail).Style(One, Grow, Small, s.Shrink(1e9))
	}
	if it.Hint != "" {
		ui.Text(it.Hint).Style(Small, One, s.NoShrink(true), s.MaxWidth(240))
	}
}

// chosenMark starts what a kept search is set to for the moment a row is
// chosen (the row's value, as a combo box has it): no text typed has it.
const chosenMark = "\x00chosen:"

// Show makes it with its field focused; q is the search.
func (p Pick) Show(q *ui.Signal[string]) {
	type row struct {
		PickItem
		head string
	}
	rows := ui.NewMemoFunc(func() []row {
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
	}, nil)
	// A row is its ID, and stays while what it says changes, as an agent's
	// state does all the time: the keys' place in the list is that row.
	ids := ui.NewMemoFunc(func() []string {
		var out []string
		for _, r := range rows.Get() {
			out = append(out, r.ID)
		}
		return out
	}, slices.Equal)
	byID := ui.NewMemoFunc(func() map[string]row {
		out := map[string]row{}
		for _, r := range rows.Get() {
			out[r.ID] = r
		}
		return out
	}, nil)
	// Choosing sets the field to the item's value: it's cleared at once, or
	// with a search that's kept set back to what was typed.
	var cb *ui.ComboboxParts
	typed := q.Peek()
	if p.Search != nil {
		ui.Watch(q.Get, func(now, _ string) {
			if !strings.HasPrefix(now, chosenMark) {
				typed = now
			}
		})
	}
	placeholder := p.Placeholder
	if p.PlaceholderOf != nil {
		placeholder = ui.Untrack(p.PlaceholderOf)
	}
	ui.Row().Style(Row, Wide, s.Height(36), s.NoShrink(true), s.Gap(8), s.Padding(0, 8), s.Radius(10), s.Background(AccentHalf)).Children(func() {
		ui.Icon(icon.Search).Style(I16, Muted)
		cb = ui.ComboboxBase(q)
		cb.Input.Label(p.Label).Placeholder(placeholder).Style(BareInput).Focus()
		if n := len([]rune(q.Peek())); n > 0 {
			cb.Input.SetTextSelection(0, n)
		}
		if p.Tools != nil {
			p.Tools(func() { cb.Input.Focus() })
		}
	})
	if p.Fresh != nil {
		ui.Watch(p.Fresh, func(int, int) { cb.Suggest() })
	}
	cb.Inline(func(list ui.Element) {
		list.Label(p.Label).Style(Wide, s.Shrink(1), s.MinHeight(0), s.Overflow(s.Scroll))
		ui.For(ids, func(id string) string { return id }, func(id string) {
			last := ui.Untrack(byID.Get)[id]
			now := ui.NewMemoFunc(func() row {
				if r, ok := byID.Get()[id]; ok {
					last = r
				}
				return last // it's about to go
			}, func(a, b row) bool { return a.head == b.head && a.key() == b.key() })
			ui.DynamicOn(func() string { return now.Get().head }, func(head string) {
				if head != "" {
					ui.Text(head).Style(s.Padding(8, 8, 4, 8), s.FontSize(12), s.FontWeight(s.Medium), Muted)
				}
			})
			value := id
			if p.Search != nil {
				value = chosenMark + id
			}
			cb.Item(value).Label(func() string { r := now.Get(); return cmp.Or(r.Label, r.Title) }).Style(Row, Wide, s.Height(32), s.NoShrink(true), s.Gap(8), s.Padding(0, 14, 0, 8), s.Radius(8), s.FontSize(14), s.Checked(s.Background(Accent))).
				OnClick(func() {
					run := last.Run
					if r, ok := ui.Untrack(byID.Get)[id]; ok {
						run = r.Run
					}
					if p.Search != nil {
						q.Set(typed)
					}
					if p.Chosen != nil {
						p.Chosen()
					}
					run()
				}).Children(func() {
				ui.DynamicOn(func() string { return now.Get().key() }, func(string) { ui.Untrack(now.Get).draw() })
			})
		})
		ui.Show(func() bool { return len(ids.Get()) == 0 }, func() {
			empty := p.EmptyOf
			if empty == nil {
				empty = func() string { return p.Empty }
			}
			ui.Text(empty).Style(s.Padding(24), Wide, s.TextAlign(s.Center), s.FontSize(14))
		})
	})
	// Another search starts at its best row, also when all of them were there
	// before, in another order.
	ui.Watch(q.Get, func(now, _ string) {
		if !strings.HasPrefix(now, chosenMark) {
			cb.Suggest()
		}
	})
	if p.Footer != nil {
		ui.Row().Style(Row, Wide, s.NoShrink(true), s.Gap(12), s.Padding(8, 12, 4, 12), s.BorderWidth(1, 0, 0, 0), s.BorderColor(Hairline), s.FontSize(11), Muted).Children(p.Footer)
	}
}

// Dialog shows it as a panel over the window while open is true, with an
// empty search each time unless the search is the caller's (Search).
func (p Pick) Dialog(open *ui.Signal[bool]) {
	q := p.Search
	if q == nil {
		q = ui.NewSignal("")
		ui.Watch(open.Get, func(bool, bool) { q.Set("") })
	}
	if p.Width == 0 {
		p.Width = 512
	}
	p.Chosen = func() { open.Set(false) }
	const top = 120
	size := ui.Current().Size()
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(s.Background(Scrim), s.Justify(s.Start), s.Align(s.Center), s.PaddingTop(top))
		panel.Label(p.Label).Style(popLook, s.Radius(14), s.Width(p.Width), s.MaxWidth(s.Percent(94)), s.Padding(4), s.Gap(4),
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
