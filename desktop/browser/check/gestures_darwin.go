//go:build e2e

package main

import (
	"sync"

	"github.com/ebitengine/purego/objc"
)

// gesture is what the view asks of an event of the trackpad's, which AppKit
// has no way to make.
type gesture struct {
	at       point // in the window
	phase    uint
	momentum uint
	dx, dy   float64
	by       float64
}

// number comes back as a float64 does, which purego has no way for.
type number struct{ V float64 }

var (
	current gesture // on the main thread
	fake    = sync.OnceValue(func() id {
		k, err := objc.RegisterClass("AgentyardCheckGesture", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: sel("locationInWindow"), Fn: func(id, objc.SEL) point { return current.at }},
			{Cmd: sel("phase"), Fn: func(id, objc.SEL) uint { return current.phase }},
			{Cmd: sel("momentumPhase"), Fn: func(id, objc.SEL) uint { return current.momentum }},
			{Cmd: sel("modifierFlags"), Fn: func(id, objc.SEL) uint64 { return 0 }},
			{Cmd: sel("magnification"), Fn: func(id, objc.SEL) number { return number{current.by} }},
			{Cmd: sel("scrollingDeltaX"), Fn: func(id, objc.SEL) number { return number{current.dx} }},
			{Cmd: sel("scrollingDeltaY"), Fn: func(id, objc.SEL) number { return number{current.dy} }},
			{Cmd: sel("deltaX"), Fn: func(id, objc.SEL) number { return number{current.dx} }},
			{Cmd: sel("hasPreciseScrollingDeltas"), Fn: func(id, objc.SEL) bool { return true }},
		})
		if err != nil {
			panic(err)
		}
		return send(send(id(k), "alloc"), "init")
	})
)

const (
	began     = 1
	changed   = 4
	ended     = 8
	cancelled = 16
	flung     = 32 // ours
)

func (g gesture) give(p *seenPage, how string, x, y float64) {
	do(func() {
		g.at = objc.Send[point](viewOf(p), sel("convertPoint:toView:"), point{x, y}, id(0))
		current = g
		send(viewOf(p), how, fake())
	})
}

const (
	taps  = true // a trackpad's double tap zooms
	three = true // three fingers go back and forward
)

func pinching(p *seenPage, phase int, x, y, by float64) {
	gesture{phase: uint(phase), by: by - 1}.give(p, "magnifyWithEvent:", x, y)
}

// scrolling is two fingers, or with phase flung what follows them.
func scrolling(p *seenPage, phase int, x, y, dx, dy float64) {
	g := gesture{phase: uint(phase), dx: dx, dy: dy}
	if phase == flung {
		g.phase, g.momentum = 0, changed
	}
	g.give(p, "scrollWheel:", x, y)
}

func doubleTap(p *seenPage, x, y float64)  { gesture{}.give(p, "smartMagnifyWithEvent:", x, y) }
func threeFingers(p *seenPage, dx float64) { gesture{dx: dx}.give(p, "swipeWithEvent:", 200, 400) }

func allowSwipes() {
	always("NSEvent", true, "isSwipeTrackingFromScrollEventsEnabled", "B@:", func(id, objc.SEL) bool { return true })
}

func off(*seenPage) float64 { return 5 }
