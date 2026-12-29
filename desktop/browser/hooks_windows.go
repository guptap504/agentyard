//go:build e2e

package browser

import (
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// What browser/check needs of a page's view, and can't do from the outside:
// Windows has no way to make a touchpad's gestures or an input method's text for
// one window alone.

// A Driven is a page's view.
type Driven struct{ v *view }

func ViewOf(p interface{ Close() }) Driven { return Driven{p.(*page).view} }

func (d Driven) Scroll(ev ui.ScrollEvent) { d.v.wheel(ev) }
func (d Driven) Hover(x, y float64)       { d.v.moved(float32(x/d.v.zoom), float32(y/d.v.zoom), 0) }
func (d Driven) Text() ui.TextClient      { return d.v }

// Size is the page's room in its points, At where a point of it is in the
// window, in pixels.
func (d Driven) Size() (w, h float64) {
	return float64(d.v.box.W) * d.v.zoom, float64(d.v.box.H) * d.v.zoom
}

func (d Driven) At(x, y float64) (px, py int) {
	k := d.v.dots
	return int((float64(d.v.box.X)*d.v.zoom + x) * k), int((float64(d.v.box.Y)*d.v.zoom + y) * k)
}

// Drop is files dragged over the page and dropped there.
func (d Driven) Drop(x, y float64, files ...string) {
	underPointer = func(v *view) { v.last = point{x, y} }
	data, _ := transfer.FileData(files...)
	d.v.dragged(transfer.Offer{}, true)
	d.v.dragged(transfer.Offer{}, false)
	d.v.dropped(transfer.Drop{Data: data})
}

// WheelLines is the user's setting.
func WheelLines() float64 { return wheelLines() }

func (d Driven) Dots() float64 { return d.v.dots }

// Rescale has the page think that the screen has another scale.
func (d Driven) Rescale(to float64) {
	scaleOf = func(*ui.Context) float64 { return to }
	d.v.el.Repaint()
}

// Hold has held say whether an edge is dragged, not the mouse.
func Hold(held func() bool) { dragged = held }
