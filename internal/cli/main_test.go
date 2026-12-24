package cli

import (
	"context"
	"os"
	"testing"
	_ "time/tzdata" // the zones tests name, where the system has no database (Windows)

	"github.com/guptap504/agentyard/internal/gitenv"
	"github.com/guptap504/agentyard/internal/spec"
)

func TestMain(m *testing.M) {
	if os.Getenv("AGENTYARD_TEST_WINDOW") == "probe" {
		openProbe(os.Args[1])
		return
	}
	if os.Getenv("AGENTYARD_TEST_WINDOW") != "" { // window_test.go: be agentyard
		os.Exit(Run(context.Background(), os.Args[1:], Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv}))
	}
	gitenv.Unset() // throwaway repos stay throwaway under a git hook or `git rebase -x`
	// The goldens show plans as on macOS and Linux; on Windows a VM's
	// default memory, its folders' owner and where a worker sees the
	// project's objects differ (spec's
	// TestWindowsVMPlanValues), and its windows have no filter.
	spec.FilterWindows = true
	spec.DefaultMemory, spec.AgentOwns, spec.WorkerObjectsAt, spec.WorkerStaged = 0, "", "", false
	os.Exit(m.Run())
}
