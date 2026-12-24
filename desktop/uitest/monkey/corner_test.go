package monkey

import (
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/ui/keys"
)

// A shortcut with nothing to act on says so.
func TestShortcutsSayWhyNot(t *testing.T) {
	r := rig(t, 1280, 800, nil)
	r.Settle()
	for _, act := range []keys.Action{keys.NewShell, keys.CloseWindow, keys.Find, keys.NextWindow, keys.PrevWindow, keys.WindowAt(0), keys.WindowAt(8), keys.Back} {
		r.App.CloseToast("hint")
		r.Settle()
		r.Advance(time.Second)
		before := strings.Join(r.Texts(), "|")
		r.Press(act)
		if strings.Join(r.Texts(), "|") == before {
			t.Errorf("%s says nothing at home", act)
		}
	}
}
