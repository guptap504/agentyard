package broker

import (
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

// An agent at work from which nothing comes for a long time is marked, with
// the tool it's in, and isn't once something does.
func TestSilent(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	h.up("frontend")
	live := func() registry.Live {
		t.Helper()
		l, _ := h.b.Live(t.Context())
		if s := l["backend"]; s.State != state.Working {
			t.Fatalf("%+v", s)
		}
		return l["backend"]
	}
	h.advance(time.Hour)
	if l, _ := h.b.Live(t.Context()); l["backend"].Silent != nil {
		t.Errorf("idle for an hour: %+v", l["backend"].Silent)
	}
	h.human("backend", "build it all")
	h.advance(silentAfter - time.Minute)
	h.work("backend", "Bash") // a tool begins
	began := h.clk.Now()
	h.advance(silentAfter - time.Second)
	if l := live(); l.Silent != nil {
		t.Errorf("too early: %+v", l.Silent)
	}
	h.advance(10 * time.Second)
	if l := live(); l.Silent == nil || l.Silent.Tool != "Bash" || began.Sub(l.Silent.Since).Abs() > time.Second {
		t.Errorf("%+v since %v", l.Silent, began)
	}
	h.hookAt("backend", "PostToolUse", map[string]any{"tool_name": "Bash"})
	h.advance(time.Second)
	if l := live(); l.Silent != nil {
		t.Errorf("it spoke: %+v", l.Silent)
	}
	h.advance(silentAfter)
	if l := live(); l.Silent == nil || l.Silent.Tool != "" {
		t.Errorf("in no tool: %+v", l.Silent)
	}
	// It waits for another agent's answer, which is what takes long.
	h.work("backend", "Bash")
	sendNoWait(h, "backend", "frontend", "the login page")
	h.advance(2 * silentAfter)
	if l := live(); l.Silent != nil {
		t.Errorf("waiting for an answer: %+v", l.Silent)
	}
}
