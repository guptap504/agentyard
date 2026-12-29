//go:build e2e

package browser

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Press is a button of the mouse, down or up.
func (d Driven) Press(x, y float64, button int, down bool, mods ui.Modifiers) {
	kind := ui.PointerRelease
	if down {
		kind = ui.PointerPress
	}
	d.v.pressed(ui.PointerEvent{Kind: kind, X: float32(x / d.v.zoom), Y: float32(y / d.v.zoom), Button: button, Clicks: 1, Mods: mods})
}

// Pull moves the mouse with a button down.
func (d Driven) Pull(x, y float64) {
	d.v.pressed(ui.PointerEvent{Kind: ui.PointerMove, X: float32(x / d.v.zoom), Y: float32(y / d.v.zoom)})
}

// Key is a key pressed and let go of, with what it types, as GTK tells of it.
func (d Driven) Key(ev ui.KeyEvent, types string) {
	d.v.KeyComes(ev, true)
	if types != "" {
		d.v.InsertText(types, false, 0, 0)
	} else {
		d.v.keyDown(ev)
	}
	d.v.KeyComes(ev, false)
}

func (d Driven) Pinch(x, y, by float64) {
	d.v.pinched(ui.Pinch{X: float32(x / d.v.zoom), Y: float32(y / d.v.zoom), Scale: float32(by)})
}

// Active has the page take the keys though the window hasn't them.
func (d Driven) Active() {
	d.v.focused = true
	d.v.keys(true)
}

// Drop is files dragged over the page and dropped there.
func (d Driven) Drop(x, y float64, files ...string) {
	at := ui.Point{X: d.v.box.X + float32(x/d.v.zoom), Y: d.v.box.Y + float32(y/d.v.zoom)}
	d.v.dragged(at)
	d.v.dragged(at)
	d.v.dropped(files)
}

func RefreshRate(w *mygo.Window) (hz int) {
	w.Update(func() { hz = int(ui.Current().RefreshRate() + .5) })
	return hz
}
