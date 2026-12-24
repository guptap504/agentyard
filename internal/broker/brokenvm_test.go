package broker

import (
	"errors"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/state"
)

// A smolvm that's broken, or hangs, keeps no daemon from starting: agents
// that run are followed on, whatever it can't say, and those that don't
// start once it's mended.
func TestStartWithABrokenVM(t *testing.T) {
	was := machineTimeout
	machineTimeout = 100 * time.Millisecond
	defer func() { machineTimeout = was }()
	h := newHarness(t, withStore())
	h.up("backend")
	h.advance(3 * time.Second)
	for name, broken := range map[string]error{"broken": errors.New("cannot open database: corrupt"), "hangs": nil} {
		h.vm.Break(broken)
		h.restartBroker()
		if n := h.vm.Mend(); n > 1 {
			t.Errorf("%s: asked %d times", name, n)
		}
		if st := h.state("backend"); st == state.Stopped || st == state.Error {
			t.Errorf("%s: backend, which runs, is %s", name, st)
		}
		if st := h.state("frontend"); st != state.Stopped {
			t.Errorf("%s: frontend is %s", name, st)
		}
		h.b.mu.Lock()
		adopted := h.b.agents["backend"].block.ID != ""
		h.b.mu.Unlock()
		if !adopted {
			t.Errorf("%s: backend's window isn't followed", name)
		}
	}
	h.up("frontend")
}
