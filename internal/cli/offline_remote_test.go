package cli

import (
	"testing"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/ui"
)

// Without a daemon, nothing says that an agent on another machine runs.
func TestOfflineRemoteNotRunning(t *testing.T) {
	live := Env{}.offlineLive(t.Context(), []*spec.Spec{{Name: "api", Host: "box"}})
	l, ok := live["api@box"]
	why := string(l.StateReason)
	if !ok || ui.Running(registry.Card{State: l.State, StateReason: &why}) {
		t.Errorf("%+v", live)
	}
}
