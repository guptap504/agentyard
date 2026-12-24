package shell

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestFirstSizeFitsTheScreen(t *testing.T) {
	for _, c := range []struct{ area, want [2]int }{
		{[2]int{1920, 1032}, [2]int{1320, 840}},
		{[2]int{1536, 816}, [2]int{1320, 816}}, // 1920x1080 at 125%
		{[2]int{1280, 672}, [2]int{1280, 672}}, // and at 150%
		{[2]int{0, 0}, [2]int{1320, 840}},      // no screen to ask
	} {
		w, h := firstSize(mygo.Rectangle{Width: c.area[0], Height: c.area[1]})
		if got := [2]int{w, h}; got != c.want {
			t.Errorf("on %v: %v, want %v", c.area, got, c.want)
		}
	}
}
