// Package all registers every harness, each run by its script. Import it
// (blank) wherever the registry must be populated.
package all

import (
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/harness/scripts"
)

func init() {
	for _, a := range scripts.All() {
		harness.Register(plugins.Own(a.Name()))
	}
}
