package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

// A folder that's already a project can't be added again from any path:
// the app's dialog, an orchestrator's (and MCP's) agentyard_add_project.
func TestAddUsedFolderRefused(t *testing.T) {
	f := newFixture(t)
	f.env.StartDaemon = nil
	ctx := context.Background()
	b := newUIBackend(f.env)
	if _, err := b.PlanAdd(ctx, ui.AddRequest{Path: "~/code/backend", Name: "other"}); err == nil || !strings.Contains(err.Error(), "already project backend's folder") {
		t.Errorf("app: %v", err)
	}
	if _, err := (orchAdmin{b: b}).AddProject(ctx, wire.AddProjectParams{Path: "~/code/backend"}); err == nil || !strings.Contains(err.Error(), "already project backend's folder") {
		t.Errorf("orchestrator/MCP: %v", err)
	}
}

// Two agentyard homes on one machine may have agents of the same name:
// each home's VMs start with its own prefix (the default home's with
// none), so neither takes the other's. Nothing refuses the name, and
// status warns about nothing.
func TestNameSharedAcrossHomes(t *testing.T) {
	f := newFixture(t)
	f.env.StartDaemon = nil
	ctx := context.Background()
	other := filepath.Join(f.home, "work", ".agentyard")
	if err := os.MkdirAll(filepath.Join(f.home, "code", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	mesh := "projects:\n  api: { path: ~/code/api }\norchestrator:\n  boss: { coordinates: [api] }\n"
	if err := os.WriteFile(config.MeshFile(other), []byte(mesh), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.RegisterHome(f.home, other); err != nil {
		t.Fatal(err)
	}
	if code := f.run("add", "~/code/api"); code != 0 {
		t.Fatalf("a name another home has: exit %d %s", code, f.err)
	}
	b := newUIBackend(f.env)
	if err := b.AddOrchestrator(ctx, ui.OrchestratorRequest{Name: "boss", Coordinates: []string{"backend"}}); err != nil {
		t.Errorf("an orchestrator's name another home has: %v", err)
	}

	here, err := f.env.loadMesh()
	if err != nil {
		t.Fatal(err)
	}
	there, err := config.LoadMesh(config.MeshFile(other), f.home)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := spec.Resolve(here, "api")
	o, _ := spec.Resolve(there, "api")
	if a.VMName() != "api-agent" || o.VMName() == a.VMName() || !strings.HasPrefix(o.VMName(), "ay") || !strings.HasSuffix(o.VMName(), "-api-agent") {
		t.Errorf("VMs: default home %q, the other %q", a.VMName(), o.VMName())
	}
	if f.env.agentVM("api") != a.VMName() {
		t.Errorf("the CLI's name for it: %q", f.env.agentVM("api"))
	}

	f.out.Reset()
	f.run("status")
	if strings.Contains(f.out.String(), "warning: api") {
		t.Errorf("status warns:\n%s", f.out)
	}
}

// clean in a home other than the default reads its VMs' names after its
// prefix: its own left-behind build VM and the VM of an agent it no longer
// has go, its agent's VM stays, and the default home's VM of an agent of
// the same name isn't its own.
func TestCleanPrefixedHome(t *testing.T) {
	f := newFixture(t)
	other := filepath.Join(f.home, "work", ".agentyard")
	os.MkdirAll(filepath.Join(f.home, "code", "api"), 0o755)
	os.MkdirAll(other, 0o755)
	if err := os.WriteFile(config.MeshFile(other), []byte("projects:\n  api: { path: ~/code/api }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.env.Getenv = func(k string) string { return map[string]string{"AGENTYARD_HOME": other}[k] }
	vms := &fakeVMs{}
	f.env.Smolvm, f.env.SmolvmCache, f.env.Size = vms, filepath.Join(t.TempDir(), "smolvm"), disk.Apparent
	f.env.Free = func(string) (int64, error) { return 30 * disk.GB, nil }
	pre, id := spec.VMPrefix(other, f.home), spec.HomeID(other)
	build := filepath.Join(other, "templates", "build", buildHash)
	os.MkdirAll(build, 0o755)
	vms.ms = []smolvm.MachineInfo{
		{Name: pre + "api-agent", State: "stopped", Labels: map[string]string{spec.LabelAgent: "api", spec.LabelHome: id}},
		{Name: pre + "old-agent", State: "stopped", Labels: map[string]string{spec.LabelAgent: "old", spec.LabelHome: id}},
		{Name: pre + "agentyard-build-" + buildHash, State: "stopped", Folders: []smolvm.Folder{{Host: build, Guest: "/agentyard-build", Mode: "ro"}}},
		{Name: "api-agent", State: "stopped", Labels: map[string]string{spec.LabelAgent: "api", spec.LabelHome: spec.HomeID(filepath.Join(f.home, ".agentyard"))}},
	}
	if code := f.run("clean", "--yes"); code != 0 {
		t.Fatalf("clean --yes: exit %d: %s%s", code, f.out, f.err)
	}
	slices.Sort(vms.deleted)
	if want := []string{pre + "agentyard-build-" + buildHash, pre + "old-agent"}; !slices.Equal(vms.deleted, want) {
		t.Errorf("deleted %v, want %v\n%s", vms.deleted, want, f.out)
	}
}
