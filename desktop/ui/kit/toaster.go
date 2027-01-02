package kit

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
)

// Toasts float: nothing moves or gets smaller for them, and by one rule they
// take the press of nothing that can't be reached otherwise:
//
//   - With no dialog open they're at the bottom right, above the bar of
//     controls at the page's foot, if it has one (Foot). A page scrolls on
//     past its end while they show, so that its end can be seen (Page,
//     ListPadding); an editor does anyway.
//     In a low window they're one line each, of which the newest shows.
//   - With one open, at the bottom left, no wider than the room beside it;
//     with a sheet, just left of it, as the page there goes on.
//   - Without room beside it (a narrow window), at the top, over its title:
//     one line of the newest, all of it once the dialog closes; and a
//     question, which has buttons of its own and waits in Messages too,
//     doesn't show until then.
//
// The keyboard gets to them with FocusToast.

const (
	toastWidth = 356
	toastEdge  = 16
	toastLeast = 220 // narrower than this isn't a toast
	toastLine  = 38  // one line of one
	toastLow   = 560 // a window lower than this is a low one
	toastLong  = 640 // the widest of one line
	toastAll   = 144 // what a question's text has, scrolling: half a line shows that there's more
	toastSide  = 290 // what one line leaves of the width: the sidebar's
)

// panel is an open Dialog or sheet.
type panel struct {
	width float32
	sheet bool
	at    ui.Element // a sheet's, while it's open, and what closes it
	close func()
	of    func() string // what it's of, nil for one that doesn't change
	kept  int           // how often it was to close and didn't (Dialog.Keep)
}

// is what the sheet is of.
func (p *panel) is() string {
	if p.of == nil {
		return ""
	}
	return ui.Untrack(p.of)
}

// clicking is whether a click beside a sheet is under way: it closes that, and
// asks about what isn't saved there.
var clicking bool

// Clicking is that, for a sheet that follows what's on screen.
func Clicking() bool { return clicking }

// SheetsIn has a click in view, the window's, close the sheets beside it, once
// what was clicked had its click: the page may move as it gets their room back.
// A click on a toast, a menu or a dialog isn't in the view, and a drag, as of
// a scroll bar, a selection or the window, isn't a click.
func SheetsIn(view ui.Element) {
	const still = 5
	type was struct {
		p    *panel
		of   string
		kept int
	}
	var open []was
	var x, y float32
	view.ObserveInput(func(e ui.InputEvent) {
		switch {
		case e.Kind == ui.InputPointerDown:
			open = nil
			if e.Button != 0 {
				break
			}
			for _, p := range panels.Peek() {
				if p.sheet && p.close != nil {
					open = append(open, was{p, p.is(), p.kept})
				}
			}
			x, y, clicking = e.X, e.Y, len(open) > 0
		case e.Kind == ui.InputPointerUp && len(open) > 0:
			at := open
			open = nil
			click := !e.Canceled && max(e.X-x, x-e.X, e.Y-y, y-e.Y) <= still
			NextFrame(func() {
				clicking = false
				for _, o := range at {
					if click && slices.Contains(panels.Peek(), o.p) && o.p.is() == o.of && o.p.kept == o.kept {
						o.p.close()
					}
				}
			})
		}
	})
}

// modal is those that take the window over: all but the sheets, which are
// beside what's on screen.
func modal(open []*panel) []*panel {
	return slices.DeleteFunc(slices.Clone(open), func(p *panel) bool { return p.sheet })
}

// panels are those open, the last on top. The app has one window.
var panels = ui.NewSignalFunc([]*panel(nil), nil)

// DialogOpen says whether a Dialog is open, which has the window to itself: a
// sheet hasn't. Don't call it in a binding.
func DialogOpen() bool { return len(modal(panels.Peek())) > 0 }

// Dialogs is DialogOpen for a binding, which follows it.
func Dialogs() bool { return len(modal(panels.Get())) > 0 }

// TopDialog tells the Dialog on top from the others; nil if none is open. Don't call it in a binding.
func TopDialog() any {
	if open := modal(panels.Peek()); len(open) > 0 {
		return open[len(open)-1]
	}
	return nil
}

// OnDialogs runs fn as the first Dialog opens and as the last closes.
// Call it in a view.
func OnDialogs(fn func(open bool)) {
	ui.Watch(Dialogs, func(open, _ bool) { fn(open) })
}

// track keeps panels as open changes, in the view the dialog is made in.
func track(open *ui.Signal[bool], width float32, sheet bool) *panel {
	p := &panel{width: width, sheet: sheet}
	set := func(on bool) {
		if on != slices.Contains(panels.Peek(), p) {
			left := slices.DeleteFunc(slices.Clone(panels.Peek()), func(x *panel) bool { return x == p })
			if on {
				left = append(left, p)
			}
			panels.Set(left)
		}
	}
	ui.Watch(open.Get, func(on, _ bool) { set(on) })
	ui.OnCleanup(func() { set(false) })
	return p
}

// besideSheet is how much of the right edge open sheets take, 0 under a dialog.
func besideSheet(open []*panel) (w float32) {
	if len(modal(open)) > 0 {
		return 0
	}
	for _, p := range open {
		w = max(w, p.width)
	}
	return w
}

// place is where toasts go in a window this wide: the room for them beside
// what's open, and whether that is enough.
func place(window float32, open []*panel) (width float32, beside bool) {
	room := float32(toastWidth)
	for _, p := range open {
		left := window - min(p.width, window*0.94)
		if !p.sheet {
			left /= 2
		}
		room = min(room, left-2*toastEdge)
	}
	if room < toastLeast {
		return min(toastWidth, window-2*toastEdge), false
	}
	return room, true
}

// toastHeight is how high the toasts at the bottom right are now.
var toastHeight = ui.NewSignal(float32(0))

// feet are the bars at the feet of the pages that are made, shown or not.
var feet = ui.NewSignalFunc[[]*footBar](nil, nil)

type footBar struct {
	size ui.Reader[ui.Size]
	on   func() bool
}

// Foot has toasts stay above a bar of controls at the window's bottom, while
// on says that it shows: a tab that's hidden keeps its size. Call it in the
// view that makes the bar.
func Foot(bar ui.Element, on func() bool) {
	x, gone := &footBar{bar.Size(), on}, false
	ui.Current().Post(func() { // a view's body writes no signal
		if !gone {
			feet.Set(append(slices.Clone(feet.Peek()), x))
		}
	})
	ui.OnCleanup(func() {
		gone = true
		feet.Set(slices.DeleteFunc(slices.Clone(feet.Peek()), func(y *footBar) bool { return y == x }))
	})
}

// foot is how high the bar at the foot of what shows is.
func foot() (h float32) {
	for _, x := range feet.Get() {
		if x.on() {
			h = max(h, x.size.Get().Height)
		}
	}
	return h
}

// Page is a Scroll that fills the window's view to its foot: while toasts
// show, it scrolls on until its end is above them. Beside a sheet it's as wide
// as the room left, where that is enough for it.
func Page(fn func()) ui.Element {
	const least = 360 // what a page needs to be worth reading
	el := Scroll(nil)
	size := el.Size()
	return el.Children(func() {
		ui.Column().Style(Wide, s.Grow(1), s.Dynamic(func() s.Attr {
			if w := besideSheet(panels.Get()); size.Get().Width-w >= least {
				return s.PaddingRight(w)
			}
			return s.PaddingRight(0)
		})).Children(fn)
		ui.Box().Style(Wide, s.NoShrink(true), s.Dynamic(func() s.Attr { return s.Height(toastRoom()) }))
	})
}

// Alone is the one section of a page, whose title the header has.
func Alone(detail string, fn func()) {
	ui.Column().Style(Wide, s.Gap(16)).Children(func() {
		if detail != "" {
			ui.Text(detail).Style(Small)
		}
		fn()
	})
}

// Settings is a Page of sections, one under the other.
func Settings(fn func()) { PageOf(640, 28, fn) }

// PageOf is a Page whose content is in the middle, at most that wide, with gap
// between its parts.
func PageOf(width, gap float32, fn func()) {
	Page(func() {
		ui.Column().Style(Wide, s.Align(s.Center), s.Padding(24)).Children(func() {
			ui.Column().Style(Wide, s.MaxWidth(width), s.Gap(gap)).Children(fn)
		})
	})
}

// ListPadding is the padding of a list that reaches the view's foot: while
// toasts show, it scrolls on as a Page does.
func ListPadding(top, right, bottom, left float32) s.Attr {
	return s.Dynamic(func() s.Attr { return s.Padding(top, right, bottom+toastRoom(), left) })
}

// toastRoom is the height above the page's foot that toasts are over: none
// under a dialog, where nothing of the page can be pressed. It follows them.
func toastRoom() float32 {
	if h := toastHeight.Get(); h > 0 && !Dialogs() {
		return h + toastEdge
	}
	return 0
}

// noticed are the toasts that show, oldest first, with the button each gives
// the keyboard to.
var (
	noticed []*notice
	atToast *notice // the one that has the keyboard, by FocusToast
)

type notice struct {
	id     string
	button ui.Element
	back   func()
}

// ToastCloses says that the toast with an ID closes, before it does: the
// keyboard leaves it for the view.
func ToastCloses(id string) {
	if n := atToast; n != nil && n.id == id {
		atToast = nil
		n.back()
	}
}

// FocusToast gives the newest toast the keyboard, or the one before that which
// has it. False: there's none (before it).
func FocusToast() bool {
	at := slices.Index(noticed, atToast)
	if at < 0 {
		at = len(noticed)
	}
	if at--; at < 0 {
		atToast = nil
		return false
	}
	atToast = noticed[at]
	atToast.button.Focus(ui.FocusOptions{FocusVisible: true})
	return true
}

// AtToast says whether FocusToast's has the keyboard.
func AtToast() bool { return atToast != nil }

// Toaster shows the window's toasts (app.Toast adds them). second gives the
// one with an ID a second button, "" for none: that one is a question. open is
// what a press of its text does, nil for nothing; then all of it is there, and
// scrolls. quiet
// says that questions are on the page already. back takes the keyboard from a
// toast that has it as it goes.
func Toaster(second func(id string) (label string, run, open func()), quiet func() bool, back func()) {
	c := ui.Current()
	size := c.Size()
	// beside: there's room for whole toasts.
	beside := func() bool { _, ok := place(size.Get().Width, panels.Get()); return ok }
	low := func() bool { return len(panels.Get()) == 0 && size.Get().Height < toastLow }
	ui.ToastViewportBase(func(v ui.Element) {
		at := v.Size()
		ui.Watch(func() float32 { return at.Get().Height }, func(h, _ float32) { toastHeight.Set(h) })
		ui.OnCleanup(func() { toastHeight.Set(0) })
		// More than fit scroll, the newest in sight.
		v.Style(s.Position(s.Absolute), s.Gap(8), s.Overflow(s.Scroll), s.Dynamic(func() s.Attr {
			open := panels.Get()
			w, beside := place(size.Get().Width, open)
			switch {
			case low():
				return s.Of(s.Width(min(toastLong, size.Get().Width-toastSide)), s.MaxHeight(toastLine), s.Bottom(foot()+toastEdge/2), s.Right(toastEdge))
			case len(open) == 0:
				return s.Of(s.Width(w), s.MaxHeight(size.Get().Height*0.45), s.Bottom(foot()+toastEdge), s.Right(toastEdge))
			case beside && len(modal(open)) == 0:
				return s.Of(s.Width(w), s.MaxHeight(size.Get().Height*0.45), s.Bottom(foot()+toastEdge), s.Right(besideSheet(open)+toastEdge))
			case beside:
				return s.Of(s.Width(w), s.MaxHeight(size.Get().Height-2*toastEdge), s.Bottom(toastEdge), s.Left(toastEdge))
			}
			return s.Of(s.Width(w), s.MaxHeight(toastLine), s.Top(4), s.Left(toastEdge))
		})).FollowEnd()
	}, func(t ui.ToastParts) {
		label, run, open := second(t.ID)
		t.Root.Hidden(func() bool { return label != "" && t.Type != "error" && (!beside() || quiet()) })
		t.Root.Style(Row, s.Align(s.Start), popLook, Wide, s.NoShrink(true), s.Gap(8), s.FontSize(13),
			ui.Animate(enter), s.Enter(s.Opacity(0), s.Y(12)), s.Exit(s.Opacity(0)), s.Dynamic(func() s.Attr {
				switch {
				case low():
					return s.Of(s.Height(toastLine), s.Padding(6, 12), s.Align(s.Center))
				case beside():
					return s.Padding(12)
				}
				return s.Of(s.Height(toastLine), s.Padding(9, 12))
			}))
		at := s.Dynamic(func() s.Attr {
			if low() {
				return s.AlignSelf(s.Center)
			}
			return s.Of(s.AlignSelf(s.Start), s.Margin(1, 0, 0, 0))
		})
		switch t.Type {
		case "error":
			ui.Icon(icon.OctagonX).Style(I16, s.TextColor(s.Palette.Danger), at)
		case "warning":
			ui.Icon(icon.TriangleAlert).Style(I16, s.TextColor(Amber), at)
		case "success":
			ui.Icon(icon.CircleCheck).Style(I16, s.TextColor(Green), at)
		}
		n := &notice{id: t.ID, back: func() { c.Post(back) }} // once it's gone
		ui.Column().Style(Grow, s.Dynamic(func() s.Attr {
			if low() {
				return s.Of(Row, s.Gap(8))
			}
			return s.Gap(2)
		})).Children(func() {
			says := ui.Text(t.Title).Style(s.FontWeight(s.Medium), s.Dynamic(func() s.Attr {
				if beside() && !low() {
					return s.MaxLines(4)
				}
				if low() && t.Description == "" {
					return s.Of(One, Grow)
				}
				return s.SingleLine(true)
			})).TooltipTruncated()
			if open != nil {
				says.OnClick(open).Style(s.Cursor(s.CursorPointer))
			}
			switch {
			case t.Description != "" && open != nil:
				ui.ScrollView().Style(Wide, s.NoShrink(true), s.Dynamic(func() s.Attr {
					if low() {
						return s.Of(Grow, s.MaxHeight(toastLine/2))
					}
					return s.MaxHeight(toastAll)
				})).Hidden(func() bool { return !beside() }).Children(func() {
					ui.Text(t.Description).Label("Open it: "+t.Title).OnClick(open).Style(Wide, s.FontSize(13), Muted, s.Cursor(s.CursorPointer), s.Hover(s.TextColor(s.Palette.Text)), s.Dynamic(func() s.Attr {
						if low() {
							return One
						}
						return s.Attr{}
					}))
				})
			case t.Description != "":
				ui.Text(t.Description).Style(s.FontSize(13), Muted, s.Dynamic(func() s.Attr {
					if low() {
						return s.Of(One, Grow)
					}
					return s.MaxLines(8)
				})).TooltipTruncated().Selectable().Hidden(func() bool { return !beside() })
			}
			if t.Action != "" {
				ui.Row().Style(Row, s.NoShrink(true), s.Gap(6), s.Dynamic(func() s.Attr {
					if low() {
						return s.Attr{}
					}
					return s.PaddingTop(6)
				})).Hidden(func() bool { return !beside() }).Children(func() {
					n.button = t.ActionButton().KeepFocus().Label(t.Action).Style(btnBase, btnSize[XS], btnLook[Default]).Children(func() { ui.Text(t.Action) })
					if label != "" {
						Button(Outline, XS, nil, label, func() {
							t.Dismiss()
							run()
						}).KeepFocus()
					}
				})
			}
		})
		closing := t.CloseButton().KeepFocus().Label("Dismiss").Style(btnBase, s.Size(20, 20), s.Radius(6), Muted, s.Hover(s.Background(Accent))).
			Children(func() { ui.Icon(icon.X).Style(I12) })
		if t.Action == "" {
			n.button = closing
		}
		noticed = append(noticed, n)
		t.Root.OnFocusLeave(func() {
			if atToast == n {
				atToast = nil
			}
		})
		ui.OnCleanup(func() {
			noticed = slices.DeleteFunc(noticed, func(x *notice) bool { return x == n })
			ToastCloses(n.id) // or another took its place
		})
	})
}

// Bar is a line of buttons over a part of the window, such as an editor.
func Bar(fn func()) {
	ui.Row().Style(Row, Wide, s.NoShrink(true), s.Height(44), s.Gap(8), s.Padding(0, 12), s.BorderWidth(0, 0, 1, 0), s.BorderColor(Hairline)).Children(fn)
}
