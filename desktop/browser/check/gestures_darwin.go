//go:build e2e

package main

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"time"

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
)

func (g gesture) give(p *seenPage, how string, x, y float64) {
	do(func() {
		g.at = objc.Send[point](viewOf(p), sel("convertPoint:toView:"), point{x, y}, id(0))
		current = g
		send(viewOf(p), how, fake())
	})
}

// pinch takes the page from as large as it is to by times that.
func pinch(p *seenPage, x, y, by float64, steps int) {
	gesture{phase: began}.give(p, "magnifyWithEvent:", x, y)
	for range steps {
		time.Sleep(12 * time.Millisecond)
		gesture{phase: changed, by: math.Pow(by, 1/float64(steps)) - 1}.give(p, "magnifyWithEvent:", x, y)
	}
	gesture{phase: ended}.give(p, "magnifyWithEvent:", x, y)
}

// swipe scrolls sideways by dx, with some of what fingers do up and down.
func swipe(p *seenPage, y, dx float64, end uint) {
	const steps = 20
	gesture{phase: began, dx: dx / steps}.give(p, "scrollWheel:", 200, y)
	for i := range steps {
		time.Sleep(12 * time.Millisecond)
		gesture{phase: changed, dx: dx / steps, dy: float64(i%3 - 1)}.give(p, "scrollWheel:", 200, y)
	}
	gesture{phase: end}.give(p, "scrollWheel:", 200, y)
	if end == ended {
		for range 5 {
			time.Sleep(12 * time.Millisecond)
			gesture{momentum: changed, dx: dx / steps / 2}.give(p, "scrollWheel:", 200, y)
		}
		gesture{momentum: ended}.give(p, "scrollWheel:", 200, y)
	}
	time.Sleep(200 * time.Millisecond)
}

func gestures(u func(string) string, _, dir string) {
	do(func() {
		always("NSEvent", true, "isSwipeTrackingFromScrollEventsEnabled", "B@:", func(id, objc.SEL) bool { return true })
	})
	p := open(u("/pinch"))
	defer func() { do(p.Close) }()
	p.title("a page to pinch", "1.00 0 0")
	// at is the page's scale, and what of it is at the pointer.
	at := func(x, y, scale, px, py float64) func() bool {
		return func() bool {
			var s, l, t float64
			title := p.at().Title
			n, _ := fmt.Sscan(title, &s, &l, &t)
			return n == 3 && len(strings.Fields(title)) == 3 && math.Abs(s/scale-1) < .03 && math.Abs(l+x/s-px) < 5 && math.Abs(t+y/s-py) < 5
		}
	}
	title := func() string { return p.at().Title }
	settled := func(name string, ok func() bool) {
		check(name, ok, title)
		time.Sleep(300 * time.Millisecond)
		check(name+", and it stays", ok, title)
	}
	pinch(p, 400, 300, 2, 25)
	settled("a pinch zooms where the pointer is, and the page hears of no fingers", at(400, 300, 2, 400, 300))
	pinch(p, 100, 400, 1.4, 25)
	settled("another goes on from there", at(100, 400, 2.8, 250, 350))
	pinch(p, 100, 400, .2, 40)
	settled("and back out, no further than the page", at(0, 0, 1, 0, 0))
	pinch(p, 300, 200, 2, 25)
	settled("where fingers may only scroll", at(300, 200, 2, 300, 200))
	pinch(p, 300, 200, .3, 2)
	settled("a quick one", at(0, 0, 1, 0, 0))
	pinch(p, 6, 6, 2.5, 25)
	settled("in the corner", at(6, 6, 2.5, 6, 6))
	pinch(p, 6, 6, 20, 60)
	settled("as far as it goes", at(6, 6, 3, 6, 6))
	pinch(p, 795, 605, .2, 40)
	settled("back out from the other corner", at(0, 0, 1, 0, 0))
	pinch(p, 6, 6, 2, 25)
	gesture{}.give(p, "smartMagnifyWithEvent:", 6, 6)
	settled("a double tap goes back", at(0, 0, 1, 0, 0))
	gesture{}.give(p, "smartMagnifyWithEvent:", 500, 300)
	settled("and closer", at(500, 300, 2, 500, 300))
	gesture{phase: began}.give(p, "magnifyWithEvent:", 300, 200) // only touched
	gesture{phase: cancelled}.give(p, "magnifyWithEvent:", 300, 200)
	settled("a touch does nothing", at(500, 300, 2, 500, 300))

	do(func() { p.Load(u("/map")) })
	p.title("a map", "map")
	pinch(p, 300, 200, 2, 25)
	p.title("a page that zooms by itself does", "map -69 1")

	do(func() { p.Load(u("/one")) })
	p.title("load", "one")
	do(func() { p.Load(u("/sides")) })
	p.title("load a page with rows", "sides")
	onSides := func(name string) {
		check(name, func() bool { return strings.HasSuffix(p.at().URL, "/sides") && !p.at().Loading }, func() string { return p.at().URL })
		time.Sleep(200 * time.Millisecond)
	}
	stays := func(name, title string) {
		time.Sleep(300 * time.Millisecond)
		check(name, func() bool { return p.at().Title == title && !p.at().Loading }, func() string { return p.at().Title })
	}
	swipe(p, 40, -200, ended)
	stays("a row scrolls", "sides 235")
	swipe(p, 40, 100, ended)
	time.Sleep(200 * time.Millisecond)
	check("and back, not the page", func() bool { return strings.HasPrefix(p.at().Title, "sides ") && p.at().Title != "sides 0" }, title)
	swipe(p, 40, 400, ended)
	stays("to its start, not further at once", "sides 0")
	swipe(p, 140, 200, ended)
	stays("one that keeps its scroll", "sides 0")
	swipe(p, 240, 200, ended)
	stays("one that a script scrolls", "sides 0")
	swipe(p, 400, 60, ended)
	stays("a short swipe", "sides 0")
	swipe(p, 400, 200, cancelled)
	stays("one that's called off", "sides 0")
	swipe(p, 400, -200, ended)
	stays("there's no page further on", "sides 0")

	gesture{phase: began, dx: 10}.give(p, "scrollWheel:", 200, 400)
	for range 12 {
		time.Sleep(16 * time.Millisecond)
		gesture{phase: changed, dx: 10}.give(p, "scrollWheel:", 200, 400)
	}
	picture(win, filepath.Join(dir, "swipe.png"))
	gesture{phase: ended}.give(p, "scrollWheel:", 200, 400)
	p.title("a swipe goes back", "one")
	swipe(p, 400, -200, ended)
	onSides("and forward")
	swipe(p, 40, 200, ended)
	p.title("on a row at its start too", "one")
	gesture{dx: -1}.give(p, "swipeWithEvent:", 200, 400)
	onSides("three fingers go forward")
	gesture{dx: 1}.give(p, "swipeWithEvent:", 200, 400)
	p.title("and back", "one")
	do(func() { p.Load(u("/frame")) })
	p.title("load a page with a frame", "frame")
	time.Sleep(time.Second)
	swipe(p, 100, 200, ended)
	p.title("a swipe over a frame", "one")
}
