package ui

import (
	"testing"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

func TestRunning(t *testing.T) {
	reason := func(r state.Reason) *string { s := string(r); return &s }
	for _, tc := range []struct {
		name string
		c    registry.Card
		want bool
	}{
		{"stopped", registry.Card{State: state.Stopped}, false},
		{"idle", registry.Card{State: state.Idle}, true},
		{"unknown after a daemon restart: its session goes on", registry.Card{State: state.Unknown, StateReason: reason(state.ReasonBrokerRestart)}, true},
		{"on a machine whose link is down", registry.Card{State: state.Unknown, StateReason: reason(state.ReasonLinkDown)}, false},
		{"on a machine that hasn't sent its card yet", registry.Card{State: state.Unknown, StateReason: reason(state.ReasonNotShared)}, false},
	} {
		if got := Running(tc.c); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
