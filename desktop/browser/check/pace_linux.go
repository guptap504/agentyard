//go:build e2e

package main

import (
	"image"
	"math"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/browser"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// wheel is a touchpad's scroll, given to the view alone.
func wheel(p *seenPage, dy int32) {
	scrollBy(p, ui.ScrollNoPhase, false, 300, 200, 0, float64(dy))
}

var begun = time.Now()

func now() float64 { return time.Since(begun).Seconds() }

// watched collects the pictures while f runs.
func watched(f func()) []seenAt {
	var mu sync.Mutex
	var got []seenAt
	do(func() {
		browser.Shown = func(m *image.RGBA, f wire.Frame) {
			at := now()
			shownWidth = float64(f.W)
			w, h := int(float32(f.W)*f.Scale), int(float32(f.H)*f.Scale)
			var of []byte
			if looks {
				for _, x := range columns {
					for y := h / 6; y < h; y++ {
						of = append(of, m.Pix[y*m.Stride+int(float64(w)*x)*4+1])
					}
				}
			}
			n := func(b byte) int { return int(math.Round(float64(b) / 17)) }
			mu.Lock()
			got = append(got, seenAt{at, n(m.Pix[16])<<8 | n(m.Pix[17])<<4 | n(m.Pix[18]), 2 * int(f.W), int(f.H), of})
			mu.Unlock()
		}
	})
	f()
	do(func() { browser.Shown = nil })
	mu.Lock()
	defer mu.Unlock()
	return got
}

// refreshes calls f at each of the screen's refreshes, on the main thread,
// until stop.
func refreshes(f func()) (stop func() []float64) {
	over := false
	var at []float64
	win.Update(func() {
		ui.OnFrame(func(ui.Frame) bool {
			if over {
				return false
			}
			at = append(at, now())
			f()
			return true
		})
	})
	return func() (all []float64) {
		do(func() { over = true; all = at })
		return all
	}
}

// grab presses the mouse on the page, pull moves it, letGo lets go.
func grab(p *seenPage, x, y float64)  { viewOf(p).Press(x, y, 0, true, 0) }
func pull(p *seenPage, x, y float64)  { viewOf(p).Pull(x, y) }
func letGo(p *seenPage, x, y float64) { viewOf(p).Press(x, y, 0, false, 0) }

func turn(p *seenPage, dy int32) { wheel(p, dy) }

func refreshRate() (hz int) {
	do(func() { hz = browser.RefreshRate(win) })
	if hz == 0 {
		hz = 60
	}
	return hz
}

// hold is that, while held, an edge is dragged.
func hold(held func() bool) { browser.Hold(held) }

func sizeOf(p *seenPage) (w, h float64) { return viewOf(p).Size() }

func windowWidth() float64 { w, _ := win.ContentSize(); return float64(w) }

// grow makes the window wider and taller.
func grow(w, h float64) {
	x, y := win.ContentSize()
	win.SetContentSize(x+int(math.Round(w)), y+int(math.Round(h)))
}
