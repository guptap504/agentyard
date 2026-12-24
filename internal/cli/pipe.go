package cli

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/npipe"
)

// dialSocket connects to a Unix socket's path, a Windows named pipe
// (npipe://…) or a TCP server (host:port).
func dialSocket(ctx context.Context, addr string) (net.Conn, error) {
	switch p, isPipe := npipe.Path(addr); {
	case isPipe:
		return npipe.Dial(ctx, p)
	case filepath.IsAbs(addr) || strings.HasPrefix(addr, "/"):
		return (&net.Dialer{}).DialContext(ctx, "unix", addr)
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
}

// runPipe is `agentyard pipe <socket>`: this process's stdin and stdout
// as one connection to a unix socket here (or a Windows named pipe,
// npipe://…, or host:port, a TCP server). Another machine's app runs it
// over ssh to reach this machine's Rex server, where ssh can't forward
// the socket (Windows on either end). Not for you to run.
func runPipe(ctx context.Context, args []string) error {
	if len(args) != 1 || args[0] == "" {
		return usagef("usage: agentyard pipe <socket>\n\nAnother machine's app runs it over ssh; you don't run it yourself.")
	}
	c, err := dialSocket(ctx, args[0])
	if err != nil {
		return err
	}
	defer c.Close()
	done := make(chan error, 2)
	go func() {
		_, err := io.Copy(c, os.Stdin)
		if uc, ok := c.(*net.UnixConn); ok {
			uc.CloseWrite() // the other side sees the end of our input
		}
		done <- err
	}()
	go func() { _, err := io.Copy(os.Stdout, c); done <- err }()
	// Either way ending ends the connection: the server closed it, or ssh did.
	if err := <-done; err != nil && !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}
