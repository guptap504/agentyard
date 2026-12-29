//go:build darwin || windows || linux

package browser

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// room is the size that a page has, and when it takes that of its place in the
// window. It's part of a view.
type room struct {
	p     *page // nil once closed
	w, h  int
	scale float64
	shown bool // it paints: it's seen, or awake
	awake bool // it paints though nobody sees it (page.Awake)
	seen  bool
	hz    int // pictures a second, as the engine knows

	again   func()    // looks at its place again
	resized time.Time // when that last changed
	hold    time.Time // it's sliding until then
	settled *time.Timer
	fitting time.Time // it got a size then that no picture has yet
	late    int       // sizes in a row that an edge that's dragged waited for in vain
	waits   bool      // it does now
}

func newRoom(p *page) room { return room{p: p, w: 1000, h: 700, scale: 2} }

// fit gives the page the size of its place, unless it's to come later.
func (r *room) fit(w, h int, scale float64) {
	if w <= 0 || h <= 0 || scale == r.scale && (w == r.w && h == r.h || !r.fits()) {
		return
	}
	r.w, r.h, r.scale = w, h, scale
	r.fitting = time.Now()
	r.p.send(r.p.shape(wire.Size))
	r.together()
}

// fitted reports whether f is the first picture in the size it was given last.
func (r *room) fitted(f wire.Frame) bool {
	if int(f.W) != r.w || int(f.H) != r.h || r.fitting.IsZero() {
		return false
	}
	r.fitting, r.resized = time.Time{}, time.Now()
	return true
}

// A page that's laid out anew at every step of a slide stutters, and is late
// for most of them. It's laid out for the first and the last.
const (
	slides = 250 * time.Millisecond // and a little more than the sidebar's
	quiet  = 60 * time.Millisecond  // without a step: it's over
)

// fits reports whether the page takes its room's new size now. If not, it
// does when that no longer changes. Someone who drags an edge sees it follow.
func (r *room) fits() bool {
	now := time.Now()
	first := now.Sub(r.resized) > slides && now.After(r.hold)
	r.resized = now
	if first {
		r.late = 0
	}
	if !r.shown || first || dragged() && (r.late < tooLate || now.Sub(r.fitting) > slides) { // to a slow page one at a time: more would only wait in line
		return true
	}
	r.settle()
	return false
}

// together has the edge that's dragged wait for the page's picture in the new
// size, so that both change at the same refresh, as Chrome's do.
func (r *room) together() {
	if !r.shown || r.late >= tooLate || !dragged() {
		return
	}
	r.waits = true
	if r.p.on.await(patience, func() bool { return r.p == nil || r.fitting.IsZero() }) {
		r.late = 0
	} else {
		r.late++
	}
	r.waits = false
}

// patience is how long an edge waits. A page that takes longer tooLate times
// in a row follows the edge instead.
const (
	patience = 60 * time.Millisecond
	tooLate  = 3
)

// settle looks at the size again once it's still.
func (r *room) settle() {
	if r.settled != nil {
		r.settled.Stop()
	}
	r.settled = time.AfterFunc(max(quiet, time.Until(r.hold)), func() {
		mygo.RunOnMain(func() {
			r.resized, r.hold = time.Time{}, time.Time{}
			r.again()
		})
	})
}

// slide is before the room gets wider by so much, or narrower. A wider page
// is laid out for all of it at once, and the slide uncovers it.
func (r *room) slide(by int) {
	if !r.seen {
		return
	}
	r.hold = time.Now().Add(slides)
	if by > 0 {
		r.w += by
		r.p.send(r.p.shape(wire.Size))
	}
	r.settle()
}

// unseen is how many pictures a second a page gets that nobody sees, for an
// agent that uses it.
const unseen = 15

// pace is so many pictures a second from now on, and for a page that's seen,
// that the screen refreshes now.
func (r *room) pace(hz int) {
	r.hz = hz
	k := command(wire.Tick, 0)
	k.Hz = hz
	r.p.send(k)
}
