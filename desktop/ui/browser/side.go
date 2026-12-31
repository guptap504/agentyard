package browser

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// spot is where what's dragged would go: at a row's top, at its bottom, or
// into it.
type spot struct {
	at rowKey
	to where
}

type where int

const (
	above where = iota + 1
	below
	into
)

const rowHeight = 30

// ownPage says what an agent's page is.
const ownPage = "The agent's own page: you see what it does there, and can use it too. It has cookies of its own, so you aren't signed in here."

// side is the list of the tabs.
func (t *tabs) side() {
	rows := ui.NewMemoFunc(t.rows, slices.Equal[[]row])
	ui.Column().Style(kit.Fill, s.FontSize(13)).Children(func() {
		ui.Column().Style(kit.Wide, s.NoShrink(true), s.Gap(4), s.Padding(6)).Children(func() {
			t.searchField(rows.Peek)
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(2)).Children(func() {
				kit.Tip(ui.ButtonBase().Label("New tab").OnClick(func() { t.do(keys.PageNew) }).
					Style(kit.Row, kit.Grow, s.Justify(s.Start), s.Height(28), s.Gap(8), s.Padding(0, 8), s.Radius(8), kit.Muted, s.Hover(s.Background(kit.Accent), s.TextColor(s.Palette.Text))).Children(func() {
					ui.Icon(icon.Plus).Style(kit.I14)
					ui.Text("New tab").Style(kit.One)
				}), "New tab", t.b.a.Keys.PageLabel(keys.PageNew))
				kit.IconButton(kit.SM, icon.FolderPlus, "New folder", "", func() { t.askName(nil) })
			})
		})
		list := ui.List(rows.Get, row.key, func(r row, at ui.ListRow) {
			el := at.Element()
			if r.f != nil {
				t.folderRow(r.f, el)
			} else {
				t.tabRow(r.t, el)
			}
			t.drops(r, el)
		})
		list.Select(t.at).RowHeight(rowHeight).RowLabel(func(r row) string {
			if r.f != nil {
				return r.f.name.Get() + ", folder"
			}
			if r.t.proxy != "" {
				return r.t.name() + ", the agent's"
			}
			return r.t.name()
		}).OnActivate(t.activate).RowStyle(s.Of(s.Padding(0), s.Radius(8))).SelectionColor(kit.AccentHalf).SelectionTextColor(s.Palette.Text).
			DragRows(func(at []int) any {
				if all := rows.Peek(); len(at) > 0 && at[0] < len(all) && t.search.Peek() == "" {
					return all[at[0]]
				}
				return nil
			}).
			DragLabel(func(at []int) string {
				if all := rows.Peek(); len(at) > 0 && at[0] < len(all) {
					if r := all[at[0]]; r.f != nil {
						return r.f.name.Peek()
					} else {
						return cut(title(r.t.at.Peek()), 40)
					}
				}
				return ""
			}).Label("Tabs").Style(s.Grow(1), kit.Wide, s.MinHeight(0), kit.ListPadding(0, 6, 6, 6))
		list.OnKey(func(e ui.KeyEvent) bool { return t.listKey(e, rows.Peek()) })
		list.OnDrop(func(r row, _ ui.Point) { t.drop(r, row{}, below) }) // under the last one
		ui.Watch(func() rowKey { return t.at.Get() }, func(k, _ rowKey) {
			kit.NextFrame(func() {
				if !list.Valid() {
					return
				}
				if i := slices.IndexFunc(rows.Peek(), func(r row) bool { return r.key() == t.at.Peek() }); i >= 0 {
					list.ScrollTo(i, 0)
				}
			})
		})
		ui.Show(func() bool { return len(rows.Get()) == 0 }, func() {
			ui.Text(func() string {
				if strings.TrimSpace(t.search.Get()) != "" {
					return "No tab has that in its title or address."
				}
				return "Tabs you open are listed here, and stay for the next time."
			}).Role(ui.RoleStatus).Style(s.Position(s.Absolute), s.Top(84), s.Left(16), s.Right(16), kit.Small)
		})
	})
}

func (t *tabs) searchField(rows func() []row) {
	step := func(by int) {
		all := rows()
		if len(all) == 0 {
			return
		}
		i := slices.IndexFunc(all, func(r row) bool { return r.key() == t.at.Peek() }) + by
		if i < 0 {
			i = 0
		}
		t.at.Set(all[min(i, len(all)-1)].key())
	}
	var in *ui.TextInputElement
	ui.Row().Style(kit.Row, kit.Wide, s.Height(28), s.Gap(6), s.Padding(0, 8), s.Radius(8), s.Background(kit.AccentHalf)).Children(func() {
		ui.Icon(icon.Search).Style(kit.I14, kit.Muted)
		in = ui.TextInput(t.search)
		in.Label("Search tabs").Placeholder("Search tabs").Style(kit.Grow, s.BorderWidth(0), s.Background(s.Transparent), s.FontSize(13), s.PlaceholderColor(s.Palette.TextMuted), s.Padding(0))
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Mods != 0 {
				return false
			}
			switch k.Key {
			case ui.KeyDown:
				step(1)
			case ui.KeyUp:
				step(-1)
			case ui.KeyEscape:
				if t.search.Peek() == "" {
					t.focus(toPage)
				} else {
					t.search.Set("")
				}
			default:
				return false
			}
			return true
		})
		in.OnSubmit(func() {
			if i := slices.IndexFunc(rows(), func(r row) bool { return r.key() == t.at.Peek() }); i >= 0 {
				t.activate(rows()[i])
			}
		})
		ui.Show(func() bool { return t.search.Get() != "" }, func() {
			kit.IconButton(kit.XS, icon.X, "Clear the search", "Esc", func() { t.search.Set(""); in.Focus() })
		})
	})
	// The first found is the one Enter shows.
	ui.Watch(t.search.Get, func(q, was string) {
		if q == was {
			return
		}
		t.b.a.Post(func() {
			if all := rows(); q != "" && len(all) > 0 {
				t.at.Set(all[0].key())
			} else if x := t.shown.Peek(); q == "" && x != nil {
				t.at.Set(rowKey{tab: x.id})
			}
		})
	})
	ui.DynamicOn(t.take.Get, func(p place) {
		if p == toSearch {
			t.b.a.TakeFocus(func() bool { return in.Valid() && t.take.Peek() == p }, func() bool {
				in.Focus()
				in.SetTextSelection(0, len([]rune(t.search.Peek())))
				t.take.Set(nowhere)
				return true
			})
		}
	})
}

// activate is Enter, or a click.
func (t *tabs) activate(r row) {
	if r.f != nil {
		t.fold(r.f, !r.f.open.Peek())
		return
	}
	t.choose(r.t)
}

// listKey does what a list of tabs has keys for, beside the arrows.
func (t *tabs) listKey(e ui.KeyEvent, rows []row) bool {
	i := slices.IndexFunc(rows, func(r row) bool { return r.key() == t.at.Peek() })
	if i < 0 || e.Mods != 0 {
		return false
	}
	r := rows[i]
	switch e.Key {
	case ui.KeyDelete, ui.KeyBackspace:
		if r.t == nil {
			return false
		}
		next := rowKey{}
		for _, j := range []int{i + 1, i - 1} {
			if j >= 0 && j < len(rows) && next == (rowKey{}) {
				next = rows[j].key()
			}
		}
		t.close(r.t)
		t.at.Set(next)
	case ui.KeyF2:
		if r.f == nil {
			return false
		}
		t.askName(r.f)
	case ui.KeyLeft, ui.KeyRight:
		f := r.f
		if f == nil && e.Key == ui.KeyLeft && t.search.Peek() == "" { // from a tab to its folder
			if f = r.t.folder.Peek(); f != nil {
				t.at.Set(rowKey{folder: f.id})
			}
			return f != nil
		}
		if f == nil {
			return false
		}
		t.fold(f, e.Key == ui.KeyRight)
	default:
		return false
	}
	return true
}

func (t *tabs) folderRow(f *folder, el ui.Element) {
	el.OnClick(func() { t.fold(f, !f.open.Peek()) }).Expanded(f.open)
	el.ContextMenu(kit.Menu(func() []kit.MenuItem {
		in := t.inFolder(f)
		return []kit.MenuItem{
			{Text: "New tab in the folder", Run: func() { t.open("", f); t.focus(toAddress) }},
			{Text: "Rename…", Run: func() { t.askName(f) }},
			{},
			{Text: "Close its " + kit.Plural(len(in), "tab"), Disabled: len(in) == 0, Run: func() { t.closeMany(in) }},
			{Text: "Remove the folder, keep its tabs", Run: func() { t.removeFolder(f) }},
		}
	}))
	ui.Row().Style(kit.Row, kit.Wide, s.Height(rowHeight), s.Gap(6), s.Padding(0, 8)).Children(func() {
		ui.DynamicOn(f.open.Get, func(open bool) {
			ch, ic := icon.ChevronRight, icon.Folder
			if open {
				ch, ic = icon.ChevronDown, icon.FolderOpen
			}
			ui.Icon(ch).Style(kit.I12, kit.Muted)
			ui.Icon(ic).Style(kit.I14, kit.Muted)
		})
		ui.Text(f.name).Style(kit.Grow, kit.One, s.FontWeight(s.Medium)).TooltipTruncated()
		ui.Text(func() string { return fmt.Sprint(t.count(f)) }).Style(kit.Small, s.NoShrink(true))
	})
}

func (t *tabs) tabRow(x *tab, el ui.Element) {
	el.OnClick(func() { t.choose(x) })
	el.ContextMenu(kit.Menu(func() []kit.MenuItem { return t.tabMenu(x) }))
	el.OnPointer(func(e ui.PointerEvent) {
		if e.Kind == ui.PointerPress && e.Button == 2 { // the middle one, as in other browsers
			t.b.a.Post(func() { t.shut(x) })
		}
	})
	el.Tooltip(func() string {
		at := x.at.Get()
		if at.URL == "" {
			return "New tab"
		}
		return cut(title(at), 200) + "\n" + cut(at.URL, 300)
	})
	shown := func() bool { return t.shown.Get() == x }
	ui.Row().Style(kit.Row, kit.Wide, s.Height(rowHeight), s.Gap(8), s.Radius(8), s.Dynamic(func() s.Attr {
		left := float32(8)
		if x.folder.Get() != nil && strings.TrimSpace(t.search.Get()) == "" {
			left = 26
		}
		look := s.Padding(0, 4, 0, left)
		if shown() {
			return s.Of(look, s.Background(kit.Accent), s.FontWeight(s.Medium))
		}
		return look
	})).Children(func() {
		ui.DynamicOn(func() string {
			switch at := x.at.Get(); {
			case at.Loading:
				return "loading"
			case at.Error != "" || x.gone.Get() != "":
				return "wrong"
			case x.icon.Get() != nil:
				return "icon"
			}
			return ""
		}, func(what string) {
			switch what {
			case "loading":
				kit.Spinner(14)
			case "wrong":
				ui.Icon(icon.TriangleAlert).Style(kit.I14, s.TextColor(kit.Amber))
			case "icon":
				ui.DynamicOn(x.icon.Get, func(bmp *ui.Bitmap) {
					if bmp != nil {
						ui.Image(bmp).Style(kit.I14, s.Radius(3))
					}
				})
			default:
				ui.Icon(icon.Globe).Style(kit.I14, kit.Muted)
			}
		})
		ui.Text(x.name).Style(kit.Grow, kit.One)
		if x.proxy != "" {
			ui.Icon(icon.Bot).Style(kit.I14, kit.Muted).Label("The agent's").Tooltip(ownPage)
		}
		ui.Show(func() bool { return x.asks.Get() && !shown() }, func() {
			ui.Icon(icon.CircleHelp).Style(kit.I14, s.TextColor(kit.Amber)).Label("Asks something").Tooltip("The page asks something: show it to answer")
		})
		ui.Show(func() bool { return x.at.Get().Audible }, func() {
			ui.Icon(icon.Volume2).Style(kit.I14, kit.Muted).Label("Plays sound").Tooltip("Plays sound")
		})
		// Not a stop of Tab: Delete closes the row the keys are on.
		kit.Tip(ui.ButtonBase().Label(func() string { return "Close " + cut(x.name(), 60) }).KeepFocus().TabStop(false).OnClick(func() { t.shut(x) }).
			Style(kit.Row, s.Justify(s.Center), s.Size(22, 22), s.NoShrink(true), s.Radius(6), kit.Muted, s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Background(kit.Faint), s.TextColor(s.Palette.Text)),
				s.Dynamic(func() s.Attr {
					if shown() {
						return s.Opacity(1)
					}
					return s.Attr{}
				})).
			Children(func() { ui.Icon(icon.X).Style(kit.I12) }), "Close", "")
	})
}

// shut closes a tab by the pointer.
func (t *tabs) shut(x *tab) {
	was := t.shown.Peek() == x
	t.close(x)
	if was {
		t.focus(toPage)
	}
}

func (t *tabs) tabMenu(x *tab) []kit.MenuItem {
	at, in := x.at.Peek(), x.folder.Peek()
	var folders []kit.MenuItem
	for _, f := range t.folders.Peek() {
		folders = append(folders, kit.MenuItem{Text: cut(f.name.Peek(), 40), Checked: f == in, Disabled: f == in, Run: func() { t.move(x, f, nil) }})
	}
	if len(folders) > 0 {
		folders = append(folders, kit.MenuItem{})
	}
	if in != nil {
		folders = append(folders, kit.MenuItem{Text: "Out of its folder", Run: func() { t.move(x, nil, nil) }})
	}
	folders = append(folders, kit.MenuItem{Text: "New folder…", Run: func() { t.askName(nil, x) }})
	others := slices.DeleteFunc(slices.Clone(t.all.Peek()), func(y *tab) bool { return x == y })
	mods, key := t.b.a.Keys.OfPage(keys.PageReopen)
	return []kit.MenuItem{
		{Text: "Load again", Disabled: x.empty(), Run: func() {
			if x != t.shown.Peek() {
				t.b.free(x) // it loads as it's shown
			}
			t.choose(x)
			if x.live.Peek() != nil && !x.live.Peek().fresh {
				t.reload(x, false)
			}
		}},
		{Text: "Open it twice", Disabled: x.empty(), Run: func() { t.copyOf(x) }},
		{Text: "Copy the address", Disabled: x.empty(), Run: func() { t.b.copy(at.URL) }},
		{Text: "Open in your browser", Disabled: x.empty(), Run: func() { t.b.a.OpenLink(at.URL) }},
		{},
		{Text: "Move to folder", Items: folders},
		{},
		{Text: "Close", Run: func() { t.shut(x) }},
		{Text: "Close the others", Disabled: len(others) == 0, Run: func() { t.closeMany(others) }},
		{Text: "Open the closed tab again", Mods: mods, Key: key, Disabled: len(t.closed) == 0, Run: t.reopen},
	}
}

// ---- dragging

// drops has a row take a tab or a folder that's dragged onto it.
func (t *tabs) drops(r row, el ui.Element) {
	to := func(from row, at ui.Point) where {
		box := el.Bounds()
		y := (at.Y - box.Y) / max(1, box.H)
		switch {
		case r.f != nil && from.t != nil:
			return into
		case y < 0.5:
			return above
		}
		return below
	}
	el.OnDragMove(func(from row, at ui.Point) { t.over.Set(spot{r.key(), to(from, at)}) })
	el.OnDragOver(func(_ row, in bool) {
		if !in && t.over.Peek().at == r.key() {
			t.over.Set(spot{})
		}
	})
	el.OnDrop(func(from row, at ui.Point) {
		t.over.Set(spot{})
		t.drop(from, r, to(from, at))
	})
	ui.DynamicOn(func() where {
		if o := t.over.Get(); o.at == r.key() {
			return o.to
		}
		return 0
	}, func(w where) {
		look := s.Of(s.Position(s.Absolute), s.Left(4), s.Right(4))
		switch w {
		case above:
			ui.Box().PassThrough(true).Style(look, s.Top(0), s.Height(2), s.Radius(1), s.Background(kit.Sky))
		case below:
			ui.Box().PassThrough(true).Style(look, s.Bottom(0), s.Height(2), s.Radius(1), s.Background(kit.Sky))
		case into:
			ui.Box().PassThrough(true).Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0), s.Radius(8), s.BorderWidth(2), s.BorderColor(kit.Sky))
		}
	})
}

// drop puts what was dragged at a row; at none it goes last, in no folder.
func (t *tabs) drop(from, at row, w where) {
	if from.f != nil {
		if !slices.Contains(t.folders.Peek(), from.f) {
			return
		}
		before := (*folder)(nil)
		if at.f != nil || at.t != nil && at.t.folder.Peek() != nil {
			f := at.f
			if f == nil {
				f = at.t.folder.Peek()
			}
			before = f
			if w == below || at.f == nil {
				all := t.folders.Peek()
				before = nil
				if i := slices.Index(all, f); i >= 0 && i+1 < len(all) {
					before = all[i+1]
				}
			}
		}
		if before != from.f {
			t.moveFolder(from.f, before)
		}
		return
	}
	if from.t == nil || !slices.Contains(t.all.Peek(), from.t) { // closed meanwhile
		return
	}
	switch {
	case at.f != nil:
		t.move(from.t, at.f, nil)
	case at.t == nil:
		t.move(from.t, nil, nil)
	case at.t == from.t:
	case w == above:
		t.move(from.t, at.t.folder.Peek(), at.t)
	default:
		in := t.inFolder(at.t.folder.Peek())
		in = slices.DeleteFunc(in, func(x *tab) bool { return x == from.t })
		var before *tab
		if i := slices.Index(in, at.t); i >= 0 && i+1 < len(in) {
			before = in[i+1]
		}
		t.move(from.t, at.t.folder.Peek(), before)
	}
}
