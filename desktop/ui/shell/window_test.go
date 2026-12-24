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

// Another start of the app can come before this one is ready.
func TestToFrontBeforeReady(t *testing.T) {
	h := &Host{}
	h.ToFront()
	h.Reopen()
	if h.Window() != nil {
		t.Error("a window without an app")
	}
}

func TestHelpMenuOffTheMac(t *testing.T) {
	if m := helpMenu(false, nil); m.Role != "" || m.Label != "Help" {
		t.Errorf("%+v", m)
	}
	if m := helpMenu(true, nil); m.Role != mygo.RoleHelp {
		t.Errorf("%+v", m)
	}
}
