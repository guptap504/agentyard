//go:build e2e

package browser

import "github.com/egoist/mygo/transfer"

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
