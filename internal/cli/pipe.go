package cli

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
)

// runPipe is `agentyard pipe <socket>`: this process's stdin and stdout
// as one connection to a unix socket here (or host:port, a TCP server). Another machine's app runs it
// over ssh to reach this machine's Rex server, where its ssh can't
// forward a socket (Windows). Not for you to run.
func runPipe(ctx context.Context, args []string) error {
	if len(args) != 1 || args[0] == "" {
		return usagef("usage: agentyard pipe <socket>\n\nAnother machine's app runs it over ssh; you don't run it yourself.")
	}
	network := "unix"
	if !strings.HasPrefix(args[0], "/") {
		network = "tcp"
	}
	c, err := (&net.Dialer{}).DialContext(ctx, network, args[0])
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
