package kit

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
)

// Variant is how a button looks.
type Variant int

const (
	Default Variant = iota // the one thing to do
	Outline
	Ghost
	Danger
)

// Size is a control's: XS 24, SM 28, MD 32 high.
type Size int

const (
	XS Size = iota
	SM
	MD
)

var btnSize = [...]s.Attr{
	XS: s.Of(s.Height(24), s.Padding(0, 8), s.Gap(4), s.FontSize(12), s.Radius(8)),
	SM: s.Of(s.Height(28), s.Padding(0, 10), s.Gap(4), s.FontSize(12.8), s.Radius(8)),
	MD: s.Of(s.Height(32), s.Padding(0, 10), s.Gap(6), s.FontSize(14), s.Radius(10)),
}
var iconSize = [...]s.Attr{
	XS: s.Of(s.Size(24, 24), s.Radius(8)),
	SM: s.Of(s.Size(28, 28), s.Radius(8)),
	MD: s.Of(s.Size(32, 32), s.Radius(10)),
}
var btnLook = [...]s.Attr{
	Default: s.Of(s.Background(Primary), s.TextColor(PrimaryText), s.Hover(s.Opacity(0.85))),
	Outline: s.Of(s.Background(InputFill), s.BorderWidth(1), s.BorderColor(Input), s.Hover(s.Background(Accent))),
	Ghost:   s.Of(s.Hover(s.Background(Accent))),
	Danger:  s.Of(s.Background(s.Hex("#ef44441a")), s.TextColor(s.Palette.Danger), s.Hover(s.Background(s.Hex("#ef444433")))),
}
var btnBase = s.Of(Row, s.Justify(s.Center), s.FontWeight(s.Medium), s.NoShrink(true), s.SingleLine(true))
var btnIcon = [...]s.Attr{I12, I14, I16}

// Button is a button with a text, and an icon before it unless ic is nil.
// Its label is its accessible name, which tests click.
func Button(v Variant, sz Size, ic *ui.SVG, label string, fn func()) ui.Element {
	return ui.ButtonBase().Style(btnBase, btnSize[sz], btnLook[v]).Label(label).OnClick(fn).Children(func() {
		if ic != nil {
			ui.Icon(ic).Style(btnIcon[sz])
		}
		ui.Text(label)
	})
}

// TurnButton is a Button whose label follows what a press does next. It stays
// the same one, so that the keyboard stays on it.
func TurnButton(v Variant, sz Size, label func() string, fn func()) ui.Element {
	return ui.ButtonBase().Style(btnBase, btnSize[sz], btnLook[v]).OnClick(fn).Children(func() { ui.Text(label) })
}

// LongButton is a Button for a label of any length, with a name in it: it's
// cut short, its whole text as the tooltip, where there's no room.
func LongButton(v Variant, sz Size, ic *ui.SVG, label string, fn func()) ui.Element {
	return ui.ButtonBase().Style(btnBase, btnSize[sz], btnLook[v], s.NoShrink(false), s.MinWidth(0)).Label(label).OnClick(fn).Children(func() {
		ui.Icon(ic).Style(btnIcon[sz])
		ui.Text(label).Style(One).TooltipTruncated()
	})
}

// KeyButton is a Button that says the key which presses it.
func KeyButton(v Variant, sz Size, ic *ui.SVG, label, key string, fn func()) ui.Element {
	return ui.ButtonBase().Style(btnBase, btnSize[sz], btnLook[v]).Label(label).OnClick(fn).Children(func() {
		ui.Icon(ic).Style(btnIcon[sz])
		ui.Text(label)
		ui.Text(key).Style(s.FontSize(12), s.Padding(0, 4), s.MinWidth(20), s.TextAlign(s.Center), s.Radius(6), s.LineHeight(20.0/12),
			s.Background(ld("#fafafa26", "#17171726")))
	})
}

// BusyButton shows a spinner and takes no clicks while busy is true.
func BusyButton(v Variant, sz Size, ic *ui.SVG, label string, busy *ui.Signal[bool], fn func()) ui.Element {
	return ui.ButtonBase().Style(btnBase, btnSize[sz], btnLook[v]).Label(label).OnClick(fn).Disabled(busy).Busy(busy).Children(func() {
		ui.Show(busy, func() { Spinner(12) }, func() {
			if ic != nil {
				ui.Icon(ic).Style(btnIcon[sz])
			}
		})
		ui.Text(label)
	})
}

// IconButton is a button that is an icon; label is its accessible name and
// its tooltip, with its keys (keys.Label) unless they're "".
func IconButton(sz Size, ic *ui.SVG, label, keys string, fn func()) ui.Element {
	b := ui.ButtonBase().Style(btnBase, iconSize[sz], Muted, s.Hover(s.Background(Accent), s.TextColor(s.Palette.Text))).
		Label(label).OnClick(fn).Children(func() { ui.Icon(ic).Style([...]s.Attr{I12, I16, I16}[sz]) })
	return Tip(b, label, keys)
}

// Tip gives el a tooltip, with a shortcut beside it unless keys is "".
func Tip(el ui.Element, text, keys string) ui.Element {
	full := text
	if keys != "" {
		full += " (" + keys + ")"
	}
	ui.TooltipBase(el, full, func(tip ui.Element) {
		tip.Style(Row, s.Gap(6), s.MaxWidth(320), s.Padding(6, 12), s.Radius(8), s.FontSize(12),
			s.Background(s.Palette.Text), s.TextColor(s.Palette.Background))
		ui.Text(text).Style(s.MinWidth(0), s.Shrink(1), s.MaxLines(12)) // else what a program said may run off the window
		if keys != "" {
			ui.Text(keys).Style(s.Padding(0, 4), s.Radius(6), s.FontWeight(s.Medium), s.NoShrink(true), s.SingleLine(true),
				s.Background(ld("#ffffff33", "#0a0a0a1a")))
		}
	})
	return el
}

// Kbd is a key, or a chord as keys.Label writes it.
func Kbd(text string) ui.Element {
	return ui.Text(text).Style(s.FontSize(12), s.FontWeight(s.Medium), s.Padding(0, 4), s.Height(20), s.MinWidth(20), s.TextAlign(s.Center), s.Radius(6),
		s.Background(Accent), Muted, s.SingleLine(true), s.NoShrink(true), s.LineHeight(20.0/12))
}

// Badge is a small rounded label.
func Badge(t Tone, text string) ui.Element {
	st := s.Of(s.Background(Accent), s.TextColor(s.Palette.Text))
	if t != Neutral {
		st = noteTone[t]
	}
	return ui.Text(text).Style(s.Height(20), s.LineHeight(18.0/12), s.Padding(0, 8), s.Radius(999), s.BorderWidth(1), s.BorderColor(s.Transparent), s.FontSize(12),
		s.FontWeight(s.Medium), s.SingleLine(true), s.NoShrink(true), st)
}

// Count is a number of things waiting; it asks for the user in amber.
func Count(text string, asks bool) ui.Element {
	st := s.Of(s.Background(Accent), Muted)
	if asks {
		st = s.Of(s.Background(Pill), s.TextColor(Black))
	}
	return ui.Text(text).Style(s.FontSize(10), s.FontWeight(s.Medium), s.Padding(0, 6), s.Radius(999), s.LineHeight(1.6), s.SingleLine(true), s.NoShrink(true), st)
}

// Tone colours notes and badges.
type Tone int

const (
	Neutral Tone = iota
	Info
	Warn
	Bad
	Good
)

var noteTone = [...]s.Attr{
	Neutral: s.Of(s.BorderColor(s.Palette.Border), s.Background(Popover)),
	Info:    s.Of(s.BorderColor(s.Hex("#0ea5e940")), s.Background(s.Hex("#0ea5e91a")), s.TextColor(ld("#075985", "#e0f2fe"))),
	Warn:    s.Of(s.BorderColor(s.Hex("#f59e0b59")), s.Background(s.Hex("#f59e0b1a")), s.TextColor(ld("#92400e", "#fef3c7"))),
	Bad:     s.Of(s.BorderColor(s.Hex("#ef444466")), s.Background(s.Hex("#ef44441a")), s.TextColor(ld("#991b1b", "#fecaca"))),
	Good:    s.Of(s.BorderColor(s.Hex("#10b98140")), s.Background(s.Hex("#10b9811a")), s.TextColor(ld("#065f46", "#a7f3d0"))),
}

// Note is a tinted box (an alert): a title, a text, and what more makes,
// each left out when empty.
func Note(t Tone, ic *ui.SVG, title, body string, more ...func()) ui.Element {
	el := ui.Row().Style(s.Align(s.Start), Wide, s.Gap(8), s.Padding(10), s.FontSize(12), s.BorderWidth(1), s.Radius(10), noteTone[t])
	if t == Bad {
		el.Role(ui.RoleAlert)
	}
	return el.Children(func() {
		if ic != nil {
			ui.Icon(ic).Style(I16, s.AlignSelf(s.Start), s.Margin(1, 0, 0, 0))
		}
		ui.Column().Style(Grow, s.Gap(4)).Children(func() {
			if title != "" {
				ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Medium))
			}
			if body != "" {
				ui.Text(body).Style(s.Opacity(0.9)).Selectable()
			}
			for _, fn := range more {
				fn()
			}
		})
	})
}

// BadLook is a Bad note's, for one that is a single line.
var BadLook = s.Of(s.BorderWidth(1), noteTone[Bad])

// Strip is a notice across a view, under its header.
func Strip(t Tone, fn func()) ui.Element {
	return ui.Row().Style(Row, Wide, s.NoShrink(true), s.Gap(12), s.Padding(6, 12), s.FontSize(12), s.BorderWidth(0, 0, 1, 0), noteTone[t]).Children(fn)
}

// ErrorBox shows an error that can be selected and copied; nothing while
// text is "". Where nothing around it scrolls it's given the lines it may
// take: a longer one is cut there, whole in its tooltip and in what's copied.
func ErrorBox(text func() string, lines ...int) {
	ui.DynamicOn(text, func(msg string) {
		if msg == "" {
			return
		}
		ui.Row().Role(ui.RoleAlert).Style(s.Align(s.Start), Wide, s.Gap(8), s.Padding(10), s.FontSize(14), s.BorderWidth(1), s.Radius(10), noteTone[Bad]).Children(func() {
			ui.Icon(icon.AlertCircle).Style(I16, s.AlignSelf(s.Start), s.Margin(2, 0, 0, 0))
			t := ui.Text(msg).Style(Grow).Selectable()
			if len(lines) > 0 {
				t.Style(s.MaxLines(lines[0])).TooltipTruncated()
			}
			c := ui.Current()
			IconButton(XS, icon.Copy, "Copy the error", "", func() { c.WriteClipboard(msg) })
		})
	})
}

// CodeBox is a command to copy and run elsewhere.
func CodeBox(code string) ui.Element {
	c, copied := ui.Current(), ui.NewSignal(false)
	return ui.Row().Style(Row, Wide, s.Gap(8), s.Padding(4, 4, 4, 10), s.Radius(8), s.BorderWidth(1), s.BorderColor(Hairline), s.Background(s.Palette.Background)).Children(func() {
		ui.Text(code).Style(Grow, Mono, s.FontSize(12), s.TextColor(s.Palette.Text)).Selectable()
		ui.DynamicOn(copied.Get, func(done bool) {
			ic, t := icon.Copy, "Copy"
			if done {
				ic, t = icon.Check, "Copied"
			}
			Button(Ghost, XS, ic, t, func() {
				c.WriteClipboard(code)
				copied.Set(true)
				c.After(1500*ms, func() { copied.Set(false) })
			}).Label("Copy the command")
		})
	})
}

// Dot is an agent's or a link's state (core's tone, shown by StateDot).
func Dot(size float32, c s.Color) ui.Element {
	return ui.Box().Style(Square(size), s.Radius(size/2), s.NoShrink(true), s.Background(c))
}

// Card is a box of related things.
func Card(fn func()) ui.Element {
	return ui.Column().Style(Wide, s.Padding(16), s.Gap(16), s.Radius(14), s.Background(Popover), s.BorderWidth(1), s.BorderColor(Ring), s.FontSize(14)).Children(fn)
}

// Empty is what a view shows with nothing in it: an illustration (Art's
// names, "" for none), a title, a text, and what to do about it. It scrolls
// where there's too little room.
func Empty(art, title, body string, actions ...func()) ui.Element {
	return Scroll(func() { empty(art, title, body, actions) })
}

func empty(art, title, body string, actions []func()) {
	ui.Column().Style(s.MinHeight(s.Fill), Wide, s.Align(s.Center), s.Justify(s.Center), s.Gap(16), s.Padding(24)).Children(func() {
		if art != "" {
			w := float32(128)
			if name := art; name == "activity" || name == "peers" || name == "machines" { // twice as wide as high
				w = 224
			}
			Art(art, w)
		}
		ui.Column().Style(s.Align(s.Center), s.Gap(8), s.MaxWidth(384), s.TextAlign(s.Center)).Children(func() {
			ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Medium))
			if body != "" {
				ui.Text(body).Style(s.FontSize(14), Muted, s.LineHeight(1.6), s.TextAlign(s.Center))
			}
		})
		if len(actions) > 0 {
			ui.Row().Style(Row, s.Gap(8)).Children(func() {
				for _, fn := range actions {
					fn()
				}
			})
		}
	})
}

// Spinner turns while something is under way.
func Spinner(size float32) ui.Element {
	return ui.Spinner().Style(Square(size), s.NoShrink(true))
}

// Progress is a bar: done of 1, or on its way when below 0.
func Progress(label string, done func() float64) ui.Element {
	return ui.ProgressBar(done).Label(label).Style(Wide, s.Height(4), s.Radius(2), s.Background(Accent))
}

// Scroll is a column that scrolls and takes the room there is.
func Scroll(fn func()) ui.Element {
	el := ui.ScrollView().Style(s.Grow(1), Wide, s.MinHeight(0))
	if fn != nil {
		el.Children(fn)
	}
	return el
}

// Column of a Table: its title, and its width (0: it shares what's left).
type Column struct {
	Title string
	Width float32
}

// Table is a plain table of a few dozen rows, each with a cell per column.
// For thousands, or sorting and resizing, use ui.Table.
func Table[T any, K comparable](cols []Column, rows func() []T, key func(T) K, cell func(row T, col int)) ui.Element {
	width := func(c Column) s.Attr {
		if c.Width > 0 {
			return s.Of(s.Width(c.Width), s.NoShrink(true))
		}
		return s.Of(s.Grow(1), s.Basis(0), s.MinWidth(0))
	}
	return ui.Column().Role(ui.RoleTable).Style(Wide, s.FontSize(14)).Children(func() {
		ui.Row().Role(ui.RoleRow).Style(Row, Wide, s.Height(40), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			for _, c := range cols {
				ui.Text(c.Title).Role(ui.RoleColumnHeader).Style(width(c), s.Padding(0, 8), s.FontWeight(s.Medium), s.SingleLine(true))
			}
		})
		ui.For(rows, key, func(r T) {
			ui.Row().Role(ui.RoleRow).Style(Row, Wide, s.MinHeight(40), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border), s.Hover(s.Background(AccentHalf))).Children(func() {
				for i, c := range cols {
					ui.Row().Role(ui.RoleCell).Style(Row, width(c), s.Padding(8), s.Gap(6)).Children(func() { cell(r, i) })
				}
			})
		})
	})
}

// Plural is "1 agent", "2 agents".
func Plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return strings.Join([]string{itoa(n), one + "s"}, " ")
}

// FootLine is a line at the sidebar's foot: something the app has to say, and
// what a click does about it.
func FootLine(ic *ui.SVG, text, tip string, fn func()) {
	Tip(ui.ButtonBase().Label(text).Style(Row, Wide, s.Justify(s.Start), s.Gap(8), s.Padding(5, 8), s.Radius(8), Small, s.Hover(s.Background(SidebarAccent), s.TextColor(s.Palette.Text))).OnClick(fn).Children(func() {
		ui.Icon(ic).Style(I14)
		ui.Text(text).Style(One)
	}), tip, "")
}
