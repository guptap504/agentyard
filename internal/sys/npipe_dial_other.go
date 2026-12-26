//go:build !windows

package sys

import (
	"context"
	"errors"
	"net"
)

// DialPipe fails: named pipes are Windows'.
func DialPipe(ctx context.Context, path string) (net.Conn, error) {
	return nil, errors.New("named pipes are Windows': " + path + " is another machine's")
}
