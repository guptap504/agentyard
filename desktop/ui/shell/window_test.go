package shell

import (
	"testing"

	"github.com/egoist/mygo"
)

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
