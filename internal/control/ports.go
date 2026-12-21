package control

import (
	"context"
	"fmt"

	"github.com/guptap504/agentyard/internal/wire"
)

// Ports and tabs for a UI (a Porter daemon only):
//   - MethodTabState: AgentParams → wire.TabState: what shows on the
//     agent's tabs and the ports it listens on, with this machine's
//     forwards to them, for an agent of another machine too.
//   - MethodForward: ForwardParams → wire.TabState after it: you
//     forwarding a port here, or closing its forward.
const (
	MethodTabState = "tabstate"
	MethodForward  = "forward"
)

// ForwardParams forwards one of an agent's ports to this machine's
// 127.0.0.1 (Open), or closes that forward. A forward is always the
// user's: no agent, tool or peer can ask for one.
type ForwardParams struct {
	Agent string `json:"agent"`
	Port  int    `json:"port"`
	Open  bool   `json:"open"`
}

// Porter is a daemon that keeps its agents' tab state and forwards their
// ports.
type Porter interface {
	TabState(ctx context.Context, agent string) (wire.TabState, error)
	Forward(ctx context.Context, p ForwardParams) (wire.TabState, error)
}

func handlePorts(ctx context.Context, d Daemon, method string, decode func(any) error) (any, error) {
	pd, ok := d.(Porter)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", method)
	}
	if method == MethodTabState {
		var p AgentParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return pd.TabState(ctx, p.Agent)
	}
	var p ForwardParams
	if err := decode(&p); err != nil {
		return nil, err
	}
	return pd.Forward(ctx, p)
}

// TabState reads what shows on an agent's tabs, and its ports.
func (c *Client) TabState(ctx context.Context, agent string) (wire.TabState, error) {
	var r wire.TabState
	err := c.call(ctx, MethodTabState, AgentParams{Agent: agent}, &r)
	return r, err
}

// Forward opens or closes this machine's forward to an agent's port.
func (c *Client) Forward(ctx context.Context, p ForwardParams) (wire.TabState, error) {
	var r wire.TabState
	err := c.call(ctx, MethodForward, p, &r)
	return r, err
}
