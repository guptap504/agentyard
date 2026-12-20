package cli

import (
	"os"
	"testing"
	_ "time/tzdata" // the zones tests name, where the system has no database (Windows)

	"github.com/guptap504/agentyard/internal/spec"
)

func TestMain(m *testing.M) {
	// The goldens show plans as on macOS and Linux; on Windows a VM's
	// default memory and its folders' owner differ (spec's
	// TestWindowsVMPlanValues).
	spec.DefaultMemory, spec.AgentOwns = 0, ""
	os.Exit(m.Run())
}
