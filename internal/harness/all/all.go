// Package all registers every harness adapter. Import it (blank) wherever
// the registry must be populated.
package all

import (
	_ "github.com/guptap504/agentyard/internal/harness/agy"
	_ "github.com/guptap504/agentyard/internal/harness/claude"
	_ "github.com/guptap504/agentyard/internal/harness/codex"
	_ "github.com/guptap504/agentyard/internal/harness/copilot"
	_ "github.com/guptap504/agentyard/internal/harness/opencode"
	_ "github.com/guptap504/agentyard/internal/harness/pi"
)
