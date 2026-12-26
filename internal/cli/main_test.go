package cli

import (
	"context"
	"os"
	"testing"
	_ "time/tzdata" // the zones tests name, where the system has no database (Windows)

	"github.com/guptap504/agentyard/internal/gitsafe"
	"github.com/guptap504/agentyard/internal/spec"
)

func TestMain(m *testing.M) {
	if os.Getenv("AGENTYARD_TEST_WINDOW") != "" { // window_test.go: be agentyard, or a program in its window
		if os.Args[1] == "probe" {
			openProbe(os.Args[2])
			return
		}
		os.Exit(Run(context.Background(), os.Args[1:], Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv}))
	}
	if dir := os.Getenv("AGENTYARD_TEST_SSH"); dir != "" { // tunnel_pipe_test.go: be ssh
		standInSSH(dir)
		return
	}
	gitsafe.UnsetEnv() // throwaway repos stay throwaway under a git hook or `git rebase -x`
	// The goldens show plans as on macOS and Linux; on Windows a VM's
	// default memory, its folders' owner and where a worker sees the
	// project's objects differ (spec's TestWindowsVMPlanValues).
	spec.DefaultMemory, spec.AgentOwns, spec.WorkerObjectsAt, spec.WorkerStaged = 0, "", "", false
	os.Exit(m.Run())
}
