package codex_test

import (
	"context"
	"testing"

	"github.com/guptap504/agentyard/internal/testkit"
)

type noCheckpoints struct{}

func (noCheckpoints) Checkpoint(context.Context, string, string) (string, error) { return "", nil }

// itRex is a throwaway Rex server.
type itRex struct{ addr string }

func startITRex(t *testing.T) itRex {
	t.Helper()
	return itRex{addr: testkit.StartRex(t)}
}
