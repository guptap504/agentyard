package broker

import (
	"context"
	"strings"
	"testing"
	"time"

	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// A turn the harness's service refused (a quota, a model it doesn't have)
// is an error that says why, also when no hook ends the turn and only the
// harness's status says error; the next prompt clears it.
func TestHarnessErrorSaysWhy(t *testing.T) {
	const why = "402 You have exceeded your monthly quota"
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("frontend")
	c := h.up("backend")
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(5 * time.Second)
	log.news()
	// An error the harness reports with no word on the turn, then its status.
	if _, err := h.b.Hook("backend", wire.HookParams{Event: "errorOccurred", Events: []hn.Event{{Name: "errorOccurred", Error: why + "\x1b[2J\n"}}}, h.clk.Now()); err != nil {
		t.Fatal(err)
	}
	h.rex.Status(c.block, "error", "")
	h.advance(10 * time.Second)
	live, _ := h.b.Live(context.Background())
	if l := live["backend"]; l.State != state.Error || l.StateReason != state.ReasonNone || !strings.HasPrefix(l.StartError, why) || strings.Contains(l.StartError, "\x1b") {
		t.Errorf("backend = %s (%s) %q", l.State, l.StateReason, l.StartError)
	}
	said := 0
	for _, e := range log.news() {
		if strings.HasPrefix(e.Msg, "error: "+why) {
			said++
		}
	}
	if said != 1 {
		t.Errorf("the error was reported %d times", said)
	}
	h.human("backend", "go on")
	h.advance(time.Second)
	live, _ = h.b.Live(context.Background())
	if l := live["backend"]; l.State != state.Working || l.StartError != "" {
		t.Errorf("after a prompt: %s %q", l.State, l.StartError)
	}
}
