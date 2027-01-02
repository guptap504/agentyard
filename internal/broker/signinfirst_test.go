package broker

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// A harness that isn't signed in, and shows an input box all the same: it
// needs the user, and what's sent to it waits until they've signed in.
func TestTaskWaitsForTheSignIn(t *testing.T) {
	for _, again := range []string{"its login is seen", "the user writes to it", "Send now doesn't help"} {
		t.Run(again, func(t *testing.T) {
			h := newAgyHarness(t, "", func(_ *harness, c *Config) {
				c.AtSignIn = func(_ context.Context, s *spec.Spec, _ *spec.Plan) bool { return s.Harness == "agy" }
			})
			h.up("backend")
			id := sendNoWait(h, "backend", "frontend", "make it blue")
			h.advance(10 * time.Second)
			fe := h.claude("frontend")
			for _, l := range h.rex.Launches() {
				if strings.Contains(strings.Join(l.Argv, " "), "make it blue") {
					t.Error("it was started with the task")
				}
			}
			waits := func() {
				t.Helper()
				live, _ := h.b.Live(t.Context())
				if l := live["frontend"]; l.State != state.Blocked || l.StateReason != state.ReasonSignIn || l.Inbox.Total() != 1 {
					t.Errorf("it's %s (%s), with %+v", l.State, l.StateReason, l.Inbox)
				}
				if v := h.taskView(id); v.Status != wire.TaskSubmitted {
					t.Errorf("the task is %s", v.Status)
				}
				if got := h.pastes("frontend"); len(got) != 0 {
					t.Errorf("typed before the sign-in: %q", got)
				}
			}
			waits()
			h.advance(20 * time.Minute) // no time limit of a start or a prompt runs out
			waits()
			switch again {
			case "Send now doesn't help":
				if _, err := h.b.SendNow(id); err != nil {
					t.Fatal(err)
				}
				h.advance(10 * time.Second)
				waits()
				h.b.SignedIn("frontend")
			case "its login is seen":
				h.b.SignedIn("frontend")
			default:
				h.human("frontend", "hello")
				h.advance(time.Second)
				h.agyStop("frontend", fe)
			}
			h.advance(10 * time.Second)
			if got := h.pastes("frontend"); len(got) != 1 || !strings.Contains(got[0], "make it blue") {
				t.Errorf("after the sign-in: %q", got)
			}
			if v := h.taskView(id); v.Status != wire.TaskWorking {
				t.Errorf("the task is %s", v.Status)
			}
		})
	}
}
