package kit

import (
	"slices"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
)

// Dialog is a form over the window. A question that needs a yes is
// app.Confirm, the system's.
type Dialog struct {
	Title, Description string
	Icon               *ui.SVG // before the title
	Width              float32 // 440 unless set
	// Height, when set, is kept whatever the body has, as while a search
	// goes through it, where the window has the room.
	Height float32
	// TitleOf and DescriptionOf, when set, are shown instead of Title (which
	// still names the dialog) and Description, and follow what they read.
	TitleOf, DescriptionOf func() string
	// Keep says that it must not close now, as while it has unsaved work
	// or something is under way; it may ask first and close it later. Nil
	// closes it.
	Keep func() bool
	// Of is what a sheet is of, as an ID: a click beside it that has it be of
	// another, as one in the list it belongs to, leaves it open.
	Of func() string
	// Body scrolls when it's taller than the window; Footer, the buttons,
	// doesn't. Either may be nil. Body starts anew each time it opens.
	Body, Footer func()
	// Under is what stays between the title and the body, as a search does;
	// it may be nil.
	Under func()
	// Heading draws the title's place instead, for one that changes, and
	// Pinned what stays between the body and the footer, as an error does.
	// Either may be nil; Title still names the dialog.
	Heading, Pinned func()
}

var enter = &ui.Transition{Animation: ui.Animation{Duration: 100 * ms}, Opacity: true, Pose: true}

// Show makes the dialog, which shows while open is true. Call it once, in a
// view (not inside a Show that open turns on).
func (d Dialog) Show(open *ui.Signal[bool]) {
	d.guard(open)
	w := d.Width
	if w == 0 {
		w = 440
	}
	track(open, w, false)
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(s.Background(Scrim), s.Align(s.Center), s.Justify(s.Center), ui.Animate(enter), s.Enter(s.Opacity(0)), s.Exit(s.Opacity(0)))
		panel.Label(d.Title).Style(popLook, s.Radius(14), s.Width(w), s.MaxWidth(s.Percent(94)), s.MaxHeight(s.Percent(90)), s.Overflow(s.Clip),
			ui.Animate(enter), s.Enter(s.Opacity(0), s.Scale(0.97)), s.Exit(s.Opacity(0), s.Scale(0.97)))
		if d.Height > 0 {
			panel.Style(s.Height(d.Height))
		}
		d.inside(open)
	})
}

// Sheet shows the dialog as a sheet at the window's right edge, beside what's
// on screen: that stays as it is, to look at and to use, and a page makes room
// for it (Page). It's for the details of one of a list, so that another can be
// chosen while it's open. A click beside it closes it (SheetsIn), and Escape,
// unless what has the keyboard, as a terminal, keeps that key.
func (d Dialog) Sheet(open *ui.Signal[bool]) {
	w := d.Width
	if w == 0 {
		w = 520
	}
	p := track(open, w, true)
	p.of = d.Of
	if keep := d.Keep; keep != nil {
		d.Keep = func() bool {
			kept := keep()
			if kept {
				p.kept++
			}
			return kept
		}
	}
	d.guard(open)
	ui.Show(open.Get, func() {
		ui.Shortcut(0, ui.KeyEscape, func() { open.Set(false) })
		ui.Overlay(func() {
			panel := ui.Column().Role(ui.RoleDialog).Label(d.Title).Style(s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Background(Popover), s.BorderWidth(0, 0, 0, 1), s.BorderColor(Ring), popShadow, s.FontSize(14), s.Width(w), s.MaxWidth(s.Percent(94)),
				ui.Animate(enter), s.Enter(s.Opacity(0), s.X(40)), s.Exit(s.Opacity(0), s.X(40)))
			p.at, p.close = panel, func() { open.Set(false) }
			panel.Children(func() { d.inside(open).Focus() })
		})
	})
}

// CloseSheet closes the sheet that has the keyboard; false: none has.
func CloseSheet() bool {
	for _, p := range slices.Backward(panels.Peek()) {
		if p.sheet && p.close != nil && p.at.Valid() && ui.Untrack(p.at.FocusWithin) {
			p.close()
			return true
		}
	}
	return false
}

func (d Dialog) guard(open *ui.Signal[bool]) {
	if d.Keep == nil {
		return
	}
	ui.Watch(open.Get, func(on, was bool) {
		if !on && was && d.Keep() {
			open.Set(true)
		}
	})
}

// inside makes what's in it, and returns the button that closes it.
func (d Dialog) inside(open *ui.Signal[bool]) (shut ui.Element) {
	ui.Row().Style(Wide, s.NoShrink(true), s.Align(s.Start), s.Gap(8), s.Padding(16, 12, 12, 16)).Children(func() {
		ui.Column().Style(Grow, s.Gap(6)).Children(func() {
			if d.Heading != nil {
				d.Heading()
				return
			}
			ui.Row().Style(Row, Wide, s.Gap(8)).Children(func() {
				if d.Icon != nil {
					ui.Icon(d.Icon).Style(I16, Muted)
				}
				look := s.Of(Grow, s.FontSize(16), s.FontWeight(s.Medium), s.LineHeight(1.2))
				if d.TitleOf != nil {
					ui.Text(d.TitleOf).Style(look)
				} else {
					ui.Text(d.Title).Style(look)
				}
			})
			if d.DescriptionOf != nil {
				ui.Text(d.DescriptionOf).Style(s.FontSize(14), Muted)
			} else if d.Description != "" {
				ui.Text(d.Description).Style(s.FontSize(14), Muted)
			}
		})
		shut = ui.ButtonBase().Label("Close").Style(btnBase, iconSize[SM], Muted, s.Margin(-4, 0, 0, 0), s.Hover(s.Background(Accent), s.TextColor(s.Palette.Text))).
			OnClick(func() { open.Set(false) }).Children(func() { ui.Icon(icon.X).Style(I16) })
	})
	if d.Under != nil {
		ui.Column().Style(Wide, s.NoShrink(true), s.Padding(0, 16, 12, 16)).Children(d.Under)
	}
	if d.Body != nil {
		ui.ScrollView().Style(s.Shrink(1), s.Grow(1), Wide, s.MinHeight(0)).Children(func() {
			ui.Column().Style(Wide, s.Gap(16), s.Padding(0, 16, 16, 16)).Children(d.Body)
		})
	}
	if d.Pinned != nil {
		// An error of any length leaves room for the body, and the buttons.
		ui.ScrollView().Style(Wide, s.NoShrink(true), s.MaxHeight(170)).Children(d.Pinned)
	}
	if d.Footer != nil {
		ui.Row().Style(Row, Wide, s.NoShrink(true), s.Justify(s.End), s.Gap(8), s.Padding(12, 16), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border), s.Background(AccentHalf)).Children(d.Footer)
	}
	return shut
}

// Popup shows a panel beside anchor while open is true, under its end.
func Popup(anchor ui.Element, open *ui.Signal[bool], width float32, fn func()) {
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		panel.Style(popLook, s.Padding(10), s.Gap(10), s.Width(width), s.MaxHeight(480), s.Overflow(s.Scroll))
		fn()
	}, ui.Placement{Align: s.End, Offset: 4})
}

// MenuItem is one of a menu's: the system's menu shows it. A zero MenuItem
// is a separator.
type MenuItem struct {
	Text     string
	Mods     ui.Modifiers // its shortcut, to show (keys.Of); Key 0 none
	Key      ui.Key
	Checked  bool
	Danger   bool
	Disabled bool
	Run      func()
	Items    []MenuItem // a submenu's
}

// Menu fills a system menu, for Element.ContextMenu (a right click) and
// Element.Menu (a button's); items runs each time it opens.
func Menu(items func() []MenuItem) func(m *ui.Menu) {
	return func(m *ui.Menu) { fillMenu(m, items()) }
}

func fillMenu(m *ui.Menu, items []MenuItem) {
	for _, it := range items {
		if it.Text == "" {
			m.Separator()
			continue
		}
		var x *ui.MenuItem
		if len(it.Items) > 0 {
			x = m.Submenu(it.Text, func(m *ui.Menu) { fillMenu(m, it.Items) })
		} else {
			x = m.Item(it.Text)
			if it.Run != nil {
				x.OnClick(it.Run)
			}
		}
		if it.Key != 0 {
			x.Shortcut(it.Mods, it.Key)
		}
		if it.Checked {
			x.Checked(true)
		}
		if it.Danger {
			x.Danger()
		}
		x.Disabled(it.Disabled)
	}
}

// letters are a text's to match by, with one space for any others between
// them: "editor: show" is found as it's written, and as "editor show".
func letters(text string) []rune {
	return []rune(strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(":·…,;()", r)
	}), " "))
}

// Match scores how text matches what was typed, letters in order: higher is
// better, -1 no match. Runs of letters and starts of words count most.
func Match(q, text string) int {
	qs, ts := letters(q), letters(text)
	if len(qs) == 0 {
		return 0
	}
	for i := 0; i+len(qs) <= len(ts); i++ {
		if slices.Equal(ts[i:i+len(qs)], qs) {
			n := 1000 - min(i, 400)
			if i == 0 || !unicode.IsLetter(ts[i-1]) {
				n += 500
			}
			return n
		}
	}
	score, at, last := 0, 0, -2
	for _, r := range qs {
		if r == ' ' {
			continue
		}
		i := slices.Index(ts[at:], r)
		if i < 0 {
			return -1
		}
		i += at
		switch {
		case i == last+1:
			score += 8
		case i == 0 || !unicode.IsLetter(ts[i-1]):
			score += 6
		default:
			score -= min(3, i-last)
		}
		last, at = i, i+1
	}
	return max(0, score)
}
