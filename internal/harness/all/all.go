// Package all registers every harness adapter. Import it (blank) wherever
// the registry must be populated.
package all

import (
	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/agy"
	_ "github.com/guptap504/agentyard/internal/harness/claude"
	_ "github.com/guptap504/agentyard/internal/harness/codex"
	_ "github.com/guptap504/agentyard/internal/harness/copilot"
	_ "github.com/guptap504/agentyard/internal/harness/opencode"
	_ "github.com/guptap504/agentyard/internal/harness/pi"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/harness/scripts"
)

// Scripts has each harness there is a script for (internal/harness/scripts)
// run by it, and not by its adapter in Go, when it's anything but "". It's set
// when a program or a test is built:
//
//	-ldflags "-X github.com/guptap504/agentyard/internal/harness/all.Scripts=on"
var Scripts string

func init() {
	if Scripts == "" {
		return
	}
	for _, a := range scripts.All() {
		harness.Replace(a.Name(), plugins.Own(a.Name()))
	}
}
