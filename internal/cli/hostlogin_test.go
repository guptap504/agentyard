package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/setup"
)

// loginDaemon runs, and says what machine is asked of it.
type loginDaemon struct {
	registry.Source
	machine control.MachineInfo
}

func (d loginDaemon) Status(context.Context) (control.Status, error) {
	return control.Status{Daemon: &control.DaemonInfo{}}, nil
}

func (d loginDaemon) Machine(context.Context, string) (control.MachineInfo, error) {
	return d.machine, nil
}

// A daemon that hasn't looked for a login doesn't make it one that's
// reused; asked about the machine, it looks.
func TestHostLoginNotCheckedYet(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "runtime"), 0o755)
	if err := os.WriteFile(config.MeshFile(home), []byte("agents: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := loginDaemon{}
	b := newUIBackend(Env{Getenv: func(k string) string {
		if k == "AGENTYARD_HOME" {
			return home
		}
		return ""
	}, UserHome: t.TempDir(), Dial: func(context.Context, string) (registry.Source, error) { return d, nil }})
	ctx, man := context.Background(), setup.Manifest{Sandbox: setup.SandboxSmolvm}
	if l := b.hostLogin(ctx, man); l.Known || l.Here || l.Detail == "" {
		t.Errorf("before it looked: %+v", l)
	}
	if !b.selfCanForward(ctx) {
		t.Error("a login that isn't known yet is ruled out")
	}
	for _, want := range []control.HarnessLogin{{Here: true, Detail: "reused: a login"}, {Detail: "none yet", More: "/some/path"}} {
		want.Harness = loginHarness().Info().Name
		if l := defaultLogin([]control.HarnessLogin{{Harness: "other"}, want}); l == nil || !l.Known || l.Here != want.Here || l.Detail != want.Detail || l.More != want.More {
			t.Errorf("after: %+v, want %+v", l, want)
		}
	}
}
