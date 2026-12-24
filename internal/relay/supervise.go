package relay

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/spec"
)

// Egress is the daemon's swap proxy, as a relay serves it.
type Egress interface {
	ServeConn(c net.Conn, allow []string)
}

// Supervisor keeps one relay per running sandbox (a dev container or a
// gVisor sandbox): the guest end runs through the backend's exec, with
// yamux on its stdio, and is restarted with backoff while the sandbox
// runs.
type Supervisor struct {
	// Cmd is the guest end's command in a sandbox: `<exec> agentyard
	// guest relay --proxy-port N`, as root.
	Cmd func(ctx context.Context, cfg spec.Relay) *exec.Cmd
	// Probe succeeds once the guest end listens (its socket answers).
	// nil: it's up when its news stream opens (Host.Up).
	Probe func(ctx context.Context, cfg spec.Relay) error
	// Running reports whether the sandbox still runs.
	Running func(ctx context.Context, name string) bool
	// Config is the relay.json of an agent's sandbox.
	Config func(agent string) (spec.Relay, error)
	// Egress is the swap proxy the relays serve egress with.
	Egress func(ctx context.Context) (Egress, error)
	// OnPorts takes a sandbox's news of what listens inside it, and none
	// once its relay ends for good (it stopped). nil: not wanted.
	OnPorts func(name string, ports []driver.ListenPort)
	// Answer serves a connection to a sandbox's answer address (nil: none
	// is).
	Answer func(name string, c net.Conn)
	Log    *slog.Logger
	// Ctx bounds the relays (the daemon's lifetime).
	Ctx context.Context

	mu     sync.Mutex
	relays map[string]*Proc
}

// Proc is one sandbox's supervised relay.
type Proc struct {
	cancel context.CancelFunc
	up     chan struct{} // closed once the guest end listens
	done   chan struct{}

	mu   sync.Mutex
	dial func(port int) (net.Conn, error) // while a session is up
}

// Dial connects to 127.0.0.1:port inside the sandbox, through its relay.
func (s *Supervisor) Dial(ctx context.Context, name string, port int) (net.Conn, error) {
	s.mu.Lock()
	r := s.relays[name]
	s.mu.Unlock()
	if r == nil {
		return nil, fmt.Errorf("%s has no relay running (is it stopped?)", name)
	}
	for {
		r.mu.Lock()
		dial := r.dial
		r.mu.Unlock()
		if dial != nil {
			return dial(port)
		}
		select {
		case <-r.done:
			return nil, fmt.Errorf("the relay into %s ended", name)
		case <-ctx.Done():
			return nil, fmt.Errorf("the relay into %s isn't up: %w", name, ctx.Err())
		case <-time.After(50 * time.Millisecond): // between two of its sessions
		}
	}
}

// Done is closed once the relay has ended for good.
func (p *Proc) Done() <-chan struct{} { return p.done }

// Wait returns once the relay is up, or with why it isn't.
func (p *Proc) Wait(ctx context.Context, name string, d time.Duration) error {
	select {
	case <-p.up:
		return nil
	case <-p.done:
		return fmt.Errorf("the relay into %s stopped as it started (see the daemon log)", name)
	case <-time.After(d):
		return fmt.Errorf("the relay into %s didn't come up in %s", name, d)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Supervisor) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// Ensure starts the relay of a sandbox if it has none running.
func (s *Supervisor) Ensure(name, agent string) *Proc {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.relays[name]; r != nil {
		select {
		case <-r.done:
		default:
			return r
		}
	}
	if s.relays == nil {
		s.relays = map[string]*Proc{}
	}
	base := s.Ctx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithCancel(base)
	r := &Proc{cancel: cancel, up: make(chan struct{}), done: make(chan struct{})}
	s.relays[name] = r
	go s.supervise(ctx, r, name, agent)
	return r
}

// Stop ends a sandbox's relay, if it has one.
func (s *Supervisor) Stop(name string) {
	s.mu.Lock()
	r := s.relays[name]
	delete(s.relays, name)
	s.mu.Unlock()
	if r != nil {
		r.cancel()
		<-r.done
	}
}

func (s *Supervisor) supervise(ctx context.Context, r *Proc, name, agent string) {
	defer close(r.done)
	if s.OnPorts != nil {
		defer s.OnPorts(name, nil)
	}
	var once sync.Once
	up := func() { once.Do(func() { close(r.up) }) }
	backoff := 500 * time.Millisecond
	for ctx.Err() == nil {
		cfg, err := s.Config(agent)
		if err != nil {
			s.log().Warn("relay: no relay.json for the sandbox", "sandbox", name, "error", err)
			return
		}
		started := time.Now()
		err = s.once(ctx, r, name, cfg, up)
		if ctx.Err() != nil {
			return
		}
		ictx, cancel := context.WithTimeout(ctx, 10*time.Second)
		running := s.Running(ictx, name)
		cancel()
		if !running {
			return // it stopped: the next start brings the relay back
		}
		s.log().Warn("relay into the sandbox ended; restarting it", "sandbox", name, "error", err)
		if time.Since(started) > time.Minute {
			backoff = 500 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, 30*time.Second)
	}
}

// once runs one guest end until it ends.
func (s *Supervisor) once(ctx context.Context, r *Proc, name string, cfg spec.Relay, up func()) error {
	cmd := s.Cmd(ctx, cfg)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		return err
	}
	var ports [][2]int
	for _, p := range cfg.Ports {
		ports = append(ports, [2]int{p.Host, p.Guest})
	}
	h := Host{
		Hook: func() (net.Conn, error) { return net.Dial("unix", cfg.Socket) },
		Egress: func(conn net.Conn) {
			px, err := s.Egress(ctx)
			if err != nil {
				s.log().Warn("relay: no swap proxy for egress", "error", err)
				conn.Close()
				return
			}
			px.ServeConn(conn, cfg.Allow)
		},
		Ports: ports, Log: s.log(),
		Session: func(dial func(int) (net.Conn, error)) {
			r.mu.Lock()
			r.dial = dial
			r.mu.Unlock()
		},
	}
	if s.OnPorts != nil {
		h.OnPorts = func(ps []driver.ListenPort) { s.OnPorts(name, ps) }
	}
	if s.Answer != nil {
		h.Answer = func(c net.Conn) { s.Answer(name, c) }
	}
	if s.Probe == nil {
		h.Up = up
	}
	if cfg.SSHSocket != "" {
		h.SSH = func() (net.Conn, error) { return net.Dial("unix", cfg.SSHSocket) }
	}
	served := make(chan error, 1)
	go func() { served <- h.Serve(ctx, Stdio{Reader: stdout, WriteCloser: stdin}) }()
	go func() {
		for i := 0; s.Probe != nil && i < 100 && ctx.Err() == nil; i++ {
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := s.Probe(pctx, cfg)
			cancel()
			if err == nil {
				up()
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
	err = <-served
	_ = stdin.Close()
	werr := cmd.Wait()
	if err == nil && werr != nil && ctx.Err() == nil {
		lines := strings.Split(strings.TrimSpace(errb.String()), "\n")
		if len(lines) > 3 {
			lines = lines[len(lines)-3:]
		}
		err = fmt.Errorf("%w: %s", werr, strings.Join(lines, " / "))
	}
	return err
}

// PortsNews holds where a driver sends its sandboxes' news of what
// listens in them (driver.SandboxPorts.OnPorts), set at any time.
type PortsNews struct {
	mu sync.Mutex
	fn func(name string, ports []driver.ListenPort)
}

// Set sets where the news goes.
func (n *PortsNews) Set(fn func(name string, ports []driver.ListenPort)) {
	n.mu.Lock()
	n.fn = fn
	n.mu.Unlock()
}

// Send passes one sandbox's news on, if anything takes it.
func (n *PortsNews) Send(name string, ports []driver.ListenPort) {
	n.mu.Lock()
	fn := n.fn
	n.mu.Unlock()
	if fn != nil {
		fn(name, ports)
	}
}
