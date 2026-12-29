//go:build e2e

package main

import (
	"math"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/guptap504/agentyard/desktop/browser"
)

// wheel is a trackpad's scroll, given to the view alone.
func wheel(p *seenPage, dy int32) { do(func() { turn(p, dy) }) }

func turn(p *seenPage, dy int32) {
	cg := dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
	var make func(source uintptr, unit, count uint32, dy int32) uintptr
	var place func(ev uintptr, at point)
	purego.RegisterLibFunc(&make, cg, "CGEventCreateScrollWheelEvent")
	purego.RegisterLibFunc(&place, cg, "CGEventSetLocation")
	v := viewOf(p)
	at := objc.Send[point](v, sel("convertPoint:toView:"), point{300, 200}, id(0))
	h := objc.Send[rect](send(send(class("NSScreen"), "screens"), "firstObject"), sel("frame")).H
	e := make(0, 0, 1, dy)
	place(e, point{at.X, h - at.Y}) // it's of no window: AppKit counts from the screen's foot
	send(v, "scrollWheel:", send(class("NSEvent"), "eventWithCGEvent:", e))
}

// watched collects the pictures while f runs.
func watched(f func()) []seenAt {
	ios := dlopen("/System/Library/Frameworks/IOSurface.framework/IOSurface")
	var lock, unlock func(s uintptr, how uint32, seed uintptr) int32
	var base func(s uintptr) unsafe.Pointer
	var row, width, height func(s uintptr) uintptr
	purego.RegisterLibFunc(&lock, ios, "IOSurfaceLock")
	purego.RegisterLibFunc(&unlock, ios, "IOSurfaceUnlock")
	purego.RegisterLibFunc(&base, ios, "IOSurfaceGetBaseAddress")
	purego.RegisterLibFunc(&row, ios, "IOSurfaceGetBytesPerRow")
	purego.RegisterLibFunc(&width, ios, "IOSurfaceGetWidth")
	purego.RegisterLibFunc(&height, ios, "IOSurfaceGetHeight")
	var mu sync.Mutex
	var got []seenAt
	do(func() {
		browser.Shown = func(s uintptr, w, h int) {
			at := now()
			shownWidth = float64(w)
			lock(s, 1, 0)
			c := *(*[4]byte)(unsafe.Add(base(s), 16)) // BGRA, of the first line
			var of []byte
			if looks {
				b := unsafe.Slice((*byte)(base(s)), row(s)*height(s))
				for _, x := range columns {
					for y := height(s) / 6; y < height(s); y++ {
						of = append(of, b[y*row(s)+uintptr(float64(width(s))*x)*4+1])
					}
				}
			}
			unlock(s, 1, 0)
			n := func(b byte) int { return int(math.Round(float64(b) / 17)) }
			mu.Lock()
			got = append(got, seenAt{at, n(c[2])<<8 | n(c[1])<<4 | n(c[0]), 2 * w, h, of})
			mu.Unlock()
		}
	})
	f()
	do(func() { browser.Shown = nil })
	mu.Lock()
	defer mu.Unlock()
	return got
}

var ticks struct {
	sync.Mutex
	at   []float64 // of the clock CACurrentMediaTime reads
	each func()
	link id
}

// refreshes calls f at each of the screen's refreshes, on the main thread,
// until stop.
func refreshes(f func()) (stop func() []float64) {
	do(func() {
		ticks.at, ticks.each = nil, f
		if ticks.link == 0 {
			k, err := objc.RegisterClass("AgentyardCheckTicker", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
				{Cmd: sel("tick:"), Fn: func(_ id, _ objc.SEL, l id) {
					ticks.at = append(ticks.at, objc.Send[float64](l, sel("timestamp")))
					if ticks.each != nil {
						ticks.each()
					}
				}},
			})
			if err != nil {
				panic(err)
			}
			ticks.link = send(send(send(class("NSScreen"), "screens"), "firstObject"), "displayLinkWithTarget:selector:", send(id(k), "new"), sel("tick:"))
			send(ticks.link, "addToRunLoop:forMode:", send(class("NSRunLoop"), "mainRunLoop"), text("kCFRunLoopCommonModes"))
		}
		send(ticks.link, "setPaused:", false)
	})
	return func() (at []float64) {
		do(func() { send(ticks.link, "setPaused:", true); at = ticks.at })
		return at
	}
}

var clock func() float64

func now() float64 {
	if clock == nil {
		purego.RegisterLibFunc(&clock, dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore"), "CACurrentMediaTime")
	}
	return clock()
}

// hold has AppKit say, while held, that an edge is dragged.
func hold(held func() bool) {
	always("NSEvent", true, "pressedMouseButtons", "Q@:", func(id, objc.SEL) uint {
		if held() {
			return 1
		}
		return 0
	})
	always("NSView", false, "inLiveResize", "B@:", func(id, objc.SEL) bool { return held() })
}

func sizeOf(p *seenPage) (w, h float64) {
	r := objc.Send[rect](viewOf(p), sel("bounds"))
	return r.W, r.H
}

func frame() rect { return objc.Send[rect](id(win.NativeHandle()), sel("frame")) }

func windowWidth() float64 { return frame().W }

// grow makes the window wider and taller, its top left where it is.
func grow(w, h float64) {
	f := frame()
	f.W, f.H, f.Y = f.W+w, f.H+h, f.Y-h
	objc.Send[id](id(win.NativeHandle()), sel("setFrame:display:"), f, false)
}

// grab presses the mouse on the page, pull moves it, letGo lets go.
func grab(p *seenPage, x, y float64) {
	v := viewOf(p)
	send(v, "mouseMoved:", mouse(v, 5, x, y, 0))
	send(v, "mouseDown:", mouse(v, 1, x, y, 0))
}

func pull(p *seenPage, x, y float64) {
	v := viewOf(p)
	send(v, "mouseDragged:", mouse(v, 6, x, y, 0))
}

func letGo(p *seenPage, x, y float64) {
	v := viewOf(p)
	send(v, "mouseUp:", mouse(v, 2, x, y, 0))
}

func refreshRate() (hz int) {
	do(func() {
		hz = objc.Send[int](send(send(class("NSScreen"), "screens"), "firstObject"), sel("maximumFramesPerSecond"))
	})
	return hz
}
