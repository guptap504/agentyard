package broker

import (
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/state"
)

// pi's hook at launch can get lost on a busy machine. Its status says it's
// up, or waits at a dialog, and a start that's late goes by that.
func TestLateStartGoesByItsStatus(t *testing.T) {
	for _, c := range []struct {
		name, status, kind string
		after              time.Duration // of the launch
		want               state.State
	}{
		{"idle all along", "idle", "", time.Second, state.Idle},
		{"at its trust question", "blocked", "question", time.Second, state.Blocked},
		{"idle once it was late", "idle", "", 30 * time.Second, state.Idle},
		{"idle after the limit", "idle", "", 5 * time.Minute, state.Idle},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, withMesh(`
projects:
  backend: { path: $ROOT/backend, harness: pi }
`))
			if err := h.b.Up("backend"); err != nil {
				t.Fatal(err)
			}
			h.advance(c.after)
			block := h.rex.Launches()[0].Block.ID
			h.rex.StatusOf(block, "pi", c.status, c.kind, "")
			h.advance(2 * time.Second)
			if st := h.state("backend"); c.after < 10*time.Second && st != state.Starting {
				t.Errorf("%s before it's late: its hook may still come", st)
			}
			h.advance(time.Minute)
			if st := h.state("backend"); st != c.want {
				t.Errorf("%s, want %s", st, c.want)
			}
		})
	}
}
