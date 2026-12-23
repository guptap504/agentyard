package control

import (
	"context"
	"fmt"
)

// MethodKeys is you typing in an agent's own window, as the app or
// agentyard attach reports it: how delivery knows you're at the pane
// (inbound auto asks first), that you left text in its input box unsent
// (no task is typed into it), and that you answered a prompt its status
// doesn't show yet. agentyard never reads the screen for these. It's the
// user's call on the control socket, and the link's from the host that
// dials in; no agent's MCP tools or guest API reach it.
const MethodKeys = "keys" // KeysParams → KeysResult (a Keyer daemon only)

// KeysParams says you typed in Agent's window (a name, or an address with
// its host); Ended says the last key sent or cleared its input (Enter,
// Ctrl-C).
type KeysParams struct {
	Agent string `json:"agent"`
	Ended bool   `json:"ended"`
}

// KeysResult is empty: the report is best effort.
type KeysResult struct{}

// Keyer is a daemon that takes key reports.
type Keyer interface {
	Keys(ctx context.Context, p KeysParams) (KeysResult, error)
}

func handleKeys(ctx context.Context, d Daemon, decode func(any) error) (any, error) {
	k, ok := d.(Keyer)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", MethodKeys)
	}
	var p KeysParams
	if err := decode(&p); err != nil {
		return nil, err
	}
	return k.Keys(ctx, p)
}

// Keys reports that you typed in an agent's window.
func (c *Client) Keys(ctx context.Context, p KeysParams) error {
	var r KeysResult
	return c.call(ctx, MethodKeys, p, &r)
}
