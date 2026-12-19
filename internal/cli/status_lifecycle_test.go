package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

// An ephemeral project's own agent never starts: status says what it is,
// not "stopped".
func TestStatusEphemeralProject(t *testing.T) {
	st := control.Status{
		Live:       map[string]registry.Live{"api": {State: state.Stopped}, "web": {State: state.Stopped}},
		Kinds:      map[string]string{"api": "project", "web": "project"},
		Lifecycles: map[string]string{"api": "ephemeral", "web": "resident"},
	}
	var b bytes.Buffer
	writeAgents(&b, st)
	out := b.String()
	if !strings.Contains(out, "api    project  ephemeral: a worker per task") || !strings.Contains(out, "web    project  stopped") {
		t.Errorf("status table:\n%s", out)
	}
}
