package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/guptap504/agentyard/internal/control"
)

// Harnesses sets up the coding agents the user has.
func (b *uiBackend) Harnesses(ctx context.Context, p control.HarnessesParams) (control.HarnessesAnswer, error) {
	const old = "the daemon is older than this app and has no page for coding agents: restart it (agentyard daemon restart; agents keep running)"
	src, err := b.src(ctx)
	if err != nil {
		return control.HarnessesAnswer{}, err
	}
	c, ok := src.(control.Harnesser)
	if !ok {
		return control.HarnessesAnswer{}, errors.New(old)
	}
	a, err := c.Harnesses(ctx, p)
	if err != nil && strings.Contains(err.Error(), "unknown method "+control.MethodHarnesses) {
		err = errors.New(old)
	}
	return a, err
}
