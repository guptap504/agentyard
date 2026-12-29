//go:build e2e

package main

import (
	"math"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/browser"
	"github.com/guptap504/agentyard/desktop/browser/com"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// wheel is a touchpad's scroll, given to the view alone.
func wheel(p *seenPage, dy int32) {
	scrollBy(p, ui.ScrollNoPhase, false, 300, 200, 0, float64(dy))
}

var (
	begun  = time.Now()
	reader struct {
		device, context com.Object
		copies          map[[2]int]com.Object
		open            map[uintptr][2]com.Object // a texture and its mutex
	}
)

func now() float64 { return time.Since(begun).Seconds() }

type mapped struct { // D3D11_MAPPED_SUBRESOURCE
	at    unsafe.Pointer
	row   uint32
	depth uint32
}

// read gives the first w by h pixels of a picture that the app shows.
func read(handle uintptr, w, h int, f func(b []byte, row int)) {
	r := &reader
	if r.device == 0 {
		var d com.Object
		make11 := syscall.NewLazyDLL("d3d11.dll").NewProc("D3D11CreateDevice")
		if hr, _, _ := make11.Call(0, 1, 0, 0x20, 0, 0, 7, uintptr(unsafe.Pointer(&d)), 0, uintptr(unsafe.Pointer(&r.context))); int32(hr) < 0 {
			panic(com.Failed("D3D11CreateDevice", hr))
		}
		r.device, _ = d.As(com.Device1)
		r.copies, r.open = map[[2]int]com.Object{}, map[uintptr][2]com.Object{}
	}
	x, ok := r.open[handle]
	if !ok {
		r.device.Call(48, handle, uintptr(unsafe.Pointer(com.Texture2D)), uintptr(unsafe.Pointer(&x[0]))) // OpenSharedResource1
		if x[0] == 0 {
			return
		}
		x[1], _ = x[0].As(com.Mutex)
		r.open[handle] = x
	}
	to := r.copies[[2]int{w, h}]
	if to == 0 {
		// D3D11_TEXTURE2D_DESC, of a copy that the CPU reads
		d := [11]uint32{uint32(w), uint32(h), 1, 1, 87, 1, 0, 3, 0, 0x20000, 0}
		r.device.Call(5, uintptr(unsafe.Pointer(&d)), 0, uintptr(unsafe.Pointer(&to)))
		r.copies[[2]int{w, h}] = to
	}
	if hr := x[1].Call(8, 0, 100); hr != 0 { // AcquireSync
		return
	}
	box := [6]uint32{0, 0, 0, uint32(w), uint32(h), 1}
	r.context.Call(46, uintptr(to), 0, 0, 0, 0, uintptr(x[0]), 0, uintptr(unsafe.Pointer(&box))) // CopySubresourceRegion
	x[1].Call(9, 0)                                                                              // ReleaseSync
	var m mapped
	if hr := r.context.Call(14, uintptr(to), 0, 1, 0, uintptr(unsafe.Pointer(&m))); int32(hr) < 0 { // Map
		return
	}
	f(unsafe.Slice((*byte)(m.at), int(m.row)*h), int(m.row))
	r.context.Call(15, uintptr(to), 0) // Unmap
}

// forget lets go of the pictures, whose handles may be of others later.
func forget() {
	for _, x := range reader.open {
		x[0].Release()
		x[1].Release()
	}
	for _, x := range reader.copies {
		x.Release()
	}
	clear(reader.open)
	clear(reader.copies)
}

// watched collects the pictures while f runs.
func watched(f func()) []seenAt {
	var mu sync.Mutex
	var got []seenAt
	do(func() {
		browser.Shown = func(handle uintptr, f wire.Frame) {
			at := now()
			shownWidth = float64(f.W)
			w, h := 8, 1
			if looks {
				w, h = int(float32(f.W)*f.Scale), int(float32(f.H)*f.Scale)
			}
			read(handle, w, h, func(b []byte, row int) {
				var of []byte
				if looks {
					for _, x := range columns {
						for y := h / 6; y < h; y++ {
							of = append(of, b[y*row+int(float64(w)*x)*4+1])
						}
					}
				}
				n := func(b byte) int { return int(math.Round(float64(b) / 17)) }
				mu.Lock()
				got = append(got, seenAt{at, n(b[18])<<8 | n(b[17])<<4 | n(b[16]), 2 * int(f.W), int(f.H), of})
				mu.Unlock()
			})
		}
	})
	f()
	do(func() { browser.Shown = nil; forget() })
	mu.Lock()
	defer mu.Unlock()
	return got
}

// refreshes calls f at each of the screen's refreshes, on the main thread,
// until stop.
func refreshes(f func()) (stop func() []float64) {
	var over atomic.Bool
	var at []float64
	done := make(chan struct{})
	go func() {
		defer close(done)
		screen := com.ScreenOf(com.MonitorOf(main32()))
		defer screen.Release()
		for !over.Load() {
			com.WaitForRefresh(screen)
			at = append(at, now())
			do(f)
		}
	}()
	return func() []float64 { over.Store(true); <-done; return at }
}

// grab presses the mouse on the page, pull moves it, letGo lets go.
func grab(p *seenPage, x, y float64)  { tell(content(), leftDown, holdLeft, at(p, x, y)) }
func pull(p *seenPage, x, y float64)  { tell(content(), mouseMove, holdLeft, at(p, x, y)) }
func letGo(p *seenPage, x, y float64) { tell(content(), leftUp, 0, at(p, x, y)) }

func turn(p *seenPage, dy int32) { wheel(p, dy) }

func refreshRate() int {
	screen := com.ScreenOf(com.MonitorOf(main32()))
	defer screen.Release()
	return com.Refreshes(screen)
}

// hold is that, while held, an edge is dragged.
func hold(held func() bool) { browser.Hold(held) }

func sizeOf(p *seenPage) (w, h float64) { return viewOf(p).Size() }

// dots are the pixels in a point.
func dots() float64 {
	n, _, _ := dpiForWindow.Call(main32())
	return float64(n) / 96
}

func windowWidth() float64 {
	var r bounds
	getClientRect.Call(main32(), uintptr(unsafe.Pointer(&r)))
	return float64(r.right) / dots()
}

// grow makes the window wider and taller, its top left where it is.
func grow(w, h float64) {
	var r bounds
	getWindowRect.Call(main32(), uintptr(unsafe.Pointer(&r)))
	const still, noOrder, noFocus = 2, 4, 0x10
	setWindowPos.Call(main32(), 0, 0, 0, uintptr(float64(r.right-r.left)+math.Round(w*dots())), uintptr(float64(r.bottom-r.top)+math.Round(h*dots())), still|noOrder|noFocus)
}
