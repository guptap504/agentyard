package smolvm

import (
	"context"
	"log/slog"
	"net"
	"os/exec"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/proc"
	"github.com/guptap504/agentyard/internal/relay"
	"github.com/guptap504/agentyard/internal/spec"
)

// Ports is the VM driver with a ports relay in every running VM
// (driver.SandboxPorts): `smolvm machine exec -i -u root <vm> agentyard
// guest relay --ports`, with yamux on its stdio, tells the daemon what
// listens in the VM and dials a port there for a forward the user opens.
// The VM isn't changed: smolvm publishes ports only at create (-p), so
// without the relay a port that isn't in the agent's ports setting can't
// be reached at all. It's restarted with backoff while the VM runs, and
// brought back by the first look at a running VM after a daemon restart.
// The same relay carries what the daemon answers for an agent's harness
// (Answers), on the VM's own loopback.
type Ports struct {
	*CLI
	Log *slog.Logger
	Ctx context.Context // bounds the relays (the daemon's lifetime)
	// Answers is what the daemon answers for harnesses in VMs (nil:
	// nothing).
	Answers Answers

	once   sync.Once
	relays *relay.Supervisor
	news   relay.PortsNews

	mu      sync.Mutex
	watched map[string]*relay.Proc // the relay each VM's denials are watched with
}

// Answers serves harnesses' requests to harness.GuestAnswerURL, by VM.
type Answers interface {
	// Wanted reports whether vm's harness needs them.
	Wanted(vm string) bool
	// Serve serves one connection from vm, and closes it.
	Serve(vm string, c net.Conn)
}

// relayWait is how long a start waits for the relay an agent's harness
// needs: it asks as soon as it's up.
const relayWait = 20 * time.Second

var (
	_ driver.VM           = (*Ports)(nil)
	_ driver.SandboxPorts = (*Ports)(nil)
	_ driver.RelayWaiter  = (*Ports)(nil)
)

func (p *Ports) sup() *relay.Supervisor {
	p.once.Do(func() {
		p.relays = &relay.Supervisor{
			Cmd: func(ctx context.Context, cfg spec.Relay) *exec.Cmd {
				return proc.CommandContext(ctx, p.bin(), "machine", "exec", "-i", "--name", cfg.Container, "-u", "root", "--",
					spec.GuestMount+"/agentyard", "guest", "relay", "--ports")
			},
			Running: func(ctx context.Context, name string) bool {
				m, err := p.CLI.Machine(ctx, name)
				return err == nil && m.Running
			},
			// The relay's name is the VM's: it needs nothing else.
			Config:  func(vm string) (spec.Relay, error) { return spec.Relay{Container: vm}, nil },
			OnPorts: p.news.Send,
			Answer:  p.answer(),
			Log:     p.Log, Ctx: p.Ctx,
		}
	})
	return p.relays
}

// ensure starts vm's relay if it has none, and with it the log of what its
// egress policy refuses.
func (p *Ports) ensure(vm string) *relay.Proc {
	r := p.sup().Ensure(vm, vm)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.watched[vm] != r {
		if p.watched == nil {
			p.watched = map[string]*relay.Proc{}
		}
		p.watched[vm] = r
		go p.watchDenials(p.Ctx, vm, r.Done())
	}
	return r
}

func (p *Ports) answer() func(string, net.Conn) {
	if p.Answers == nil {
		return nil
	}
	return p.Answers.Serve
}

// WaitRelay returns once vm's relay listens inside, if its harness needs
// it to (driver.RelayWaiter).
func (p *Ports) WaitRelay(ctx context.Context, vm string) error {
	if p.Answers == nil || !p.Answers.Wanted(vm) {
		return nil
	}
	return p.ensure(vm).Wait(ctx, vm, relayWait)
}

// OnPorts sets what takes the VMs' news of what listens in them.
func (p *Ports) OnPorts(fn func(vm string, ports []driver.ListenPort)) { p.news.Set(fn) }

// DialPort connects to 127.0.0.1:port in the running VM.
func (p *Ports) DialPort(ctx context.Context, vm string, port int) (net.Conn, error) {
	p.ensure(vm)
	return p.sup().Dial(ctx, vm, port)
}

// Machine looks the VM up, and makes sure a running one has its relay.
func (p *Ports) Machine(ctx context.Context, name string) (driver.Machine, error) {
	m, err := p.CLI.Machine(ctx, name)
	if err == nil && m.Running {
		p.ensure(name)
	}
	return m, err
}

// Start starts the VM and its relay.
func (p *Ports) Start(ctx context.Context, name string) error {
	if err := p.CLI.Start(ctx, name); err != nil {
		return err
	}
	p.ensure(name)
	return nil
}

// Stop ends the VM's relay, then the VM.
func (p *Ports) Stop(ctx context.Context, name string) error {
	p.sup().Stop(name)
	return p.CLI.Stop(ctx, name)
}

// Delete ends the VM's relay, then deletes the VM.
func (p *Ports) Delete(ctx context.Context, name string) error {
	p.sup().Stop(name)
	return p.CLI.Delete(ctx, name)
}
