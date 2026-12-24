package kit

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
)

// Toasts and dialogs share the window by one rule: a toast is never over a
// dialog's or a sheet's buttons, which are along its bottom.
//
//   - With none open, toasts are at the bottom right.
//   - With one open, at the bottom left, no wider than the room beside it.
//   - Without room beside it (a narrow window), at the top, over its title;
//     and a question, which has buttons of its own and waits in Messages too,
//     doesn't show until it closes.
//   - Over a page with buttons at its foot, above those; its questions
//     wait in it. (An error with a second button, as Try again, is none.)

const (
	toastWidth = 356
	toastEdge  = 16
	toastLeast = 220 // narrower than this isn't a toast
)

// panel is an open Dialog or sheet.
type panel struct {
	width float32
	sheet bool
}

// panels are those open, the last on top. The app has one window.
var panels = ui.NewSignalFunc([]*panel(nil), nil)

// DialogOpen says whether a Dialog or sheet is open. Don't call it in a
// binding.
func DialogOpen() bool { return len(panels.Peek()) > 0 }

// OnDialogs runs fn as the first Dialog or sheet opens and as the last closes.
// Call it in a view.
func OnDialogs(fn func(open bool)) {
	ui.Watch(func() bool { return len(panels.Get()) > 0 }, func(open, _ bool) { fn(open) })
}

// track keeps panels as open changes, in the view the dialog is made in.
func track(open *ui.Signal[bool], width float32, sheet bool) {
	p := &panel{width, sheet}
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

// Toaster shows the window's toasts (app.Toast adds them). second gives the
// one with an ID a second button, "" for none: that one is a question. foot
// is the height at the window's bottom to leave free now.
func Toaster(second func(id string) (label string, run func()), foot func() float32) {
	size := ui.Current().Size()
	ui.ToastViewportBase(func(v ui.Element) {
		// More than fit scroll, the newest in sight.
		v.Style(s.Position(s.Absolute), s.Gap(8), s.Overflow(s.Scroll), s.Dynamic(func() s.Attr {
			open := panels.Get()
			w, beside := place(size.Get().Width, open)
			all := s.Of(s.Width(w), s.MaxHeight(size.Get().Height-2*toastEdge))
			switch {
			case len(open) == 0:
				return s.Of(all, s.MaxHeight(size.Get().Height-2*toastEdge-foot()), s.Bottom(toastEdge+foot()), s.Right(toastEdge))
			case beside:
				return s.Of(all, s.Bottom(toastEdge), s.Left(toastEdge))
			}
			return s.Of(all, s.Top(toastEdge), s.Left(toastEdge))
		})).FollowEnd()
	}, func(t ui.ToastParts) {
		label, run := second(t.ID)
		t.Root.Hidden(func() bool {
			_, beside := place(size.Get().Width, panels.Get())
			return label != "" && (!beside || foot() > 0 && t.Type != "error")
		})
		t.Root.Style(Row, s.Align(s.Start), popLook, Wide, s.NoShrink(true), s.Gap(8), s.Padding(12), s.FontSize(13),
			ui.Animate(enter), s.Enter(s.Opacity(0), s.Y(12)), s.Exit(s.Opacity(0)))
		switch t.Type {
		case "error":
			ui.Icon(icon.OctagonX).Style(I16, s.TextColor(s.Palette.Danger), s.AlignSelf(s.Start), s.Margin(1, 0, 0, 0))
		case "warning":
			ui.Icon(icon.TriangleAlert).Style(I16, s.TextColor(Amber), s.AlignSelf(s.Start), s.Margin(1, 0, 0, 0))
		case "success":
			ui.Icon(icon.CircleCheck).Style(I16, s.TextColor(Green), s.AlignSelf(s.Start), s.Margin(1, 0, 0, 0))
		}
		ui.Column().Style(Grow, s.Gap(2)).Children(func() {
			ui.Text(t.Title).Style(s.FontWeight(s.Medium), s.MaxLines(4)).TooltipTruncated()
			if t.Description != "" {
				ui.Text(t.Description).Style(s.FontSize(13), Muted, s.MaxLines(8)).TooltipTruncated().Selectable()
			}
			if t.Action != "" {
				ui.Row().Style(Row, s.Gap(6), s.PaddingTop(6)).Children(func() {
					t.ActionButton().Label(t.Action).Style(btnBase, btnSize[XS], btnLook[Default]).Children(func() { ui.Text(t.Action) })
					if label != "" {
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
