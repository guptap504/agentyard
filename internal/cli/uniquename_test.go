package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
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

// An agent's name must be unique on its machine, across agentyard homes:
// a new project or orchestrator can't take a name another home of this
// user has here, a name on another machine doesn't count, and a clash
// that's already there is warned about in status.
func TestNameUniqueOnTheMachine(t *testing.T) {
	f := newFixture(t)
	f.env.StartDaemon = nil
	ctx := context.Background()
	other := filepath.Join(f.home, "work", ".agentyard")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"api", "web", "ml"} {
		if err := os.MkdirAll(filepath.Join(f.home, "code", d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mesh := "projects:\n  api: { path: ~/code/api }\n  ml: { path: ~/ml, host: devbox }\nhosts:\n  devbox: ssh://me@devbox\norchestrator:\n  boss: { coordinates: [api] }\n"
	if err := os.WriteFile(config.MeshFile(other), []byte(mesh), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.RegisterHome(f.home, other); err != nil {
		t.Fatal(err)
	}

	want := "api is already an agent's name in another agentyard home on this machine (~/work/.agentyard), and an agent's name must be unique on its machine: both would run in a sandbox named api-agent"
	if code := f.run("add", "~/code/api"); code != 1 || !strings.Contains(f.err.String(), want) {
		t.Errorf("CLI: exit %d %q", code, f.err)
	}
	b := newUIBackend(f.env)
	if err := b.AddOrchestrator(ctx, ui.OrchestratorRequest{Name: "boss", Coordinates: []string{"backend"}}); err == nil || !strings.Contains(err.Error(), "boss is already an agent's name in another agentyard home") {
		t.Errorf("orchestrator: %v", err)
	}
	// ml is on devbox there, so it's free here; another name is too.
	if code := f.run("add", "~/code/ml"); code != 0 {
		t.Errorf("a name used on another machine: exit %d %s", code, f.err)
	}
	if code := f.run("add", "~/code/api", "--name", "api2"); code != 0 {
		t.Errorf("--name api2: exit %d %s", code, f.err)
	}
	// This home is listed now, so the other one sees its names.
	if h := config.AgentElsewhere(f.home, other, "backend"); h != f.env.dir() {
		t.Errorf("from the other home: %q", h)
	}

	// A clash made by hand (mesh.yaml) isn't refused, but status warns.
	mesh = "projects:\n  api: { path: ~/code/api }\n  backend: { path: ~/code/web }\n"
	if err := os.WriteFile(config.MeshFile(other), []byte(mesh), 0o600); err != nil {
		t.Fatal(err)
	}
	f.run("status")
	if !strings.Contains(f.out.String(), "warning: backend is also an agent's name in ~/work/.agentyard on this machine: both run in a sandbox named backend-agent, so only one of them can run at a time") {
		t.Errorf("status:\n%s", f.out)
	}
	if s := b.Snapshot(ctx); !strings.Contains(strings.Join(s.Warnings, "\n"), "backend is also an agent's name") {
		t.Errorf("app warnings: %v", s.Warnings)
	}
}
