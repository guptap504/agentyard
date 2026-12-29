package browser

import (
	"math"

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

// swipe is two fingers that go sideways where the page has nothing to scroll
// that way: back or forward, once they let go far enough.
type swipe struct {
	x, y float64
	on   bool // the fingers are down
	way  float64
	goes bool // it's one: the page doesn't get the scroll any more

	mark, arrow id // CALayer: a circle that comes in from the side
}

// far is how many points of scrolling it takes.
const far = 100

// swiped takes a scroll that is a swipe from the page.
func (v *view) swiped(ev id) bool {
	w := &v.swipe
	phase := objc.Send[uint](ev, sel("phase"))
	if objc.Send[uint](ev, sel("momentumPhase")) != 0 {
		return w.goes // it runs on after a swipe
	}
	if phase == 0 { // a wheel
		return false
	}
	if phase&phaseBegan != 0 {
		v.unswipe()
		w.x, w.y, w.way, w.goes, w.on = 0, 0, 0, false, true
	}
	w.x += objc.Send[float64](ev, sel("scrollingDeltaX"))
	w.y += objc.Send[float64](ev, sel("scrollingDeltaY"))
	if w.on && !w.goes && w.way != 0 && w.x*w.way > 10 && math.Abs(w.x) > 2*math.Abs(w.y) {
		there := v.p.state.Forward
		if w.way > 0 {
			there = v.p.state.Back
		}
		// The user may have turned it off, or have three fingers do it.
		w.goes = there && objc.Send[bool](class("NSEvent"), sel("isSwipeTrackingFromScrollEventsEnabled"))
	}
	if !w.goes {
		w.on = w.on && phase&(phaseEnded|phaseCancelled) == 0
		return false
	}
	if phase&(phaseEnded|phaseCancelled) == 0 {
		v.swiping(w.x * w.way / far)
		return true
	}
	if w.on && phase&phaseEnded != 0 && w.x*w.way >= far {
		v.travel(w.way)
	}
	w.on = false
	v.unswipe()
	return true
}

// edge is that the page can't scroll on to the side of the swipe.
func (v *view) edge() {
	if w := &v.swipe; w.on && w.way == 0 && w.x != 0 {
		w.way = math.Copysign(1, w.x)
	}
}

// travel goes back (way is over 0) or forward.
func (v *view) travel(way float64) {
	if way > 0 {
		v.p.Back()
	} else if way < 0 {
		v.p.Forward()
	}
}

// swiping shows how far a swipe is.
func (v *view) swiping(part float64) {
	const size, picture = 40, 20
	w := &v.swipe
	part = min(max(part, 0), 1)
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
