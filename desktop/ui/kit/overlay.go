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
	// TitleOf and DescriptionOf, when set, are shown instead of Title (which
	// still names the dialog) and Description, and follow what they read.
	TitleOf, DescriptionOf func() string
	// Keep says that it must not close now, as while it has unsaved work
	// or something is under way; it may ask first and close it later. Nil
	// closes it.
	Keep func() bool
	// Body scrolls when it's taller than the window; Footer, the buttons,
	// doesn't. Either may be nil. Body starts anew each time it opens.
	Body, Footer func()
}

var enter = &ui.Transition{Animation: ui.Animation{Duration: 100 * ms}, Opacity: true, Pose: true}

// Show makes the dialog, which shows while open is true. Call it once, in a
// view (not inside a Show that open turns on).
func (d Dialog) Show(open *ui.Signal[bool]) {
	d.guard(open)
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(s.Background(s.Hex("#0000001a")), s.Align(s.Center), s.Justify(s.Center), ui.Animate(enter), s.Enter(s.Opacity(0)), s.Exit(s.Opacity(0)))
		w := d.Width
		if w == 0 {
			w = 440
		}
		panel.Label(d.Title).Style(popLook, s.Radius(14), s.Width(w), s.MaxWidth(s.Percent(94)), s.MaxHeight(s.Percent(90)), s.Overflow(s.Clip),
			ui.Animate(enter), s.Enter(s.Opacity(0), s.Scale(0.97)), s.Exit(s.Opacity(0), s.Scale(0.97)))
		d.inside(open)
	})
}

// Sheet shows the dialog as a sheet at the window's right edge.
func (d Dialog) Sheet(open *ui.Signal[bool]) {
	d.guard(open)
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(s.Background(s.Hex("#0000001a")), s.Direction(s.Horizontal), s.Align(s.Stretch), s.Justify(s.End), ui.Animate(enter), s.Enter(s.Opacity(0)), s.Exit(s.Opacity(0)))
		w := d.Width
		if w == 0 {
			w = 520
		}
		panel.Label(d.Title).Style(s.Background(Popover), s.BorderWidth(0, 0, 0, 1), s.BorderColor(Ring), popShadow, s.FontSize(14), s.Width(w), s.MaxWidth(s.Percent(94)), s.Height(s.Fill),
			ui.Animate(enter), s.Enter(s.Opacity(0), s.X(40)), s.Exit(s.Opacity(0), s.X(40)))
		d.inside(open)
	})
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

func (d Dialog) inside(open *ui.Signal[bool]) {
	ui.Row().Style(Wide, s.NoShrink(true), s.Align(s.Start), s.Gap(8), s.Padding(16, 12, 12, 16)).Children(func() {
		ui.Column().Style(Grow, s.Gap(6)).Children(func() {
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
		ui.ButtonBase().Label("Close").Style(btnBase, iconSize[SM], Muted, s.Margin(-4, 0, 0, 0), s.Hover(s.Background(Accent), s.TextColor(s.Palette.Text))).
			OnClick(func() { open.Set(false) }).Children(func() { ui.Icon(icon.X).Style(I16) })
	})
	if d.Body != nil {
		ui.ScrollView().Style(s.Shrink(1), s.Grow(1), Wide, s.MinHeight(0)).Children(func() {
			ui.Column().Style(Wide, s.Gap(16), s.Padding(0, 16, 16, 16)).Children(d.Body)
		})
	}
	if d.Footer != nil {
		ui.Row().Style(Row, Wide, s.NoShrink(true), s.Justify(s.End), s.Gap(8), s.Padding(12, 16), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border), s.Background(AccentHalf)).Children(d.Footer)
	}
}

// Popup shows a panel beside anchor while open is true, under its end.
func Popup(anchor ui.Element, open *ui.Signal[bool], width float32, fn func()) {
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		panel.Style(popLook, s.Padding(10), s.Gap(10), s.Width(width), s.MaxHeight(480))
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

// Toaster shows the window's toasts (app.Toast adds them) at the bottom
// right, over everything. second gives the one with an ID a second button,
// "" for none.
func Toaster(second func(id string) (label string, run func())) {
	ui.ToastViewportBase(func(v ui.Element) {
		v.Style(s.Position(s.Absolute), s.Bottom(16), s.Right(16), s.Gap(8), s.Width(356))
	}, func(t ui.ToastParts) {
		t.Root.Style(Row, s.Align(s.Start), popLook, Wide, s.Gap(8), s.Padding(12), s.FontSize(13),
			ui.Animate(enter), s.Enter(s.Opacity(0), s.Y(12)), s.Exit(s.Opacity(0)))
		switch t.Type {
		case "error":
			ui.Icon(icon.OctagonX).Style(I16, s.TextColor(s.Palette.Danger), s.Margin(1, 0, 0, 0))
		case "warning":
			ui.Icon(icon.TriangleAlert).Style(I16, s.TextColor(Amber), s.AlignSelf(s.Start), s.Margin(1, 0, 0, 0))
		case "success":
			ui.Icon(icon.CircleCheck).Style(I16, s.TextColor(Green), s.Margin(1, 0, 0, 0))
		}
		ui.Column().Style(Grow, s.Gap(2)).Children(func() {
			ui.Text(t.Title).Style(s.FontWeight(s.Medium))
			if t.Description != "" {
				ui.Text(t.Description).Style(s.FontSize(13), Muted, s.MaxLines(8)).Selectable()
			}
			if t.Action != "" {
				ui.Row().Style(Row, s.Gap(6), s.PaddingTop(6)).Children(func() {
					t.ActionButton().Label(t.Action).Style(btnBase, btnSize[XS], btnLook[Default]).Children(func() { ui.Text(t.Action) })
					if label, run := second(t.ID); label != "" {
						Button(Outline, XS, nil, label, func() {
							t.Dismiss()
							run()
						})
					}
				})
			}
		})
		t.CloseButton().Label("Dismiss").Style(btnBase, s.Size(20, 20), s.Radius(6), Muted, s.Hover(s.Background(Accent))).
			Children(func() { ui.Icon(icon.X).Style(I12) })
	})
}

// Match scores how text matches what was typed, letters in order: higher is
// better, -1 no match. Runs of letters and starts of words count most.
func Match(q, text string) int {
	qs, ts := []rune(strings.ToLower(strings.TrimSpace(q))), []rune(strings.ToLower(text))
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
