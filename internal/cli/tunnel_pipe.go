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

	"github.com/hashicorp/yamux"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/sshexec"
)

// pipeTunnel is rexTunnel where ssh can't forward a unix socket (Windows):
// a pipe:// address whose connections all go through one ssh that runs
// `agentyard pipe --shared <sock>` on h. Nothing listens here, so no other
// account on this PC can reach that machine's Rex server.
func (t *tunnels) pipeTunnel(ctx context.Context, h config.Host, sock string) (string, error) {
	args, err := link.PipeSSHArgs(h, sock, true)
	if err != nil {
		return "", err
	}
	if tn := t.kept(h.Name, args); tn != nil {
		return tn.local, nil
	}
	p, err := dialPipes(ctx, t.over, h, sock, args)
	if err != nil {
		return "", err
	}
	tn := &tunnel{args: args, done: p.done, pipe: p}
	tn.local = rexattach.RegisterDialer(h.Name, p.dial)
	return tn.local, t.keep(h.Name, tn)
}

// pipes is the way to one machine's Rex server.
type pipes struct {
	host string
	done chan struct{} // closed once no connection can be made any more
	once sync.Once

	ssh  *sshConn
	sess *yamux.Session // over ssh: every connection is a stream of it

	// To an agentyard there that doesn't know --shared, each connection is
	// an ssh of its own instead (sess is nil).
	each  []string // its arguments
	mu    sync.Mutex
	conns map[net.Conn]bool
}

// pipesWait is how long that machine may take to answer.
var pipesWait = 15 * time.Second

func dialPipes(ctx context.Context, over <-chan struct{}, h config.Host, sock string, args []string) (*pipes, error) {
	p := &pipes{host: h.Name, done: make(chan struct{})}
	c, err := dialSSHPipe(ctx, h.Name, args)
	if err != nil {
		return nil, err
	}
	answered := make(chan error, 1)
	go func() { answered <- pipeAnswer(c) }()
	select {
	case err = <-answered:
	case <-ctx.Done():
		err = ctx.Err()
	case <-over:
		err = errClosing
	case <-time.After(pipesWait):
		err = fmt.Errorf("reaching %s's terminals over ssh: no answer in %v", h.Name, pipesWait)
	}
	if err != nil {
		c.Close()
		if !strings.Contains(c.said.String(), "usage: agentyard pipe <socket>") {
			if errors.Is(err, io.EOF) {
				err = fmt.Errorf("reaching %s's terminals over ssh: ssh exited", h.Name)
			}
			return nil, err
		}
		p.each, err = link.PipeSSHArgs(h, sock, false)
		return p, err
	}
	if p.sess, err = yamux.Client(c, pipeConfig()); err != nil {
		c.Close()
		return nil, err
	}
	p.ssh = c
	go func() { <-p.sess.CloseChan(); c.Close(); p.end() }()
	return p, nil
}

// pipeAnswer reads up to pipeHello, past what a login shell there prints.
func pipeAnswer(c io.Reader) error {
	var line []byte
	for b := make([]byte, 1); ; {
		if _, err := io.ReadFull(c, b); err != nil {
			return err
		}
		if b[0] != '\n' {
			line = append(line, b[0])
			line = line[max(0, len(line)-1024):]
			continue
		}
		if strings.TrimSuffix(string(line), "\r") == pipeHello {
			return nil
		}
		line = line[:0]
	}
}

func (p *pipes) end() { p.once.Do(func() { close(p.done) }) }

// close ends every connection.
func (p *pipes) close() {
	p.end()
	if p.ssh != nil {
		p.ssh.Close() // which ends sess
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for c := range p.conns {
		c.Close()
	}
	p.conns = nil
}

func (p *pipes) dial(ctx context.Context) (net.Conn, error) {
	if p.sess != nil {
		s, err := p.sess.Open()
		if err != nil {
			return nil, fmt.Errorf("the connection to %s for its terminals was lost", p.host)
		}
		return &pipeStream{Conn: s, host: p.host}, nil
	}
	c, err := dialSSHPipe(ctx, p.host, p.each)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.done:
		c.Close()
		return nil, fmt.Errorf("the connection to %s for its terminals was lost", p.host)
	default:
	}
	if p.conns == nil {
		p.conns = map[net.Conn]bool{}
	}
	p.conns[c] = true
	c.closed = func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.conns, c)
	}
	return c, nil
}

// sshConn is a net.Conn over one ssh process's stdin and stdout.
type sshConn struct {
	host   string
	cmd    *exec.Cmd
	in     *os.File       // ssh's stdin, ours to write
	out    *os.File       // ssh's stdout, ours to read
	said   *lockedBuilder // its stderr
	exited chan struct{}
	once   sync.Once
	closed func() // told once, if set
}

func dialSSHPipe(ctx context.Context, host string, args []string) (*sshConn, error) {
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
	c := &sshConn{host: host, cmd: cmd, in: inW, out: outR, said: &lockedBuilder{}, exited: make(chan struct{})}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, c.said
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
		if msg := strings.TrimSpace(c.said.String()); msg != "" && n == 0 {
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
		if c.closed != nil {
			go c.closed()
		}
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

// lockedBuilder is a strings.Builder ssh's stderr copy writes while others
// read it.
type lockedBuilder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuilder) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuilder) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
