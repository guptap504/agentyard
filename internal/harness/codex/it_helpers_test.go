package codex_test

import (
	"testing"

	"github.com/guptap504/agentyard/internal/testkit"
)

// itRex is a throwaway Rex server.
type itRex struct{ addr string }

func startITRex(t *testing.T) itRex {
	t.Helper()
	return itRex{addr: testkit.StartRex(t)}
}
