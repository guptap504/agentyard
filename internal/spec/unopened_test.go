package spec

import (
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

// Where an agent sends what must not be opened: a sandbox's own way out; an
// unisolated one takes it from its environment, where the token is.
func TestUnopenedProxy(t *testing.T) {
	for iso, want := range map[string]string{
		IsolationNone:      "",
		IsolationVM:        harness.GuestAnswerURL,
		IsolationGVisor:    "http://agentyard-unopened:x@127.0.0.1:47391",
		IsolationContainer: "http://agentyard-unopened:x@127.0.0.1:47391",
	} {
		if got := unopenedProxy(iso); got != want {
			t.Errorf("%s: %q, want %q", iso, got, want)
		}
	}
}
