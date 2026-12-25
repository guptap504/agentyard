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
// AGENTYARD_MATRIX_HOLD=agents: two that run (one: a single one),
// in a world where every terminal only echoes (echo_test.go) and, on Linux,
// nothing can write outside <dir>.
func TestHold(t *testing.T) {
	if os.Getenv("AGENTYARD_MATRIX_HOLD") == "" {
		t.Skip("AGENTYARD_MATRIX_HOLD isn't set")
	}
	w := newWorld(t, []string{"mate", "one"})
	_ = os.Remove(w.in("held"))    // there once it can be driven
	w.pass.Store(forMonkey() == 0) // it needs no program but the stand-in, and gets no other
	w.logins(harness.DefaultName())
	w.open()
	held := ""
	if n := forMonkey(); n > 0 {
		agents := []string{"mate", "one"}[:n]
		for _, n := range agents {
			if err := w.start(cell{Name: n, Harness: harness.DefaultName(), Isolation: "none", Login: "api_key"}); err != nil {
				w.picture(n)
				t.Fatal(err)
			}
		}
		if err := w.proven(agents...); err != nil {
			t.Fatal("the monkey isn't let in: ", err)
		}
		held = heldText
	}
	w.put(w.in("held"), held)
	defer os.Remove(w.in("held"))
	t.Log("open: ", w.in("a.sock"))
	since := map[int]time.Time{}
	for n := 1; ; n++ {
		if os.Remove(w.in("stop")) == nil {
			return
		}
		if forMonkey() > 0 && n%3 == 0 {
			now := map[int]time.Time{}
			bad, _, _ := w.notEchoing(w.agents()...)
			for pid, what := range bad {
				now[pid] = since[pid]
				if now[pid].IsZero() { // a shell is one for a moment, before its start file
					now[pid] = time.Now()
				} else if time.Since(now[pid]) > 5*time.Second {
					t.Fatalf("this runs in a window, where only the stand-in may: %s", what)
				}
			}
			since = now
		}
		time.Sleep(time.Second)
	}
}
