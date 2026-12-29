package browser

import (
	"github.com/ebitengine/purego/objc"

	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// NSEventPhase
const (
	phaseBegan     = 1 << 0
	phaseEnded     = 1 << 3
	phaseCancelled = 1 << 4
)

func (v *view) pinched(ev id) {
	k := v.mouse(wire.Pinch, ev)
	k.On, k.Zoom = true, max(1+objc.Send[float64](ev, sel("magnification")), .1)
	v.p.send(k)
	if objc.Send[uint](ev, sel("phase"))&(phaseEnded|phaseCancelled) != 0 {
		k.On = false
		v.p.send(k)
	}
}

// swipe is one, and how it shows.
type swipe struct {
	travels

	mark, arrow id // CALayer: a circle that comes in from the side
}

// swiped takes a scroll that is a swipe from the page.
func (v *view) swiped(ev id) bool {
	phase, took := objc.Send[uint](ev, sel("phase")), scrollOn
	switch {
	case objc.Send[uint](ev, sel("momentumPhase")) != 0:
		took = scrollFling
	case phase == 0:
		return false // a wheel
	case phase&phaseBegan != 0:
		took = scrollBegan
	case phase&phaseEnded != 0:
		took = scrollEnded
	case phase&phaseCancelled != 0:
		took = scrollCancelled
	}
	return v.sideways(took, objc.Send[float64](ev, sel("scrollingDeltaX")), objc.Send[float64](ev, sel("scrollingDeltaY")))
}

// swipes is whether the user has two fingers go back: it may be off, or three
// may do it.
func swipes() bool {
	return objc.Send[bool](class("NSEvent"), sel("isSwipeTrackingFromScrollEventsEnabled"))
}

// swiping shows how far a swipe is.
func (v *view) swiping(part float64) {
	const size, picture = 40, 20
	w := &v.swipe
	still(func() {
		if w.mark == 0 {
			w.mark, w.arrow = send(send(class("CALayer"), "alloc"), "init"), send(send(class("CALayer"), "alloc"), "init")
			name := "arrow.right"
			if w.way > 0 {
				name = "arrow.left"
			}
			white := send(class("NSColor"), "whiteColor")
			image := objc.Send[id](class("NSImage"), sel("imageWithSystemSymbolName:accessibilityDescription:"), text(name), id(0))
			image = send(image, "imageWithSymbolConfiguration:", send(class("NSImageSymbolConfiguration"), "configurationWithHierarchicalColor:", white))
			send(w.arrow, "setContents:", image)
			send(w.arrow, "setContentsGravity:", text("resizeAspect"))
			send(w.arrow, "setFrame:", rect{(size - picture) / 2, (size - picture) / 2, picture, picture})
			send(w.mark, "setCornerRadius:", float64(size/2))
			send(w.mark, "addSublayer:", w.arrow)
			send(send(v.v, "layer"), "addSublayer:", w.mark)
		}
		color := send(class("NSColor"), "colorWithSRGBRed:green:blue:alpha:", .25, .25, .25, .85)
		if part == 1 {
			color = send(class("NSColor"), "controlAccentColor")
		}
		send(w.mark, "setBackgroundColor:", send(color, "CGColor"))
		room := objc.Send[rect](v.v, sel("bounds"))
		at := part*(size+16) - size
		if w.way < 0 {
			at = room.W - size - at
		}
		send(w.mark, "setFrame:", rect{at, (room.H - size) / 2, size, size})
	})
}

func (v *view) unswipe() {
	w := &v.swipe
	if w.mark != 0 {
		still(func() { send(w.mark, "removeFromSuperlayer") })
		send(w.arrow, "release")
		send(w.mark, "release")
		w.mark, w.arrow = 0, 0
	}
}
