//go:build e2e

package main

import "github.com/egoist/mygo/ui"

const (
	began = iota
	changed
	ended
	cancelled
	flung

	taps  = false // GTK makes nothing of two fingers' double tap
	three = false // desktops keep three to themselves
)

func pinching(p *seenPage, phase int, x, y, by float64) {
	if phase == changed {
		do(func() { viewOf(p).Pinch(x, y, by) })
	}
}

func scrolling(p *seenPage, phase int, x, y, dx, dy float64) {
	scrollBy(p, [...]ui.ScrollPhase{ui.ScrollBegan, ui.ScrollMoved, ui.ScrollEnded, ui.ScrollCanceled, ui.ScrollMoved}[phase], phase == flung, x, y, dx, dy)
}

func doubleTap(*seenPage, float64, float64) {}
func threeFingers(*seenPage, float64)       {}
func allowSwipes()                          {}

// off is how far a slow pinch by the page's edge may be from the pointer. On a
// screen without a scale Chromium moves a zoomed page by whole points, and
// loses the rest of each.
func off(p *seenPage) float64 {
	if viewOf(p).Dots() == 1 {
		return 16
	}
	return 5
}
