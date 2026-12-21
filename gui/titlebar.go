package main

import (
	"math"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// TitleBar is the room the window's own buttons take at the top of the
// page, as the window is now, in CSS pixels: macOS's close, minimise and
// zoom buttons, drawn over the page because its title bar is hidden.
// Elsewhere the window has the system's own title bar, above the page,
// so it is all zero, as it is on macOS in full screen (the buttons are in
// the menu bar's reveal then, not on the page). The page leaves this room
// in its top bar (index.css: --titlebar-*), the way Window Controls
// Overlay's env(titlebar-area-*) works in a browser.
type TitleBar struct {
	Left   float64 `json:"left"`   // from the window's left edge to the buttons' far edge
	Right  float64 `json:"right"`  // the same from the right edge, for buttons there
	Height float64 `json:"height"` // a bar this tall has the buttons in its middle
}

// controls is where the window's buttons are, in the window's points
// from the page's top left (X, Y, W, H: their union), and the page's own
// size.
type controls struct {
	X, Y, W, H    float64
	Width, Height float64
}

// titleBarFor is the room the buttons take, in CSS pixels at the page's
// zoom: on the side they're on, ending where they end, and a bar centred
// on them. None if there are none or they aren't over the page.
func titleBarFor(c controls, ok bool, zoom float64) TitleBar {
	if !ok || c.W <= 0 || c.H <= 0 || c.X >= c.Width || c.X+c.W <= 0 || c.Y >= c.Height || c.Y+c.H <= 0 {
		return TitleBar{}
	}
	if zoom <= 0 {
		zoom = 1
	}
	px := func(v float64) float64 { return math.Round(v/zoom*100) / 100 }
	t := TitleBar{Height: px(2 * (c.Y + c.H/2))}
	if c.X+c.W/2 < c.Width/2 {
		t.Left = px(c.X + c.W)
	} else {
		t.Right = px(c.Width - c.X)
	}
	return t
}

// titleBarOf is w's title bar now.
func titleBarOf(w application.Window) TitleBar {
	if w == nil {
		return TitleBar{}
	}
	c, ok := windowControls(w)
	return titleBarFor(c, ok, w.GetZoom())
}

// watchTitleBar sends the page "titlebar" whenever the window's buttons
// may have come, gone or moved: full screen in and out (on macOS from the
// start of the animation too, so the page moves with it), zoom (the
// window's, not the page's: the page asks again itself when its zoom
// changes its size) and a move to a display of another scale.
func watchTitleBar(w *application.WebviewWindow) {
	push := func(*application.WindowEvent) { w.EmitEvent("titlebar", titleBarOf(w)) }
	for _, e := range []events.WindowEventType{
		events.Common.WindowFullscreen,
		events.Common.WindowUnFullscreen,
		events.Common.WindowMaximise,
		events.Common.WindowUnMaximise,
		events.Common.WindowDPIChanged,
		events.Mac.WindowWillEnterFullScreen,
		events.Mac.WindowWillExitFullScreen,
	} {
		w.OnWindowEvent(e, push)
	}
}
