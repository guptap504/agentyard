//go:build windows || linux

package browser

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// A drag that goes beyond the page is the page's until the button is let go. Moves in a
// row are sent as one.
func TestDragBeyondThePage(t *testing.T) {
	moves := func(v *view) { v.moved(900, 10, 0) }
	out, in := func(v *view) { v.hover(false) }, func(v *view) { v.hover(true) }
	release := func(v *view) { v.pressed(ui.PointerEvent{Kind: ui.PointerRelease, X: 900}) }
	lost := func(v *view) { v.pressed(ui.PointerEvent{Kind: ui.PointerCancel}) }
	for what, x := range map[string]struct {
		held uint32
		do   []func(*view)
		want []string
	}{
		"nothing held": {0, []func(*view){moves, out}, []string{wire.Move, wire.Leave}},
		"let go there": {cefLeft, []func(*view){moves, out, moves, release}, []string{wire.Move, wire.Click, wire.Leave}},
		"back again":   {cefLeft, []func(*view){moves, out, moves, in, moves, release, out}, []string{wire.Move, wire.Click, wire.Leave}},
		"two held":     {cefLeft | cefRight, []func(*view){moves, out, release}, []string{wire.Move, wire.Click}},
		"taken":        {cefLeft, []func(*view){moves, out, lost}, []string{wire.Move, wire.Lost, wire.Leave}},
	} {
		on := &process{more: make(chan struct{}, 1)}
		v := &view{zoom: 1, buttons: x.held}
		v.p = &page{id: 1, on: on, view: v}
		for _, f := range x.do {
			f(v)
		}
		var got []string
		for _, k := range on.queue {
			got = append(got, k.Do)
		}
		if !slices.Equal(got, x.want) {
			t.Errorf("%s: %q, want %q", what, got, x.want)
		}
	}
}
