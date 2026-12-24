package creds

import (
	"context"
	"errors"

	"github.com/guptap504/agentyard/internal/harness"
)

// Probe is the host with its secrets left where they are: for asking
// whether a harness that uses this account's own login has one. On macOS a
// Keychain item is looked up without its value, so no dialog shows; a key
// helper isn't run.
type Probe struct{ *Host }

// errThere is what's found by a Probe: something, unread.
var errThere = errors.New("it's there, and wasn't read")

func (p Probe) Secret(ctx context.Context, it harness.SecretItem) ([]byte, error) {
	if p.OS != "darwin" {
		return p.Host.Secret(ctx, it)
	}
	_, there, err := ItemWritten(ctx, p.run(), it.Service)
	if there || err != nil {
		return nil, errThere
	}
	return nil, harness.Nowhere(ErrNoLogin, harness.Place{Kind: harness.PlaceItem, Name: it.Service, Store: "macOS Keychain"})
}

func (p Probe) Shell(context.Context, string) ([]byte, error) { return nil, errThere }
