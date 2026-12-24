package creds

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/guptap504/agentyard/internal/harness"
)

// Probe is the host with its secrets left where they are: for asking
// whether a harness that uses this account's own login has one. On macOS a
// Keychain item is looked up without its value, so no dialog shows; a key
// helper isn't run.
type Probe struct {
	*Host
	// There: something was, or may be, there. Its harness may then go on to
	// look elsewhere and say in the end that nothing is.
	There *atomic.Bool
}

// Here reports whether h's harness has a login on host that it can use
// itself; missing is its error when there's none.
func Here(ctx context.Context, h *harness.HostLogin, getenv func(string) string, host *Host) (missing error) {
	p := Probe{host, &atomic.Bool{}}
	_, err := OwnOn(&harness.HostLogin{Find: h.Find, Keychain: h.Keychain, File: h.File}, getenv, host.run(), p).Login(ctx)
	if err == nil || p.There.Load() || !IsMissing(err) {
		return nil
	}
	return err
}

// errThere is what's found by a Probe: something, unread.
var errThere = errors.New("it's there, and wasn't read")

func (p Probe) Secret(ctx context.Context, it harness.SecretItem) ([]byte, error) {
	if p.OS != "darwin" {
		return p.Host.Secret(ctx, it)
	}
	_, there, err := ItemWritten(ctx, p.run(), it.Service)
	if there || err != nil {
		p.There.Store(true)
		return nil, errThere
	}
	return nil, harness.Nowhere(ErrNoLogin, harness.Place{Kind: harness.PlaceItem, Name: it.Service, Store: "macOS Keychain"})
}

func (p Probe) Shell(context.Context, string) ([]byte, error) {
	p.There.Store(true)
	return nil, errThere
}
