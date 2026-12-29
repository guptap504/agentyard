//go:build darwin || windows || linux

package browser

import "math"

// travels is two fingers that go sideways where the page has nothing to scroll
// that way: back or forward, once they let go far enough.
type travels struct {
	x, y float64
	on   bool // the fingers are down
	way  float64
	goes bool // it's one: the page doesn't get the scroll any more
}

// scroll is where the fingers of one are.
type scroll int

const (
	scrollBegan scroll = iota
	scrollOn
	scrollEnded
	scrollCancelled
	scrollFling // it runs on after them
)

// far is how many points of scrolling it takes.
const far = 100

// sideways takes a scroll that is a swipe from the page.
func (v *view) sideways(now scroll, dx, dy float64) bool {
	w := &v.swipe
	if now == scrollFling {
		return w.goes
	}
	if now == scrollBegan {
		v.unswipe()
		w.travels = travels{on: true}
	}
	over := now == scrollEnded || now == scrollCancelled
	w.x, w.y = w.x+dx, w.y+dy
	if w.on && !w.goes && w.way != 0 && w.x*w.way > 10 && math.Abs(w.x) > 2*math.Abs(w.y) {
		there := v.p.state.Forward
		if w.way > 0 {
			there = v.p.state.Back
		}
		w.goes = there && swipes()
	}
	if !w.goes {
		w.on = w.on && !over
		return false
	}
	if !over {
		v.swiping(min(max(w.x*w.way/far, 0), 1))
		return true
	}
	if w.on && now == scrollEnded && w.x*w.way >= far {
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
