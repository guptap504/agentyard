package cli

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"

	"github.com/guptap504/agentyard/internal/npipe"
)

// runPipe is `agentyard pipe <socket>`: this process's stdin and stdout
// as one connection to a unix socket here (or a Windows named pipe,
// npipe://…, or host:port, a TCP server). Another machine's app runs it
// over ssh to reach this machine's Rex server, where ssh can't forward
// the socket (Windows on either end). Not for you to run.
func runPipe(ctx context.Context, args []string) error {
	if len(args) != 1 || args[0] == "" {
		return usagef("usage: agentyard pipe <socket>\n\nAnother machine's app runs it over ssh; you don't run it yourself.")
	}
	var c net.Conn
	var err error
	switch p, isPipe := npipe.Path(args[0]); {
	case isPipe:
		c, err = npipe.Dial(ctx, p)
	case strings.HasPrefix(args[0], "/"):
		c, err = (&net.Dialer{}).DialContext(ctx, "unix", args[0])
	default:
		c, err = (&net.Dialer{}).DialContext(ctx, "tcp", args[0])
	}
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
