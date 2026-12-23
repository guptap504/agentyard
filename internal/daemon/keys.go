package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/guptap504/agentyard/internal/control"
)

var _ control.Keyer = (*Daemon)(nil)

// Keys is you typing in an agent's own window (control.MethodKeys): the
// broker of the agent's host takes it. A host whose agentyard predates
// these reports is skipped: it reads nothing from them.
func (d *Daemon) Keys(ctx context.Context, p control.KeysParams) (control.KeysResult, error) {
	if host, name, ok := d.remoteAgent(p.Agent); ok {
		err := d.control(ctx, host, control.MethodKeys, control.KeysParams{Agent: name, Ended: p.Ended}, &control.KeysResult{})
		if err != nil && strings.Contains(err.Error(), "unknown") {
			err = nil
		}
		return control.KeysResult{}, err
	}
	d.Broker.Keys(p.Agent, p.Ended)
	return control.KeysResult{}, nil
}

// keysFromLink is the dialing host's app or attach, typing in one of our
// agents' windows. It names an agent of this host, never another hop.
func (d *Daemon) keysFromLink(raw json.RawMessage) (any, error) {
	var p control.KeysParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if strings.Contains(p.Agent, "@") {
		return nil, errors.New("keys from another host name an agent of this one")
	}
	d.Broker.Keys(p.Agent, p.Ended)
	return control.KeysResult{}, nil
}
