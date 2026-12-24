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

// What an agent's login needs is said under the table, once.
func TestStatusLogins(t *testing.T) {
	st := control.Status{Live: map[string]registry.Live{
		"ask":   {State: state.Blocked, StateReason: state.ReasonSignIn},
		"dead":  {State: state.Error, StateReason: state.ReasonLoginRefused, StartError: "the harness exited at launch: 401"},
		"gone":  {State: state.Blocked, StateReason: state.ReasonLoginRefused},
		"mine":  {State: state.Idle, OwnLogin: true},
		"plain": {State: state.Idle},
	}}
	var b bytes.Buffer
	writeAgents(&b, st)
	out := b.String()
	for _, want := range []string{
		"ask: it's at its sign-in screen: agentyard open ask, and sign in once (that login is for ask alone",
		"dead: the login it reuses was refused: sign in again on the machine that has it, then agentyard restart dead\n  the harness exited at launch: 401\n",
		"gone: the login it reuses was refused",
		"mine: it was signed in to in its window, and no other agent gets that login",
	} {
		if strings.Count(out, want) != 1 {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "plain:") || strings.Contains(out, "dead: start failed") {
		t.Errorf("%s", out)
	}
}
