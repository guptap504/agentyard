package main

import "testing"

// titleBarFor leaves room for the window's buttons on the side they're
// on, as far as they reach, with a bar centred on them, at the page's
// zoom; and none when there are none on the page (full screen, a system
// title bar).
func TestTitleBarFor(t *testing.T) {
	// macOS's buttons with a hidden, inset title bar: 20pt in, 19pt down.
	mac := controls{X: 20, Y: 19, W: 59, H: 14, Width: 1320, Height: 840}
	for _, c := range []struct {
		name string
		c    controls
		ok   bool
		zoom float64
		want TitleBar
	}{
		{"mac", mac, true, 1, TitleBar{Left: 79, Height: 52}},
		{"page zoomed in", mac, true, 1.25, TitleBar{Left: 63.2, Height: 41.6}},
		{"page zoomed out", mac, true, 0.8, TitleBar{Left: 98.75, Height: 65}},
		{"no zoom known", mac, true, 0, TitleBar{Left: 79, Height: 52}},
		{"full screen", controls{}, false, 1, TitleBar{}},
		{"system title bar", controls{}, false, 1.5, TitleBar{}},
		{"buttons on the right", controls{X: 1182, Y: 0, W: 138, H: 32, Width: 1320, Height: 840}, true, 1, TitleBar{Right: 138, Height: 32}},
		{"above the page", controls{X: 20, Y: -24, W: 59, H: 14, Width: 1320, Height: 840}, true, 1, TitleBar{}},
		{"left of the page", controls{X: -80, Y: 19, W: 59, H: 14, Width: 1320, Height: 840}, true, 1, TitleBar{}},
		{"no size", controls{X: 20, Y: 19, Width: 1320, Height: 840}, true, 1, TitleBar{}},
	} {
		if got := titleBarFor(c.c, c.ok, c.zoom); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// titleBarOf has nothing to measure without a window.
func TestTitleBarOfNoWindow(t *testing.T) {
	if got := titleBarOf(nil); got != (TitleBar{}) {
		t.Errorf("no window: %+v", got)
	}
}
