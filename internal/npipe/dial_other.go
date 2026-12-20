//go:build !windows

package npipe

import (
	"context"
	"errors"
	"net"
)

// Dial fails: named pipes are Windows'.
func Dial(ctx context.Context, path string) (net.Conn, error) {
	return nil, errors.New("named pipes are Windows': " + path + " is another machine's")
}
