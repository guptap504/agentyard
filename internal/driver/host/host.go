// Package host is the backend for machines with no sandbox: the agent runs
// on the host itself, as the user, without isolation (setup's
// SandboxNone). It fills the broker's VM, Templates and Harness slots so
// the spawn path stays one path: there's no VM to make (it always
// "exists" and runs), no template to build (the machine's own toolchain),
// and the harness config is written as the plan rendered it.
package host

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/smolmesh/smolmesh/internal/driver"
	"github.com/smolmesh/smolmesh/internal/spec"
)

// Name is the one "machine" every unisolated agent runs on.
const Name = spec.HostMachine

// VM is the host as an always-running machine.
type VM struct{}

var _ driver.VM = VM{}

func (VM) Machine(_ context.Context, name string) (driver.Machine, error) {
	return driver.Machine{Name: name, Exists: true, Running: true}, nil
}

func (VM) Create(context.Context, []string) error { return nil }
func (VM) Start(context.Context, string) error    { return nil }
func (VM) Stop(context.Context, string) error     { return nil }
func (VM) Delete(context.Context, string) error   { return nil }

// Exec runs argv on the host (the broker writes badges to the harness's
// tty with it).
func (VM) Exec(ctx context.Context, _ string, argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, out)
	}
	return nil
}

// Templates has nothing to build: the machine's own toolchain is used.
type Templates struct{}

var _ driver.Templates = Templates{}

func (Templates) Have(context.Context, spec.TemplatePlan) (bool, error) { return true, nil }
func (Templates) Build(context.Context, spec.TemplatePlan) error        { return nil }

// Harness writes the plan's rendered files as they are (private to the
// user). The harness uses this account's own login, so there are no
// credentials to project.
type Harness struct{}

var _ driver.Harness = Harness{}

func (Harness) Render(_ context.Context, _ *spec.Spec, p *spec.Plan, _ bool) error {
	for _, f := range p.Render {
		if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
			return err
		}
		tmp := f.Path + ".new"
		if err := os.WriteFile(tmp, []byte(f.Content), 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmp, f.Path); err != nil {
			return err
		}
	}
	return nil
}
