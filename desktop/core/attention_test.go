package core

import (
	"testing"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

func TestAttentionInWords(t *testing.T) {
	for reason, want := range map[string]string{
		string(state.ReasonAsks): "asks something in its window before it starts", string(state.ReasonSignIn): "waits for you to sign in",
		"permission prompt": "blocked: permission prompt",
	} {
		if got := attention(registry.Card{State: state.Blocked, StateReason: &reason}); got != want {
			t.Errorf("%q: %q, want %q", reason, got, want)
		}
	}
}
