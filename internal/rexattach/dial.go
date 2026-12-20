package rexattach

import (
	"context"
	"net"
	"strings"
	"sync"
)

// DialFunc opens a stream to a Rex server's API by some way of its own:
// on Windows, the app reaches another machine's Rex through an ssh
// command per connection (Windows' ssh can't forward a unix socket).
type DialFunc func(ctx context.Context) (net.Conn, error)

// pipeScheme starts an address that names a registered DialFunc.
const pipeScheme = "pipe://"

var dialers sync.Map // address → DialFunc

// RegisterDialer makes "pipe://"+name a Rex server address that dial
// reaches, for every call that takes an Addr, and returns it.
func RegisterDialer(name string, dial DialFunc) string {
	addr := pipeScheme + name
	dialers.Store(addr, dial)
	return addr
}

// UnregisterDialer takes back an address RegisterDialer gave.
func UnregisterDialer(addr string) { dialers.Delete(addr) }

func dialerOf(addr string) (DialFunc, bool) {
	if !strings.HasPrefix(addr, pipeScheme) {
		return nil, false
	}
	d, ok := dialers.Load(addr)
	if !ok {
		return nil, false
	}
	return d.(DialFunc), true
}
