package matrix

import (
	"os"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// TestHold opens the app in its world and keeps it until the file
// <dir>/stop is there, to look at it by hand (mygo-automation on
// <dir>/a.sock), or for the monkey (uitest/monkey's TestReal), which wants
// AGENTYARD_MATRIX_HOLD=agents: two that run (one: a single one).
func TestHold(t *testing.T) {
	if os.Getenv("AGENTYARD_MATRIX_HOLD") == "" {
		t.Skip("AGENTYARD_MATRIX_HOLD isn't set")
	}
	w := newWorld(t, []string{"mate", "one"})
	_ = os.Remove(w.in("held")) // there once it can be driven
	w.pass.Store(true)
	w.logins(harness.DefaultName())
	w.open()
	if n := map[string]int{"agents": 2, "one": 1}[os.Getenv("AGENTYARD_MATRIX_HOLD")]; n > 0 {
		for _, n := range []string{"mate", "one"}[:n] {
			if err := w.start(cell{Name: n, Harness: harness.DefaultName(), Isolation: "none", Login: "api_key"}); err != nil {
				w.picture(n)
				t.Fatal(err)
			}
		}
	}
	w.put(w.in("held"), "")
	t.Log("open: ", w.in("a.sock"))
	for {
		if os.Remove(w.in("stop")) == nil {
			return
		}
		time.Sleep(time.Second)
	}
}
