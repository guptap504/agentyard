package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/container"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/versions"
)

// testInstallOverTheLink: b's user installs a coding agent there from a, sees
// how far it is, and removes it.
func testInstallOverTheLink(t *testing.T, ctx context.Context, a, b *Daemon) {
	was := b.versions
	defer func() { b.versions = was }()
	name := harness.DefaultName()
	defer func() { harness.Use(name, ""); harness.Keep(name, false) }()
	var here atomic.Bool
	going := make(chan struct{})
	b.versions = versions.New(versions.Config{Home: t.TempDir(), Log: b.log,
		Agents: func() map[string][]string { return nil },
		Can:    func() map[string]versions.Have { return map[string]versions.Have{name: {Here: here.Load()}} },
		First: func(_ context.Context, rep *progress.Reporter, _ string) (bool, error) {
			rep.Info(name, "downloading it", nil)
			<-going
			here.Store(true)
			return true, nil
		},
		Remove: func(context.Context, string) error { here.Store(false); return nil },
	})
	on := func() control.MachineInfo {
		t.Helper()
		mi, err := a.Machine(ctx, control.MachineParams{Host: "b"})
		if err != nil {
			t.Fatal(err)
		}
		return mi
	}
	if mi := on(); len(mi.Versions) != 0 || len(mi.Available) != 1 || mi.Available[0].State != versions.Absent || len(mi.Available[0].Choices) == 0 {
		t.Fatalf("b can have: %+v %+v", mi.Versions, mi.Available)
	}
	p := control.VersionsParams{Host: "b", Harness: name}
	// Whoever asks may go away meanwhile.
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if err := a.InstallVersion(short, p); err == nil {
		t.Error("installed before it was")
	}
	if mi := on(); len(mi.Available) != 1 || mi.Available[0].Doing != "downloading it" || mi.Available[0].State != versions.Checking {
		t.Errorf("under way: %+v", mi.Available)
	}
	if err := a.InstallVersion(ctx, p); err == nil || !strings.Contains(err.Error(), "being installed already") {
		t.Errorf("asked again: %v", err)
	}
	close(going)
	waitUntil(t, "it's installed", 10*time.Second, func() bool { return len(on().Versions) == 1 })
	if mi := on(); !mi.Versions[0].Removable || len(mi.Available) != 0 {
		t.Errorf("installed: %+v %+v", mi.Versions, mi.Available)
	}
	if err := a.RemoveVersion(ctx, p); err != nil {
		t.Error(err)
	}
	if mi := on(); len(mi.Versions) != 0 || len(mi.Available) != 1 || mi.Available[0].State != versions.Absent {
		t.Errorf("removed: %+v %+v", mi.Versions, mi.Available)
	}
	if err := a.InstallVersion(ctx, control.VersionsParams{Host: "nowhere", Harness: name}); err == nil {
		t.Error("installed on a host mesh.yaml doesn't have")
	}
}

// What a machine can have goes by the isolation that runs on it.
func TestCanHave(t *testing.T) {
	home := t.TempDir()
	d := &Daemon{o: Options{Dir: home, UserHome: home}, ctx: t.Context()}
	so := setup.Options{Home: home, User: home}
	can := func(m setup.Manifest, vm bool, ctr *container.CLI) []string {
		if d.vmTool = nil; vm {
			d.vmTool = func(context.Context, *progress.Reporter) (string, error) { return "", errors.New("unused") }
		}
		var out []string
		for name, have := range d.canHave(m, so, devTools{so, ctr}) {
			if _, ok := harness.Get(name); ok {
				continue
			}
			if have.Here {
				name += " here"
			}
			if have.Setup {
				name += " by setup"
			}
			out = append(out, name)
		}
		slices.Sort(out)
		return out
	}
	alone := setup.Manifest{Sandbox: setup.SandboxNone}
	all := d.canHave(alone, so, devTools{so, nil})
	for _, a := range harness.All() {
		if _, ok := all[a.Info().Name]; ok != harness.Runs(a, spec.IsolationNone) {
			t.Errorf("without a sandbox, %s: %v", a.Info().Name, ok)
		}
	}
	if got := can(alone, false, nil); len(got) != 0 {
		t.Errorf("without a sandbox: %v", got)
	}
	if got := can(setup.Manifest{Sandbox: setup.SandboxSmolvm}, true, nil); !slices.Equal(got, []string{"smolvm"}) {
		t.Errorf("with microVMs: %v", got)
	}
	ready := &setup.Container{Engine: "docker", CLI: "cli.js", Node: "node"}
	gv := &setup.GVisor{Runsc: "runsc"}
	if got := can(setup.Manifest{Sandbox: setup.SandboxGVisor, GVisor: gv, Container: ready}, false, &container.CLI{}); !slices.Equal(got, []string{setup.Devcontainer + " here by setup", spec.GVisorTool + " here by setup"}) {
		t.Errorf("with gVisor and an engine: %v", got)
	}
}

// smolvm stays while there's a template: clean needs it for what's left.
func TestSmolvmStaysWithTemplates(t *testing.T) {
	home := t.TempDir()
	d := &Daemon{o: Options{Dir: home}}
	os.MkdirAll(filepath.Join(home, "templates"), 0o755)
	os.WriteFile(filepath.Join(home, "templates", "x.smolmachine"), nil, 0o600)
	if err := d.dropSmolvm(t.Context(), setup.Options{Home: home}); err == nil || !strings.Contains(err.Error(), "still here") {
		t.Error(err)
	}
}
