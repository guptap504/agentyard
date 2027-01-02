package kit

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
)

const ms = time.Millisecond

func itoa(n int) string { return strconv.Itoa(n) }

var inputLook = s.Of(Wide, s.Radius(10), s.BorderWidth(1), s.BorderColor(Input), s.Background(InputFill), s.FontSize(14),
	s.PlaceholderColor(s.Palette.TextMuted), s.Focused(s.BorderColor(InputRing)), s.Invalid(s.BorderColor(s.Palette.Danger)))
var inputStyle = s.Of(inputLook, s.Height(32), s.Padding(0, 10))

// TextField is a line of text. Its label names it for assistive technology
// and tests; put it in a Field for one that shows.
func TextField(v *ui.Signal[string], label, placeholder string) *ui.TextInputElement {
	in := ui.TextInput(v)
	in.Label(label).Placeholder(placeholder).Style(inputStyle)
	return in
}

// TextArea is several lines, high enough for rows of them.
func TextArea(v *ui.Signal[string], label, placeholder string, rows int) ui.Element {
	return ui.TextArea(v).Label(label).Placeholder(placeholder).
		Style(inputLook, s.Padding(8, 10), s.LineHeight(1.43), s.Height(float32(rows)*20+18))
}

// GrowingField is a field of one line that grows with its text, up to most
// lines of it.
func GrowingField(v *ui.Signal[string], label string, most int) *ui.TextAreaElement {
	in := ui.TextArea(v).Lines(1, most)
	in.Label(label).Style(inputLook, s.Padding(5, 10), s.LineHeight(1.43), s.MinHeight(0))
	return in
}

// SearchField is a text field with a magnifier.
func SearchField(v *ui.Signal[string], label, placeholder string) ui.Element {
	return searchField(v, label, placeholder, false)
}

// SearchFirst is a SearchField that has the keyboard as it shows.
func SearchFirst(v *ui.Signal[string], label, placeholder string) ui.Element {
	return searchField(v, label, placeholder, true)
}

func searchField(v *ui.Signal[string], label, placeholder string, first bool) ui.Element {
	return ui.Row().Style(Row, Wide, s.Height(32), s.NoShrink(true), s.Gap(8), s.Padding(0, 8), s.Radius(10), s.Background(AccentHalf)).Children(func() {
		ui.Icon(icon.Search).Style(I16, Muted)
		in := ui.TextInput(v).Label(label).Placeholder(placeholder).Style(BareInput)
		if first {
			in.AutoFocus()
		}
	})
}

// BareInput is a field inside something that has the look of one.
var BareInput = s.Of(Grow, s.BorderWidth(0), s.Background(s.Transparent), s.FontSize(14), s.PlaceholderColor(s.Palette.TextMuted), s.Padding(0))

// Field is a row of a form: its name on the left; the control, and under it
// a hint, an error in its place, or why it doesn't apply.
type Field struct {
	Label string
	Icon  *ui.SVG
	Hint  string
	// HintOf, when set, is shown instead of Hint, and follows what it reads.
	HintOf func() string
	// Error is what's wrong with what was given ("" nothing), and Why why
	// the field doesn't apply now, which dims it. Both may be nil.
	Error, Why func() string
}

// Show makes the field with its control.
func (f Field) Show(control func()) ui.Element {
	why := f.Why
	if why == nil {
		why = func() string { return "" }
	}
	wrong := f.Error
	if wrong == nil {
		wrong = func() string { return "" }
	}
	off := func() bool { return why() != "" }
	return ui.Row().Role(ui.RoleGroup).Label(f.Label).Style(Wide, s.Align(s.Start), s.Gap(16)).Children(func() {
		ui.Row().Style(Row, s.Width(136), s.NoShrink(true), s.Gap(6), s.Padding(6, 0, 0, 0), Muted, s.FontSize(14)).Children(func() {
			if f.Icon != nil {
				ui.Icon(f.Icon).Style(I14)
			}
			ui.Text(f.Label)
		})
		ui.Column().Style(Grow, s.Gap(4)).Children(func() {
			ui.Column().Style(Wide, s.Gap(4)).Disabled(off).Children(control)
			ui.Dynamic(func() {
				switch {
				case why() != "":
					ui.Text(why()).Style(s.FontSize(12), s.TextColor(Amber))
				case wrong() != "":
					ui.Text(wrong()).Role(ui.RoleAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
				case f.HintOf != nil:
					if h := f.HintOf(); h != "" {
						ui.Text(h).Style(s.FontSize(12), Muted)
					}
				case f.Hint != "":
					ui.Text(f.Hint).Style(s.FontSize(12), Muted)
				}
			})
		})
	})
}

// Section is a titled block of a form.
func Section(ic *ui.SVG, title, hint string, fn func()) ui.Element {
	return ui.Column().Role(ui.RoleGroup).Label(title).Style(Wide, s.Gap(12)).Children(func() {
		ui.Column().Style(s.Gap(2)).Children(func() {
			ui.Row().Style(Row, s.Gap(8)).Children(func() {
				if ic != nil {
					ui.Icon(ic).Style(I16, Muted)
				}
				ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Medium))
			})
			if hint != "" {
				ui.Text(hint).Style(Small)
			}
		})
		fn()
	})
}

// Bind is a signal for a control: it follows get, and set hears the user.
func Bind[T comparable](get func() T, set func(T)) *ui.Signal[T] {
	v := ui.NewSignal(ui.Untrack(get))
	ui.Watch(get, func(now, _ T) { v.Set(now) })
	ui.Watch(v.Get, func(now, _ T) {
		if now != ui.Untrack(get) {
			set(now)
		}
	})
	return v
}

// Option is one choice of a Select or a Combo.
type Option struct {
	Value, Label, Detail string
	Icon                 *ui.SVG
	Disabled             string // why it can't be chosen ("" it can)
}

var popShadow = s.Shadow(s.BoxShadow{Y: 4, Blur: 6, Spread: -1, Color: s.RGBA(0, 0, 0, 0.1)}, s.BoxShadow{Y: 2, Blur: 4, Spread: -2, Color: s.RGBA(0, 0, 0, 0.1)})
var popLook = s.Of(s.Background(Popover), s.BorderWidth(1), s.BorderColor(Ring), s.Radius(10), popShadow, s.FontSize(14), s.TextColor(s.Palette.Text))

// Suggestions is the look of a list under a field, of what may be meant.
var Suggestions = s.Of(popLook, s.Padding(4), s.MaxHeight(360), s.Overflow(s.Scroll))

var optionLook = s.Of(Row, s.Align(s.Start), Wide, s.Gap(8), s.Padding(6, 8), s.Radius(8), s.FontSize(14))

func optionBody(o Option, chosen func() bool) {
	if o.Icon != nil {
		ui.Icon(o.Icon).Style(I16, Muted, s.Margin(2, 0, 0, 0))
	}
	ui.Column().Style(Grow).Children(func() {
		ui.Text(o.Label)
		if d := cmpOr(o.Disabled, o.Detail); d != "" {
			ui.Text(d).Style(s.FontSize(12), Muted)
		}
	})
	ui.Show(chosen, func() { ui.Icon(icon.Check).Style(I16, s.Margin(2, 0, 0, 0)) })
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Select is a drop-down of options with an icon and a line on each. A value
// that isn't among them shows as it's written.
func Select(v *ui.Signal[string], label string, opts func() []Option) ui.Element {
	sel := ui.SelectBase(v)
	sel.Trigger.Label(label).Style(inputStyle, Row, s.Gap(8)).Children(func() {
		ui.Dynamic(func() {
			val, all := v.Get(), opts()
			i := slices.IndexFunc(all, func(o Option) bool { return o.Value == val })
			if i < 0 {
				ui.Text(cmpOr(val, "Choose…")).Style(One, Grow, Muted)
				return
			}
			if o := all[i]; true {
				if o.Icon != nil {
					ui.Icon(o.Icon).Style(I16, Muted)
				}
				ui.Text(o.Label).Style(One).TooltipTruncated()
				d := ""
				if o.Value == "" { // the unset choice says what it stands for
					d = o.Detail
				}
				ui.Text(d).Style(One, Grow, Small, s.Shrink(16)) // before the label does
			}
		})
		ui.Icon(icon.ChevronsUpDown).Style(I14, Muted)
	})
	sel.Popup(func(panel ui.Element) {
		panel.Style(popLook, s.Padding(4), s.MinWidth(288), s.MaxHeight(360), s.Overflow(s.Scroll))
		for _, o := range ui.Untrack(opts) { // as they are when it opens
			sel.Item(o.Value).Label(o.Label).Disabled(o.Disabled != "").Style(optionLook, s.Focused(s.Background(Accent))).
				Children(func() { optionBody(o, func() bool { return v.Get() == o.Value }) })
		}
	}, ui.Placement{Offset: 4, MatchWidth: true, SwallowOutside: true})
	return sel.Trigger
}

// Combo is a text field with suggestions, which takes any other text too.
func Combo(v *ui.Signal[string], label, placeholder string, opts func() []Option) *ui.TextInputElement {
	cb := ui.ComboboxBase(v)
	cb.Input.Label(label).Placeholder(placeholder).Style(inputStyle)
	cb.Popup(func(panel ui.Element) {
		panel.Style(popLook, s.Padding(4), s.MaxHeight(280), s.Overflow(s.Scroll))
		ui.For(func() []Option {
			var out []Option
			for _, o := range opts() {
				if q := cb.Filter(); Match(q, o.Label+" "+o.Value) >= 0 {
					out = append(out, o)
				}
			}
			return out
		}, func(o Option) string { return o.Value }, func(o Option) {
			cb.Item(o.Value).Label(o.Label).Disabled(o.Disabled != "").Style(optionLook, s.Checked(s.Background(Accent))).
				Children(func() { optionBody(o, func() bool { return v.Get() == o.Value }) })
		})
		cb.Empty(func() { ui.Text("Not a known one: it's used as typed.").Style(s.Padding(6, 8), Small) })
	}, ui.Placement{Offset: 4, MatchWidth: true})
	return cb.Input
}

// Checkbox is a box to tick with a text, and a line under it unless "".
func Checkbox(v *ui.Signal[bool], label, detail string) ui.Element {
	return ui.CheckboxBase(v).Label(label).Description(detail).Style(Row, s.Align(s.Start), s.Gap(8), s.Radius(4)).Children(func() {
		ui.Row().Style(Row, s.Justify(s.Center), s.Size(16, 16), s.Margin(2, 0, 0, 0), s.Radius(4), s.NoShrink(true), s.BorderWidth(1), s.Dynamic(func() s.Attr {
			if v.Get() {
				return s.Of(s.Background(Primary), s.BorderColor(Primary), s.TextColor(PrimaryText))
			}
			return s.Of(s.Background(InputFill), s.BorderColor(Input))
		})).Children(func() { ui.Show(v, func() { ui.Icon(icon.Check).Style(I14) }) })
		labels(label, detail)
	})
}

// Switch turns something on or off at once, with its text on the left.
func Switch(v *ui.Signal[bool], label, detail string) ui.Element {
	return ui.SwitchBase(v).Label(label).Description(detail).Style(Row, Wide, s.Align(s.Start), s.Gap(16), s.Radius(6)).Children(func() {
		labels(label, detail)
		ui.Row().Style(s.Size(32, 18), s.Margin(1, 0, 0, 0), s.Radius(9), s.NoShrink(true), s.Padding(1), s.Dynamic(func() s.Attr {
			if v.Get() {
				return s.Background(Primary)
			}
			return s.Background(ld("#e5e5e5", "#ffffff33"))
		})).Children(func() {
			ui.Box().Style(s.Size(16, 16), s.Radius(8), ui.Animate(slide), s.Dynamic(func() s.Attr {
				if v.Get() {
					return s.Of(s.X(14), s.Background(ld("#ffffff", "#171717")))
				}
				return s.Of(s.X(0), s.Background(ld("#ffffff", "#fafafa")))
			}))
		})
	})
}

var slide = &ui.Transition{Animation: ui.Animation{Duration: 120 * ms}}

func labels(label, detail string) {
	ui.Column().Style(Grow, s.Gap(2)).Children(func() {
		ui.Text(label).Style(s.FontSize(14))
		if detail != "" {
			ui.Text(detail).Style(Small)
		}
	})
}

// Segments chooses one of a few, side by side.
func Segments(v *ui.Signal[string], label string, opts []Option) ui.Element {
	return ui.RadioGroup(func() {
		for _, o := range opts {
			ui.RadioBase(v, o.Value).Label(o.Label).Disabled(o.Disabled != "").Style(btnBase, s.Height(26), s.Gap(6), s.Padding(0, 10), s.Radius(8), s.FontSize(12.8), Muted,
				s.Hover(s.TextColor(s.Palette.Text)), s.Checked(s.Background(ld("#ffffff", "#ffffff1a")), s.TextColor(s.Palette.Text))).Children(func() {
				if o.Icon != nil {
					ui.Icon(o.Icon).Style(I14)
				}
				ui.Text(o.Label)
			})
		}
	}).Label(label).Style(Row, s.AlignSelf(s.Start), s.Gap(0), s.Padding(3), s.Radius(10), s.Background(Accent))
}

// Tabs are the pages of a dialog or a sheet: a row of names, and the page
// chosen under it.
type Tab struct {
	Label string
	Icon  *ui.SVG
	// Mark shows a dot on the tab while it's true: it needs an answer.
	Mark func() bool
	// Marked is what the dot says, "needs an answer" unless it's set.
	Marked string
	// Count shows a number after the label, unless it's 0; it may be nil.
	Count func() int
	View  func()
}

// Tabs shows them; at is the one chosen.
func Tabs(at *ui.Signal[int], label string, tabs []Tab) ui.Element {
	return ui.Column().Style(s.Grow(1), Wide, s.MinHeight(0), s.Gap(16)).Children(func() {
		t := ui.TabsBase(at)
		t.List.Label(label).Style(Row, s.NoShrink(true), s.Height(32), s.Padding(3), s.Radius(10), s.Background(Accent), s.AlignSelf(s.Start)).Children(func() {
			for _, x := range tabs {
				t.Tab().Label(x.Label).Style(btnBase, s.Height(26), s.Gap(6), s.Padding(0, 10), s.Radius(8), s.FontSize(14), Muted,
					s.Hover(s.TextColor(s.Palette.Text)), s.Checked(s.Background(ld("#ffffff", "#ffffff1a")), s.TextColor(s.Palette.Text))).Children(func() {
					if x.Icon != nil {
						ui.Icon(x.Icon).Style(I14)
					}
					ui.Text(x.Label)
					if x.Count != nil {
						ui.Show(func() bool { return x.Count() > 0 }, func() {
							ui.Text(func() string { return fmt.Sprintf("(%d)", x.Count()) })
						})
					}
					if x.Mark != nil {
						ui.Show(x.Mark, func() { Dot(6, Amber).Label(cmp.Or(x.Marked, "needs an answer")) })
					}
				})
			}
		})
		views := make([]func(), len(tabs))
		for i, x := range tabs {
			views[i] = x.View
		}
		ui.TabPanels(at, views...).Style(s.Grow(1), Wide, s.MinHeight(0))
	})
}

// Chips edits a list of short strings: Enter, a comma or a space adds what's
// typed (spaces: a space is part of it), × removes one, and Backspace in the
// empty field the last. check says why one won't do; it may be nil.
type Chips struct {
	Values      *ui.Signal[[]string]
	Label       string
	Placeholder string
	Spaces      bool
	Suggestions func() []string
	Check       func(string) string
}

func (c Chips) Show() ui.Element {
	text, bad := ui.NewSignal(""), ui.NewSignal("")
	set := func(v []string) { c.Values.Set(v) }
	add := func(raw string) {
		split := func(r rune) bool { return r == ',' || !c.Spaces && (r == ' ' || r == '\t' || r == '\n') }
		have := c.Values.Peek()
		var more []string
		for _, x := range strings.FieldsFunc(raw, split) {
			if x = strings.TrimSpace(x); x == "" || slices.Contains(have, x) || slices.Contains(more, x) {
				continue
			}
			if c.Check != nil {
				if why := c.Check(x); why != "" {
					bad.Set(why)
					return
				}
			}
			more = append(more, x)
		}
		bad.Set("")
		if len(more) > 0 {
			set(append(slices.Clone(have), more...))
		}
		text.Set("")
	}
	drop := func(x string) {
		set(slices.DeleteFunc(slices.Clone(c.Values.Peek()), func(y string) bool { return y == x }))
	}
	return ui.Column().Style(Wide, s.Gap(6)).Children(func() {
		ui.Row().Style(Row, Wide, s.Wrap(true), s.MinHeight(32), s.Gap(4), s.Padding(4, 6), s.Radius(10), s.BorderWidth(1), s.Background(InputFill), s.Dynamic(func() s.Attr {
			if bad.Get() != "" {
				return s.BorderColor(s.Palette.Danger)
			}
			return s.BorderColor(Input)
		})).Children(func() {
			ui.For(c.Values, func(x string) string { return x }, func(x string) {
				ui.Row().Style(Row, s.Gap(4), s.MaxWidth(s.Fill), s.Padding(2, 6), s.Radius(8), s.Background(Accent), Mono, s.FontSize(12)).Children(func() {
					ui.Text(x).Style(One).TooltipTruncated()
					ui.ButtonBase().Label("Remove "+x).OnClick(func() { drop(x) }).Style(Muted, s.NoShrink(true), s.Radius(4), s.Hover(s.TextColor(s.Palette.Text))).
						Children(func() { ui.Icon(icon.X).Style(I12) })
				})
			})
			in := ui.TextInput(text)
			in.Label(c.Label).Style(BareInput, s.MinWidth(112), Mono, s.FontSize(12), s.Height(20))
			in.Placeholder(func() string {
				if len(c.Values.Get()) > 0 {
					return ""
				}
				return c.Placeholder
			}).OnSubmit(func() { add(text.Peek()) })
			in.OnFocus(func(on bool) {
				if !on {
					add(text.Peek())
				}
			})
			in.OnKey(func(e ui.KeyEvent) bool {
				if v := c.Values.Peek(); e.Key == ui.KeyBackspace && text.Peek() == "" && len(v) > 0 {
					set(slices.Clone(v[:len(v)-1]))
					return true
				}
				return false
			})
			ui.Watch(text.Get, func(t, _ string) {
				if strings.Contains(t, ",") || !c.Spaces && strings.Contains(strings.TrimLeft(t, " "), " ") {
					add(t)
				}
			})
		})
		ui.Show(func() bool { return bad.Get() != "" }, func() {
			ui.Text(bad).Role(ui.RoleAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
		})
		if c.Suggestions != nil {
			ui.Row().Style(Row, s.Wrap(true), s.Gap(4)).Children(func() {
				ui.For(func() []string {
					have := c.Values.Get()
					return slices.DeleteFunc(slices.Clone(c.Suggestions()), func(x string) bool { return slices.Contains(have, x) })
				}, func(x string) string { return x }, func(x string) {
					ui.ButtonBase().Label("Add "+x).OnClick(func() { add(x) }).Style(Row, s.Gap(2), s.Padding(2, 6), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
						Mono, s.FontSize(11), Muted, s.Hover(s.TextColor(s.Palette.Text))).Children(func() {
						ui.Icon(icon.Plus).Style(I12)
						ui.Text(x)
					})
				})
			})
		}
	})
}

// PickChips chooses any of a few named things; each toggles.
func PickChips(v *ui.Signal[[]string], label string, opts func() []string) ui.Element {
	return ui.Row().Role(ui.RoleGroup).Label(label).Style(Row, s.Wrap(true), s.Gap(6)).Children(func() {
		ui.For(func() []string {
			all := slices.Clone(opts())
			for _, x := range v.Get() {
				if !slices.Contains(all, x) {
					all = append(all, x)
				}
			}
			return all
		}, func(x string) string { return x }, func(x string) {
			on := func() bool { return slices.Contains(v.Get(), x) }
			ui.ButtonBase().Label(x).Checked(on).OnClick(func() {
				if have := v.Peek(); slices.Contains(have, x) {
					v.Set(slices.DeleteFunc(slices.Clone(have), func(y string) bool { return y == x }))
				} else {
					v.Set(append(slices.Clone(have), x))
				}
			}).Style(Row, s.Height(28), s.Gap(6), s.Padding(0, 10), s.Radius(999), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.FontSize(12), Muted,
				s.Hover(s.TextColor(s.Palette.Text)), s.Checked(s.BorderColor(s.Hex("#0ea5e999")), s.Background(s.Hex("#0ea5e926")), s.TextColor(s.Palette.Text))).Children(func() {
				ui.Show(on, func() { ui.Icon(icon.Check).Style(I14, s.TextColor(Sky)) }, func() { ui.Icon(icon.Plus).Style(I14) })
				ui.Text(x)
			})
		})
	})
}

// SideItem is a page that a SideList goes to.
type SideItem struct {
	Title string
	Icon  *ui.SVG
	On    func() bool // it's the one on screen
	Go    func()
}

// SideList is the list of pages beside the one on screen: their icons alone
// where room, that of both, is too little.
func SideList(label string, room ui.Reader[ui.Size], items []SideItem) {
	const least = 640
	wide := func() bool { w := room.Get().Width; return w == 0 || w >= least }
	ui.Column().Role(ui.RoleNavigation).Label(label).Style(s.NoShrink(true), s.Height(s.Fill), s.Gap(2), s.Padding(12, 8), s.BorderWidth(0, 1, 0, 0), s.BorderColor(Hairline), s.Dynamic(func() s.Attr {
		if wide() {
			return s.Width(196)
		}
		return s.Width(49)
	})).Children(func() {
		for _, v := range items {
			ui.ButtonBase().Label(v.Title).Checked(v.On).OnClick(v.Go).
				Style(Row, Wide, s.Justify(s.Start), s.NoShrink(true), s.Height(32), s.Gap(8), s.Padding(0, 9), s.Radius(8), Muted,
					s.Hover(s.Background(AccentHalf), s.TextColor(s.Palette.Text)), s.Checked(s.Background(Accent), s.TextColor(s.Palette.Text))).Children(func() {
				ui.Icon(v.Icon).Style(I14)
				ui.Show(wide, func() { ui.Text(v.Title).Style(One) })
			}).Tooltip(func() string {
				if wide() {
					return ""
				}
				return v.Title
			})
		}
	})
}
