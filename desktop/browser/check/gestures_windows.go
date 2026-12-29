//go:build e2e

package main

import (
	"math"

	"github.com/egoist/mygo/ui"
)

const (
	began = iota
	changed
	ended
	cancelled
	flung

	taps  = false // Windows makes nothing of two fingers' double tap
	three = false // and keeps three to itself
)

// owed is what the steps of a pinch left: a message has whole numbers.
var owed float64

// pinching is a touchpad's pinch as Windows sends it to a window that takes no
// gestures: scrolling with Ctrl.
func pinching(p *seenPage, phase int, x, y, by float64) {
	if phase != changed {
		owed = 0
		return
	}
	owed += math.Log2(by) * 3 * 120
	d := int(math.Round(owed))
	if d%120 == 0 { // that would be a wheel's
		d++
	}
	owed -= float64(d)
	wheelAt(p, d, control, x, y)
}

func scrolling(p *seenPage, phase int, x, y, dx, dy float64) {
	scrollBy(p, [...]ui.ScrollPhase{ui.ScrollBegan, ui.ScrollMoved, ui.ScrollEnded, ui.ScrollCanceled, ui.ScrollMoved}[phase], phase == flung, x, y, dx, dy)
}

func doubleTap(*seenPage, float64, float64) {}
func threeFingers(*seenPage, float64)       {}
func allowSwipes()                          {}

func off(*seenPage) float64 { return 5 }
