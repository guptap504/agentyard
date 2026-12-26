package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/sys"
)

// dialSocket connects to a Unix socket's path, a Windows named pipe
// (npipe://…) or a TCP server (host:port).
func dialSocket(ctx context.Context, addr string) (net.Conn, error) {
	switch p, isPipe := sys.PipePath(addr); {
	case isPipe:
		return sys.DialPipe(ctx, p)
	case filepath.IsAbs(addr) || strings.HasPrefix(addr, "/"):
		return (&net.Dialer{}).DialContext(ctx, "unix", addr)
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
}

// runPipe is `agentyard pipe [--shared] <socket>`: this process's stdin and
// stdout as one connection to a unix socket here (or a Windows named pipe,
// npipe://…, or host:port, a TCP server), or with --shared any number of
// them. Another machine's app runs it over ssh to reach this machine's Rex
// server, where ssh can't forward the socket (Windows on either end). Not
// for you to run.
func runPipe(ctx context.Context, args []string) error {
	if len(args) == 2 && args[0] == "--shared" && args[1] != "" {
		return sharePipe(ctx, args[1], stdio{})
	}
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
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

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }
func (stdio) Close() error                { os.Stdin.Close(); return os.Stdout.Close() }

// pipeHello is the line `agentyard pipe --shared` begins with, on a line of
// its own: a login shell may have printed something first.
const pipeHello = "agentyard pipe 1"

// pipeConfig is both ends' of the shared pipe. Each looks whether the other
// is there: a network that went away without a word is noticed here within 15
// seconds, not after the minute that ssh takes.
func pipeConfig() *yamux.Config {
	c := yamux.DefaultConfig()
	c.LogOutput, c.Logger = nil, log.New(io.Discard, "", 0)
	c.KeepAliveInterval, c.ConnectionWriteTimeout = 5*time.Second, 10*time.Second
	// The window stays yamux's 256 KB: on a slow line the answer to that look
	// waits behind what's on its way, which mustn't take 10 seconds.
	c.StreamCloseTimeout = time.Minute
	return c
}

// The first byte of each connection there: it was made, or why not follows.
const pipeMade, pipeFailed = 0, 1

// sharePipe connects each stream the other end opens to sock.
func sharePipe(ctx context.Context, sock string, rw io.ReadWriteCloser) error {
	if _, err := io.WriteString(rw, "\n"+pipeHello+"\n"); err != nil {
		return err
	}
	sess, err := yamux.Server(rw, pipeConfig())
	if err != nil {
		return err
	}
	for {
		s, err := sess.Accept()
		if err != nil {
			// ssh ended, or the other end is gone. Not sess.Close: it waits
			// for a read of stdin, which nothing may ever end. The process
			// does, and closes the rest.
			return nil
		}
		crash.Go(func() {
			defer s.Close()
			c, err := dialSocket(ctx, sock)
			if err != nil {
				s.Write(append([]byte{pipeFailed}, err.Error()...))
				return
			}
			defer c.Close()
			if _, err := s.Write([]byte{pipeMade}); err != nil {
				return
			}
			crash.Go(func() { io.Copy(c, s); c.Close() }) // the other end closed it
			io.Copy(s, c)                                 // the server did
		})
	}
}

// pipeStream is one connection of a shared pipe, here.
type pipeStream struct {
	net.Conn
	host string
	made bool
}

func (s *pipeStream) Read(p []byte) (int, error) {
	if !s.made {
		b := make([]byte, 1)
		if _, err := io.ReadFull(s.Conn, b); err != nil {
			return 0, err
		}
		if b[0] != pipeMade {
			why, _ := io.ReadAll(io.LimitReader(s.Conn, 4096))
			return 0, fmt.Errorf("on %s: %s", s.host, why)
		}
		s.made = true
	}
	return s.Conn.Read(p)
}
