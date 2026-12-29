//go:build e2e && (darwin || windows || linux)

package main

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"
)

// pinch takes the page from as large as it is to by times that.
func pinch(p *seenPage, x, y, by float64, steps int) {
	pinching(p, began, x, y, 1)
	for range steps {
		time.Sleep(12 * time.Millisecond)
		pinching(p, changed, x, y, math.Pow(by, 1/float64(steps)))
	}
	pinching(p, ended, x, y, 1)
}

// swipe scrolls sideways by dx, with some of what fingers do up and down.
func swipe(p *seenPage, y, dx float64, end int) {
	const steps = 20
	scrolling(p, began, 200, y, dx/steps, 0)
	for i := range steps {
		time.Sleep(12 * time.Millisecond)
		scrolling(p, changed, 200, y, dx/steps, float64(i%3-1))
	}
	scrolling(p, end, 200, y, 0, 0)
	if end == ended {
		for range 5 {
			time.Sleep(12 * time.Millisecond)
			scrolling(p, flung, 200, y, dx/steps/2, 0)
		}
	}
	time.Sleep(200 * time.Millisecond)
}

// slack is how many points a pinch may be off.
var slack = 5.0

func gestures(u func(string) string, _, dir string) {
	do(allowSwipes)
	p := open(u("/pinch"))
	do(func() { slack = off(p) })
	defer func() { do(p.Close) }()
	p.title("a page to pinch", "1.00 0 0")
	// at is the page's scale, and what of it is at the pointer.
	at := func(x, y, scale, px, py float64) func() bool {
		return func() bool {
			var s, l, t float64
			title := p.at().Title
			n, _ := fmt.Sscan(title, &s, &l, &t)
			return n == 3 && len(strings.Fields(title)) == 3 && math.Abs(s/scale-1) < .03 && math.Abs(l+x/s-px) < slack && math.Abs(t+y/s-py) < slack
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
	if taps {
		doubleTap(p, 6, 6)
		settled("a double tap goes back", at(0, 0, 1, 0, 0))
		doubleTap(p, 500, 300)
	} else {
		pinch(p, 6, 6, .2, 25)
		time.Sleep(300 * time.Millisecond)
		pinch(p, 500, 300, 2, 25)
	}
	settled("and closer", at(500, 300, 2, 500, 300))
	pinching(p, began, 300, 200, 1) // only touched
	pinching(p, cancelled, 300, 200, 1)
	settled("a touch does nothing", at(500, 300, 2, 500, 300))

	do(func() { p.Load(u("/map")) })
	p.title("a map", "map")
	pinch(p, 300, 200, 2, 25)
	check("a page that zooms by itself does", func() bool {
		var by, scale int
		n, _ := fmt.Sscanf(p.at().Title, "map %d %d", &by, &scale)
		return n == 2 && by >= -70 && by <= -60 && scale == 1 // 100 ln 2, in whole pixels each time
	}, title)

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

	scrolling(p, began, 200, 400, 10, 0)
	for range 12 {
		time.Sleep(16 * time.Millisecond)
		scrolling(p, changed, 200, 400, 10, 0)
	}
	picture(win, filepath.Join(dir, "swipe.png"))
	scrolling(p, ended, 200, 400, 0, 0)
	p.title("a swipe goes back", "one")
	time.Sleep(500 * time.Millisecond) // until it's painted
	swipe(p, 400, -200, ended)
	onSides("and forward")
	swipe(p, 40, 200, ended)
	p.title("on a row at its start too", "one")
	if three {
		threeFingers(p, -1)
		onSides("three fingers go forward")
		threeFingers(p, 1)
		p.title("and back", "one")
	}
	do(func() { p.Load(u("/frame")) })
	p.title("load a page with a frame", "frame")
	time.Sleep(time.Second)
	swipe(p, 100, 200, ended)
	p.title("a swipe over a frame", "one")
}
