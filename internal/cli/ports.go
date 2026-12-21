package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/wire"
)

// porter is a daemon connection that reads agents' tab state and
// forwards their ports.
type porter interface {
	TabState(ctx context.Context, agent string) (wire.TabState, error)
	Forward(ctx context.Context, p control.ForwardParams) (wire.TabState, error)
}

func (b *uiBackend) porter(ctx context.Context) (porter, error) {
	src, err := b.src(ctx)
	if err != nil {
		return nil, err
	}
	c, ok := src.(porter)
	if !ok {
		return nil, errors.New("this daemon can't show ports: agentyard daemon restart")
	}
	return c, nil
}

func olderDaemon(err error) error {
	if err != nil && (strings.Contains(err.Error(), "unknown method "+control.MethodTabState) || strings.Contains(err.Error(), "unknown method "+control.MethodForward)) {
		return errors.New("the daemon is older than this app and has no ports: restart it (agentyard daemon restart; agents keep running)")
	}
	return err
}

func (b *uiBackend) TabState(ctx context.Context, agent string) (wire.TabState, error) {
	c, err := b.porter(ctx)
	if err != nil {
		return wire.TabState{}, err
	}
	st, err := c.TabState(ctx, agent)
	return st, olderDaemon(err)
}

func (b *uiBackend) Forward(ctx context.Context, agent string, port int, open bool) (wire.TabState, error) {
	c, err := b.porter(ctx)
	if err != nil {
		return wire.TabState{}, err
	}
	st, err := c.Forward(ctx, control.ForwardParams{Agent: agent, Port: port, Open: open})
	return st, olderDaemon(err)
}

// SetForwardPorts writes defaults.forward_ports; the daemon reads
// mesh.yaml again before its next call.
func (b *uiBackend) SetForwardPorts(_ context.Context, mode string) error {
	return config.SetForwardPorts(b.meshFile(), b.env.UserHome, mode)
}
