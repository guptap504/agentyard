package kit

import "testing"

func TestToastsLeaveADialogsButtons(t *testing.T) {
	for _, c := range []struct {
		window float32
		open   []*panel
		width  float32
		beside bool
	}{
		{1320, nil, 356, true},
		{1320, []*panel{{680, true}}, 356, true},               // 640 left of a sheet
		{1320, []*panel{{680, false}}, 288, true},              // 320 on each side
		{1000, []*panel{{680, true}}, 288, true},               // 320
		{900, []*panel{{680, true}}, 356, false},               // 220 isn't enough
		{1320, []*panel{{680, true}, {760, false}}, 248, true}, // the least of the two
	} {
		if w, ok := place(c.window, c.open); w != c.width || ok != c.beside {
			t.Errorf("%v wide, %d open: %v %v", c.window, len(c.open), w, ok)
		}
	}
}
