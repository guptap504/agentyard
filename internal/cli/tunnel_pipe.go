package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/sshexec"
)

// pipeTunnel is rexTunnel where ssh can't forward a unix socket
// (Windows): a pipe:// address whose every connection is an ssh running
// `agentyard pipe <sock>` on h. Nothing listens here, so no other account
// on this PC can reach that machine's Rex server.
func (t *tunnels) pipeTunnel(h config.Host, sock string) (string, error) {
	args, err := link.PipeSSHArgs(h, sock)
	if err != nil {
		return "", err
	}
	return rexattach.RegisterDialer(h.Name, func(ctx context.Context) (net.Conn, error) {
		return dialSSHPipe(ctx, h.Name, args)
	}), nil
}

// sshConn is a net.Conn over one ssh process's stdin and stdout.
type sshConn struct {
	host   string
	cmd    *exec.Cmd
	in     *os.File // ssh's stdin, ours to write
	out    *os.File // ssh's stdout, ours to read
	stderr *strings.Builder
	exited chan struct{}
	once   sync.Once
}

func dialSSHPipe(ctx context.Context, host string, args []string) (net.Conn, error) {
	cmd := sshexec.Command(context.Background(), args...)
	inW, inR, err := sshexec.Pipe(true)
	if err != nil {
		return nil, err
	}
	outR, outW, err := sshexec.Pipe(false)
	if err != nil {
		inW.Close()
		inR.Close()
		return nil, err
	}
	c := &sshConn{host: host, cmd: cmd, in: inW, out: outR, stderr: &strings.Builder{}, exited: make(chan struct{})}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, &lockedBuilder{b: c.stderr}
	wait, err := sshexec.Start(cmd)
	inR.Close()
	outW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		return nil, fmt.Errorf("ssh to %s for its terminals: %w", host, err)
	}
	go func() { wait(); close(c.exited) }()
	if ctx.Err() != nil {
		c.Close()
		return nil, ctx.Err()
	}
	return c, nil
}

func (c *sshConn) Read(p []byte) (int, error) {
	n, err := c.out.Read(p)
	if errors.Is(err, io.EOF) {
		// ssh ended: say why when it said.
		select {
		case <-c.exited:
		case <-time.After(time.Second):
		}
		if msg := strings.TrimSpace(c.stderr.String()); msg != "" && n == 0 {
			return 0, fmt.Errorf("ssh to %s for its terminals: %s", c.host, lastLine(msg))
		}
	}
	return n, err
}

func (c *sshConn) Write(p []byte) (int, error) { return c.in.Write(p) }

// Close ends the ssh: killing it is what unblocks a read in progress (a
// synchronous pipe read isn't cancelled by closing the handle).
func (c *sshConn) Close() error {
	c.once.Do(func() {
		c.in.Close()
		if c.cmd.Process != nil {
			c.cmd.Process.Kill()
		}
		go func() { <-c.exited; c.out.Close() }()
	})
	return nil
}

func (c *sshConn) LocalAddr() net.Addr  { return pipeAddr(c.host) }
func (c *sshConn) RemoteAddr() net.Addr { return pipeAddr(c.host) }

// Deadlines aren't supported on these pipes; callers end a connection by
// closing it (the HTTP and websocket clients do, on their contexts).
func (c *sshConn) SetDeadline(time.Time) error      { return nil }
func (c *sshConn) SetReadDeadline(time.Time) error  { return nil }
func (c *sshConn) SetWriteDeadline(time.Time) error { return nil }

type pipeAddr string

func (a pipeAddr) Network() string { return "ssh" }
func (a pipeAddr) String() string  { return string(a) }

// lockedBuilder is a strings.Builder ssh's stderr copy writes while Read
// may read it.
type lockedBuilder struct {
	mu sync.Mutex
	b  *strings.Builder
}

func (l *lockedBuilder) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
