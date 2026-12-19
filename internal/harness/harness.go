// Package harness picks the harness adapter for each agent by its spec's
// harness: claude or agy.
package harness

import (
	"context"
	"fmt"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/spec"
)

// Mux renders with the adapter the spec names.
type Mux struct {
	Claude driver.Harness
	Agy    driver.Harness
}

var _ driver.Harness = Mux{}

func (m Mux) Render(ctx context.Context, s *spec.Spec, p *spec.Plan, created bool) error {
	var h driver.Harness
	switch s.Harness {
	case "claude":
		h = m.Claude
	case "agy":
		h = m.Agy
	}
	if h == nil {
		return fmt.Errorf("%w: %s", spec.ErrNoAdapter, s.Harness)
	}
	return h.Render(ctx, s, p, created)
}
