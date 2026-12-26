package broker

import (
	"os"
	"testing"
	_ "time/tzdata" // the zones tests name, where the system has no database (Windows)

	"github.com/guptap504/agentyard/internal/gitsafe"
	"github.com/guptap504/agentyard/internal/spec"
)

func TestMain(m *testing.M) {
	gitsafe.UnsetEnv() // throwaway repos stay throwaway under a git hook or `git rebase -x`
	// The tests check VM plans as on macOS and Linux; on Windows a VM's
	// default memory, its folders' owner and where a worker sees the
	// project's objects differ (spec's
	// TestWindowsVMPlanValues).
	spec.DefaultMemory, spec.AgentOwns, spec.WorkerObjectsAt, spec.WorkerStaged = 0, "", "", false
	os.Exit(m.Run())
}
