package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/guptap504/agentyard/internal/control"
)

// Connectors sets up the services agents use.
func (b *uiBackend) Connectors(ctx context.Context, p control.ConnectorsParams) (control.ConnectorsAnswer, error) {
	const old = "the daemon is older than this app and has no connectors: restart it (agentyard daemon restart; agents keep running)"
	src, err := b.src(ctx)
	if err != nil {
		return control.ConnectorsAnswer{}, err
	}
	c, ok := src.(control.Connector)
	if !ok {
		return control.ConnectorsAnswer{}, errors.New(old)
	}
	a, err := c.Connectors(ctx, p)
	if err != nil && strings.Contains(err.Error(), "unknown method "+control.MethodConnectors) {
		err = errors.New(old)
	}
	return a, err
}
