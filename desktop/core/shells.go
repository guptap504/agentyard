package core

import (
	"time"

	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/control"
)

// A machine's own shells, which are no agent's: the user's alone. host is the
// machine, "" for this computer. The calls block, over a link for as long as
// that takes.

type (
	MachineShells = control.MachineShells
	MachineShell  = control.MachineShell
)

func (c *Core) MachineShells(host string) (MachineShells, error) {
	return c.machineShells(control.MachineShellsParams{Action: control.ShellsList, Host: host})
}

// OpenMachineShell opens one more (Opened).
func (c *Core) OpenMachineShell(host string) (MachineShells, error) {
	return c.machineShells(control.MachineShellsParams{Action: control.ShellsOpen, Host: host})
}

// CloseMachineShell ends one, with what runs in it.
func (c *Core) CloseMachineShell(host, window string) (MachineShells, error) {
	return c.machineShells(control.MachineShellsParams{Action: control.ShellsClose, Host: host, Window: window})
}

func (c *Core) machineShells(p control.MachineShellsParams) (MachineShells, error) {
	ctx, cancel := c.call(time.Minute)
	defer cancel()
	r, err := c.b.MachineShells(ctx, p)
	if err != nil {
		return r, err
	}
	r.Host = p.Host
	if r.SessionID != "" {
		c.mu.Lock()
		c.shells[p.Host] = r
		c.mu.Unlock()
	}
	return r, nil
}

// MachineShellAttach says where a machine's shell is, for a terminal on it.
// What's typed there is told to nobody.
func (c *Core) MachineShellAttach(host, window string) (Attach, error) {
	c.mu.Lock()
	r := c.shells[host]
	c.mu.Unlock()
	ctx, cancel := c.call(20 * time.Second)
	defer cancel()
	t, err := c.gui.ShellsTarget(ctx, r)
	if err != nil {
		return Attach{}, err
	}
	return Attach{Window: window, Addr: t.Addr, SessionID: t.SessionID, Session: t.Session, Version: cli.Version}, nil
}
