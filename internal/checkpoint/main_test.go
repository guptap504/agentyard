package checkpoint

import (
	"os"
	"testing"

	"github.com/guptap504/agentyard/internal/gitsafe"
)

// TestMain keeps the throwaway repos these tests make away from the repo
// `go test` runs in: git exports GIT_DIR and the rest to hooks and to
// `git rebase -x` commands, and a git run with them works on that repo.
func TestMain(m *testing.M) {
	gitsafe.UnsetEnv()
	os.Exit(m.Run())
}
