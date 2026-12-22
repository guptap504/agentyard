package smolvm

import (
	"context"
	"log/slog"
	"net"
	"os/exec"
	"sync"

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
type Ports struct {
	*CLI
	Log *slog.Logger
	Ctx context.Context // bounds the relays (the daemon's lifetime)

	once   sync.Once
	relays *relay.Supervisor
	news   relay.PortsNews
}

var (
	_ driver.VM           = (*Ports)(nil)
	_ driver.SandboxPorts = (*Ports)(nil)
)

func (p *Ports) sup() *relay.Supervisor {
	p.once.Do(func() {
		p.relays = &relay.Supervisor{
			Cmd: func(ctx context.Context, cfg spec.Relay) *exec.Cmd {
				return proc.CommandContext(ctx, p.bin(), "machine", "exec", "-i", "--name", cfg.Container, "-u", "root", "--",
					spec.GuestMount+"/agentyard", "guest", "relay", "--ports")
			},
			Probe: func(context.Context, spec.Relay) error { return nil },
			Running: func(ctx context.Context, name string) bool {
				m, err := p.CLI.Machine(ctx, name)
				return err == nil && m.Running
			},
			// The relay's name is the VM's: it needs nothing else.
			Config:  func(vm string) (spec.Relay, error) { return spec.Relay{Container: vm}, nil },
			OnPorts: p.news.Send,
			Log:     p.Log, Ctx: p.Ctx,
		}
	})
	return p.relays
}

// OnPorts sets what takes the VMs' news of what listens in them.
func (p *Ports) OnPorts(fn func(vm string, ports []driver.ListenPort)) { p.news.Set(fn) }

// DialPort connects to 127.0.0.1:port in the running VM.
func (p *Ports) DialPort(ctx context.Context, vm string, port int) (net.Conn, error) {
	p.sup().Ensure(vm, vm)
	return p.sup().Dial(ctx, vm, port)
}

// Machine looks the VM up, and makes sure a running one has its relay.
func (p *Ports) Machine(ctx context.Context, name string) (driver.Machine, error) {
	m, err := p.CLI.Machine(ctx, name)
	if err == nil && m.Running {
		p.sup().Ensure(name, name)
	}
	return m, err
}

// Start starts the VM and its relay.
func (p *Ports) Start(ctx context.Context, name string) error {
	if err := p.CLI.Start(ctx, name); err != nil {
		return err
	}
	p.sup().Ensure(name, name)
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
