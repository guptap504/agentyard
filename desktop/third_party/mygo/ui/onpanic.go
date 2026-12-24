package ui

import (
	"slices"

	"github.com/egoist/mygo/internal/caught"
	"github.com/egoist/mygo/internal/reactive"
)

// Panics that no Errored takes, for an app that wants to go on (agentyard).
//
// A handler that panics ends there, and the window goes on as if it had
// returned: the press, the drag or the key it ran for ends as it would
// have, and what it had written shows. A frame that the app's code breaks
// off (Draw, Measure, a Placer, a list's row) isn't shown; its place in the
// tree says whose it is, and the Errored around it shows its fallback.

// OnPanic has fn hear of the panics that no Errored takes, on the
// goroutine they happened on, and the app go on: those of event handlers
// and shortcuts, Context.After and Post, AfterFrame and OnFrame, menus,
// listeners of windows and the app, and what drawing and laying out runs
// (Draw, Measure, Placer, the rows of lists). fn is for noting them: it
// may be in the middle of a frame, so it changes no signal itself.
//
// One in drawing or laying out shows the fallback of the Errored around
// the element, with nothing of the frame it broke; where there's none, or
// its fallback breaks as well, it goes on after a few frames. An OnFrame
// function that panics is stopped, and an AfterFrame function that does
// three times in a row goes to its Errored, or is dropped.
//
// Without fn, or with nil, a panic goes on and ends the app, as Go has it.
// Panics of goroutines the app starts are its own, always: Catch is for
// what it does there.
func OnPanic(fn func(*PanicError)) {
	if fn == nil {
		caught.Set(nil)
		return
	}
	caught.Set(func(p caught.Panic) { fn(caughtError(p)) })
}

// Catch runs fn, and returns its panic, which OnPanic's function has heard
// of: for goroutines of the app that call into MyGo, whose locks fn doesn't
// leave held. Without such a function a panic of fn goes on.
func Catch(fn func()) *PanicError {
	if p := caught.Do(fn); p != nil {
		return caughtError(*p)
	}
	return nil
}

// caughtError is p as an Errored's fallback gets it.
func caughtError(p caught.Panic) *PanicError {
	switch v := p.Value.(type) {
	case *PanicError:
		return v // it came through another goroutine
	case *reactive.AsyncError:
		return &PanicError{Value: v.Err, Stack: p.Stack}
	}
	return &PanicError{Value: p.Value, Stack: p.Stack}
}

// maxBroken is how many frames in a row may break off with no Errored to
// take what broke them, before the panic goes on.
const maxBroken = 3

// blame is a panic of what element id runs as the window lays out or
// paints.
type blame struct {
	id  nodeID
	err error
}

// panics are what the engine keeps of the panics caught.
type panics struct {
	// running is the element whose code runs in the layout or the paint: a
	// Measure or Draw function, a Placer, a list making a row. 0 for none.
	running nodeID
	// painting0 says that a paint is under way, or was as a panic broke it
	// off: painting itself ends with it.
	painting0 bool
	// blamed are the panics of the frame's layout that a handler caught.
	blamed []blame
	// broken counts the frames in a row that broke off with no Errored to
	// take it.
	broken int
	// bounds are the Erroreds of the window, by the group of their
	// content.
	bounds map[nodeID]*reactive.Owner
}

// runs runs fn, whose panics are id's.
func (e *engine) runs(id nodeID, fn func()) {
	was := e.running
	e.running = id
	fn()
	e.running = was // left as it is by a panic
}

// layState is what the layout and the paint keep in the engine as they go
// down the tree, and put back as they come up: not when a panic takes them
// up.
type layState struct {
	arranging, windowing, running  nodeID
	wIndep, hIndep, clipped, paint bool
	clip                           Rect
	theme                          *Theme
}

func (e *engine) layState() layState {
	return layState{e.arranging, e.windowing, e.running, e.layWIndep, e.layHIndep, e.layClipped, e.painting, e.layClip, e.theme}
}

func (e *engine) setLayState(s layState) {
	e.arranging, e.windowing, e.running = s.arranging, s.windowing, s.running
	e.layWIndep, e.layHIndep, e.layClipped, e.painting, e.layClip = s.wIndep, s.hIndep, s.clipped, s.paint, s.clip
	e.theme = s.theme
}

// handleCaught is handle where the app hears of panics.
func (e *engine) handleCaught(fn func()) {
	was := e.layState()
	e.running = 0 // the handler isn't what a layout around it runs
	p := caught.Do(func() {
		defer e.ctx.enter()()
		handle(fn)
	})
	if p == nil {
		e.running = was.running
		return
	}
	if id := e.running; e.inFrame {
		if id != 0 {
			e.blamed = append(e.blamed, blame{id, caughtError(*p)})
		}
		e.setLayState(was)
	}
	e.running = was.running
	e.settle()
}

// settle runs what a panic in an effect left waiting: the effects behind it
// are others'.
func (e *engine) settle() {
	for range 100 {
		if caught.Do(func() {
			defer e.ctx.enter()()
			reactive.Batch(func() {})
		}) == nil {
			return
		}
	}
}

// guard runs fn, what the host calls the engine for, and what a panic of it
// left waiting.
func (e *engine) guard(fn func()) (ok bool) {
	if caught.Do(fn) == nil {
		return true
	}
	e.settle()
	return false
}

// frameBroke cleans up after p broke the frame off, begun with the layout's
// state was.
func (e *engine) frameBroke(p caught.Panic, was layState) {
	id := e.running
	if id == 0 && e.painting0 {
		id = e.painter.id
	}
	if id == 0 {
		id = e.arranging
	}
	e.setLayState(was)
	e.painting0, e.painter = false, Painter{}
	e.settle()
	// All of it lays out and paints again, copying nothing: what the frame
	// did is half done.
	e.theme0 = nil
	e.markAll(dirtyLayout | dirtyPaint)
	switch {
	case e.throw(id, caughtError(p)):
		e.broken = 0
	case e.broken+1 >= maxBroken:
		panic(p.Value)
	default:
		e.broken++
	}
}

// rests reports whether l is hidden and so doesn't lay out: it may be with
// what broke, by its layout.
func (l *layer) rests() bool { return l.muted && caught.On() }

// takeBlame shows the fallbacks of the Erroreds around what panicked in the
// layout, once the frame is over.
func (e *engine) takeBlame() {
	for len(e.blamed) > 0 {
		b := e.blamed[0]
		e.blamed = slices.Delete(e.blamed, 0, 1)
		e.throw(b.id, b.err)
	}
}

// throw gives err to the innermost Errored around id, from inside a layer to those around what opened it, or to the outermost
// where nothing says which. It reports whether there was one.
func (e *engine) throw(id nodeID, err error) bool {
	var to *reactive.Owner
	for id != 0 && to == nil {
		if b := e.bounds[id]; b != nil {
			if e.n(id).flags&flagHidden != 0 {
				return true // its fallback shows already
			}
			to = b
			break
		}
		up := e.n(id).parent
		if up == 0 {
			for _, l := range e.layers {
				if l.root == id && l.ghost {
					// On its way out, by its Exit, and no one's any more.
					e.dropGhost(id)
					return true
				}
				if l.root == id && e.alive(l.from, l.fromGen) {
					up = l.from
				}
			}
		}
		id = up
	}
	if to == nil {
		to = e.outermost()
	}
	if to == nil {
		return false
	}
	e.handleCaught(func() { to.Throw(err) })
	return true
}

// outermost is the Errored with the most of the window in it, of those that
// show.
func (e *engine) outermost() *reactive.Owner {
	var to *reactive.Owner
	least := -1
	for id, b := range e.bounds {
		if e.n(id).flags&flagHidden != 0 {
			continue
		}
		depth, top := 0, id
		for p := e.n(id).parent; p != 0; p = e.n(p).parent {
			depth, top = depth+1, p
		}
		if top == e.root && (least < 0 || depth < least) {
			to, least = b, depth
		}
	}
	return to
}

// bound notes b, the Errored whose content is in group id, until its scope
// goes.
func (e *engine) bound(id nodeID, b *reactive.Owner) {
	if e.bounds == nil {
		e.bounds = map[nodeID]*reactive.Owner{}
	}
	e.bounds[id] = b
	reactive.OnCleanup(func() {
		if e.bounds[id] == b {
			delete(e.bounds, id)
		}
	})
}

// strikes calls fn unless it panicked three times in a row, and gives the
// last of them to the Errored around where fn was made.
type strikes struct {
	n     int
	owner *reactive.Owner
}

// run reports whether fn may be called again.
func (s *strikes) run(fn func()) bool {
	p := caught.Do(fn)
	if p == nil {
		s.n = 0
		return true
	}
	if s.n++; s.n < 3 {
		return true
	}
	if s.owner != nil && s.owner.Bounded() {
		s.owner.Throw(caughtError(*p))
	}
	return false
}
