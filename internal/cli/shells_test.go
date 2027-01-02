package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/ui"
)

// shelling is a daemon that has a machine's own shells, or is too old.
type shelling struct {
	controlDaemon
	err error
}

func (d *shelling) MachineShells(_ context.Context, p control.MachineShellsParams) (control.MachineShells, error) {
	return control.MachineShells{Host: p.Host}, d.err
}

func TestMachineShellsOfTheDaemon(t *testing.T) {
	ask := func(src registry.Source, dial error) error {
		env := testEnv(t, t.TempDir(), t.TempDir(), func(context.Context, string) (registry.Source, error) { return src, dial })
		_, err := (&uiBackend{env: env}).MachineShells(t.Context(), control.MachineShellsParams{Action: control.ShellsList})
		return err
	}
	if err := ask(&shelling{}, nil); err != nil {
		t.Error(err)
	}
	for name, src := range map[string]registry.Source{"without them": &controlDaemon{}, "that says so": &shelling{err: errors.New("unknown method machine_shells")}} {
		if err := ask(src, nil); err != ui.ErrOlderShells {
			t.Errorf("a daemon %s: %v", name, err)
		}
	}
	if err := ask(nil, registry.ErrNoDaemon); err == nil || errors.Is(err, registry.ErrNoDaemon) {
		t.Errorf("none: %v", err)
	}
}

func TestShellsWay(t *testing.T) {
	r := control.MachineShells{RexServer: "unix:///r", Session: "s", SessionID: "id"}
	if w := ShellsWay(r); w.Addr != "unix:///r" || w.SessionID != "id" || w.host != "" {
		t.Errorf("here: %+v", w)
	}
	r.Host = "b"
	if w := ShellsWay(r); w.host != "b" || w.remote != "unix:///r" {
		t.Errorf("on b: %+v", w)
	}
}
