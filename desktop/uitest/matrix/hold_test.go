package matrix

import (
	"os"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// TestHold opens the app in its world and keeps it until the file
// <dir>/stop is there, to look at it by hand (mygo-automation on
// <dir>/a.sock).
func TestHold(t *testing.T) {
	if os.Getenv("AGENTYARD_MATRIX_HOLD") == "" {
		t.Skip("AGENTYARD_MATRIX_HOLD isn't set")
	}
	w := newWorld(t, []string{"mate", "one"})
	w.pass.Store(true)
	w.logins(harness.DefaultName())
	w.open()
	t.Log("open: ", w.in("a.sock"))
	for {
		if os.Remove(w.in("stop")) == nil {
			return
		}
		time.Sleep(time.Second)
	}
}
