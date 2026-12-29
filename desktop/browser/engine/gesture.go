//go:build darwin || windows || linux

package main

import (
	"math"
	"time"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// What watch.js says of a gesture, instead of what the page has.
const (
	taken  = 4  // the page does something of its own with the pinch
	given  = 8  // it doesn't; the lowest two bits say how the fingers go
	atEdge = 16 // nothing scrolls further to the side that was asked for
)

// pinch is one on a trackpad. As Chrome does, the page is asked first, with a
// turn of the wheel and Control: maps and drawings zoom by themselves. If it
// does nothing with that, two fingers on a touch screen that isn't there
// spread or close around the pointer, as CEF has no other way in for a pinch.
// Pages don't hear of those (watch.js).
type pinch struct {
	n    int // which one
	on   bool
	over bool // the user let go
	to   receiver
	x, y int
	rest float64 // what nobody got yet, as a logarithm
	told float64 // what the page was asked with

	span, angle float64 // between the fingers, 0 without them
	closing     bool    // they are
}

type receiver int

const (
	nobody receiver = iota
	asked
	thePage
	fingers
)

// How far apart the fingers begin: Chromium takes them for a pinch from 125
// points, and counts from where they moved 30. watch.js has the first two.
const (
	near, apart  = 150, 500
	begins       = 30
	least        = 130
	most         = 3000
	patience     = 150 * time.Millisecond // for a busy page's answer
	largest      = 3                      // Chromium's own limit
	doubled      = 2.0                    // by a double tap
	doubledSteps = 15
)

func (e *engine) pinch(p *page, k wire.Command) {
	g := &p.pinch
	if !k.On {
		if !g.on {
			return
		}
		g.over = true
	} else {
		if !g.on {
			bar := int(16 * p.zoomed) // the scroll bars, which grow too, would take a finger
			*g = pinch{n: g.n + 1, on: true, x: min(k.X, p.w-bar), y: min(k.Y, p.h-bar)}
		}
		g.over = false
		if k.Zoom > 0 {
			g.rest += math.Log(k.Zoom)
		}
	}
	e.turn(p)
}

// turn gives what there is of a pinch to whom it's for.
func (e *engine) turn(p *page) {
	g := &p.pinch
	switch g.to {
	case nobody:
		if g.told = p.ask(); g.told != 0 {
			g.to = asked
			n := g.n
			e.unanswered(p, func() bool { return p.pinch.n == n })
		}
	case thePage:
		p.ask()
	case fingers:
		p.spread()
	}
	if g.over && g.to != asked {
		p.lift()
		*g = pinch{n: g.n}
	}
}

// unanswered takes silence for an answer, if it's still about the same.
func (e *engine) unanswered(p *page, same func() bool) {
	time.AfterFunc(patience, func() {
		e.post(func() {
			if e.byID[p.id] == p && same() {
				e.answered(p, given)
			}
		})
	})
}

// answered is what the page, or its silence, says to a pinch.
func (e *engine) answered(p *page, what int) {
	if by := p.notch; by != 0 {
		p.notch = 0
		if what&given != 0 {
			e.tell(wire.Event{Ev: wire.Zoomed, Page: p.id, Count: by})
		}
		return
	}
	g := &p.pinch
	if g.to != asked {
		return
	}
	g.to = thePage
	if what&given != 0 {
		g.to, g.angle = fingers, float64(what&3)*math.Pi/4
		g.rest += g.told
	}
	e.turn(p)
}

// ask turns the wheel as Chrome does for a pinch, by whole points.
func (p *page) ask() float64 {
	by := math.Trunc(p.pinch.rest * 100)
	if by == 0 {
		return 0
	}
	p.pinch.rest -= by / 100
	at := c.Zero(c.SizeofCefMouseEvent)
	defer c.Free(at)
	c.Set(at, c.CefMouseEvent_X, int32(p.pinch.x))
	c.Set(at, c.CefMouseEvent_Y, int32(p.pinch.y))
	c.Set(at, c.CefMouseEvent_Modifiers, uint32(1<<2|1<<14)) // Control; precise
	p.wheel(at, 0, int(by), true)
	return by / 100
}

// spread moves the fingers.
func (p *page) spread() {
	g := &p.pinch
	by := math.Exp(g.rest)
	if by == 1 {
		return
	}
	g.rest = 0
	by = min(by, largest/p.zoomed) // the page would only move from there
	if by == 1 {
		return
	}
	p.zoomed = max(p.zoomed*by, 1)
	if g.span*by < least || g.span*by > most { // out of reach: take hold again
		p.lift()
		from := float64(near)
		to := from + begins
		if by < 1 { // one of them has to be on the page, however narrow
			from = min(apart, max(float64(min(p.w, p.h))-20, least+2*begins))
			to = from - begins
		}
		g.span = from
		p.touch(touchPressed)
		g.span = to
		p.touch(touchMoved)
	}
	g.span, g.closing = g.span*by, by < 1
	p.touch(touchMoved)
}

func (p *page) lift() {
	if p.pinch.span != 0 {
		p.touch(touchCancelled) // let go, they could fling or tap
		p.pinch.span = 0
	}
}

// cef_touch_event_type_t
const (
	touchPressed   = 1
	touchMoved     = 2
	touchCancelled = 3
)

func (p *page) touch(how int32) {
	g := &p.pinch
	dx, dy := math.Cos(g.angle)*g.span/2, math.Sin(g.angle)*g.span/2
	// CEF takes them one by one, so what's between them moves a little and
	// back. The left one leads outwards, and the right one inwards: at a page's
	// start, which it can't move beyond, it would drift otherwise.
	order := []int{0, 1}
	if how == touchPressed && float64(g.x)*dx+float64(g.y)*dy < (float64(p.w)*dx+float64(p.h)*dy)/2 || how == touchMoved && g.closing {
		order = []int{1, 0} // the first to press has to be on the page
	}
	for _, i := range order {
		side := float64(2*i - 1)
		ev := c.Zero(c.SizeofCefTouchEvent)
		c.Set(ev, c.CefTouchEvent_Id, int32(i))
		c.Set(ev, c.CefTouchEvent_X, float32(float64(g.x)+side*dx))
		c.Set(ev, c.CefTouchEvent_Y, float32(float64(g.y)+side*dy))
		c.Set(ev, c.CefTouchEvent_Type, how)
		c.Call(p.host, c.CefBrowserHost_SendTouchEvent, ev)
		c.Free(ev)
	}
}

// magnify is a double tap with two fingers: closer, or back.
func (e *engine) magnify(p *page, k wire.Command) {
	if p.pinch.on {
		return
	}
	to := doubled
	if p.zoomed > 1.05 {
		to = 1 / p.zoomed
	}
	k.Zoom = math.Pow(to, 1.0/doubledSteps)
	n := 0
	var step func()
	step = func() {
		if e.byID[p.id] != p {
			return
		}
		n++
		k.On = n <= doubledSteps
		e.pinch(p, k)
		if k.On {
			time.AfterFunc(16*time.Millisecond, func() { e.post(func() { now(step) }) })
		}
	}
	step()
}
