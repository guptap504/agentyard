package control

import (
	"context"
	"fmt"
)

// MethodMachineShells is for a machine's own shells, which are no agent's:
// MachineShellsParams → MachineShells (a MachineSheller daemon only). Only the
// user asks: here, or on the machine they work at, which dials this one.
const MethodMachineShells = "machine_shells"

// MachineShellsParams.Action.
const (
	ShellsList  = "list"
	ShellsOpen  = "open"  // one more
	ShellsClose = "close" // Window, ending what runs in it
)

// MachineShellsParams is one call about the shells of a machine.
type MachineShellsParams struct {
	Action string `json:"action"`
	Host   string `json:"host,omitempty"` // the machine ("": this one)
	Window string `json:"window,omitempty"`
}

// MachineShells are a machine's shells after the call, in the order they were
// opened: windows of one session on its Rex server. Nothing of what's on
// their screens is in it.
type MachineShells struct {
	Host      string         `json:"host,omitempty"` // as it was asked for
	RexServer string         `json:"rex_server,omitempty"`
	Session   string         `json:"session,omitempty"`
	SessionID string         `json:"session_id,omitempty"` // "" while there are none
	Shells    []MachineShell `json:"shells"`
	Opened    string         `json:"opened,omitempty"` // the window of the new one
}

// MachineShell is one of them.
type MachineShell struct {
	Window string `json:"window"`
	Label  string `json:"label"` // "shell", "shell 2"
	// Program is what runs in front of the shell, "" for nothing. Dir is the
	// folder it's in, "" in the user's home and where that can't be told.
	Program string `json:"program,omitempty"`
	Dir     string `json:"dir,omitempty"`
}

// MachineSheller is a daemon that has them.
type MachineSheller interface {
	MachineShells(ctx context.Context, p MachineShellsParams) (MachineShells, error)
}

func handleMachineShells(ctx context.Context, d Daemon, decode func(any) error) (any, error) {
	s, ok := d.(MachineSheller)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", MethodMachineShells)
	}
	var p MachineShellsParams
	if err := decode(&p); err != nil {
		return nil, err
	}
	return s.MachineShells(ctx, p)
}

// MachineShells runs a machine_shells call. An older daemon says "unknown
// method machine_shells".
func (c *Client) MachineShells(ctx context.Context, p MachineShellsParams) (MachineShells, error) {
	var r MachineShells
	err := c.call(ctx, MethodMachineShells, p, &r)
	return r, err
}
