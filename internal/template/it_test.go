package template

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/testkit"
)

// TestITBuildDefault builds the built-in default template for real (about
// a minute), unless the shared IT home has it already
// (AGENTYARD_IT_REBUILD=1 forces a build), then checks an instance of it.
func TestITBuildDefault(t *testing.T) {
	testkit.RequireIT(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	home := testkit.ITHome(t)
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  smtest-a-tpl: { path: "+t.TempDir()+" }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(m, "smtest-a-tpl")
	if err != nil {
		t.Fatal(err)
	}
	p, err := spec.PlanSpawn(s, spec.Env{Dir: home})
	if err != nil {
		t.Fatal(err)
	}
	vm := smolvm.New(home)
	b := &Builder{VM: vm, OnProgress: func(p Progress) { t.Logf("building %s: step %d/%d %s", p.Hash, p.Step, p.Of, p.What) }}
	if os.Getenv("AGENTYARD_IT_REBUILD") == "1" {
		os.Remove(p.Template.Path)
	}
	if ok, _ := b.Have(ctx, p.Template); ok {
		t.Logf("template %s already built; AGENTYARD_IT_REBUILD=1 rebuilds it", p.Template.Hash)
	} else {
		start := time.Now()
		if err := b.Build(ctx, p.Template); err != nil {
			t.Fatal(err)
		}
		fi, _ := os.Stat(p.Template.Path)
		t.Logf("built %s in %s (%d MB)", p.Template.Path, time.Since(start).Round(time.Second), fi.Size()>>20)
	}
	if ok, err := b.Have(ctx, p.Template); !ok || err != nil {
		t.Fatalf("no template: %v", err)
	}

	// An instance of it, with the shared layers, has the harness, the agent
	// user, and no login.
	name := fmt.Sprintf("smtest-a-tpl-%d", os.Getpid())
	t.Cleanup(func() { vm.Delete(context.Background(), name) })
	tools, err := s.ToolLayers() // the harness is one, mounted
	if err != nil {
		t.Fatal(err)
	}
	path, _, _ := layer.PathEnv(tools)
	argv := []string{"smolvm", "machine", "create", "--name", name, "--from", p.Template.Path, "-u", "agent", "--allow-host", "api.anthropic.com",
		"-v", filepath.Join(home, layer.Dir) + ":" + layer.Mount + ":ro", "-e", "PATH=" + path}
	if err := vm.Create(ctx, argv); err != nil {
		t.Fatal(err)
	}
	if err := vm.Start(ctx, name); err != nil {
		t.Fatal(err)
	}
	out, err := vm.Output(ctx, name, smolvm.ExecOpts{}, []string{"sh", "-c", `id -un; claude --version; cat ` + Marker + `; ls -a ~ | grep -c claude || true`})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	t.Logf("instance: %q", lines)
	if len(lines) < 3 || lines[0] != "agent" || !strings.Contains(lines[1], s.Toolchain.HarnessVersion) || !strings.HasPrefix(lines[2], "harness=") {
		t.Errorf("instance = %q", lines)
	}
	if last := lines[len(lines)-1]; last != "0" {
		t.Errorf("the template has %s ~/.claude* entries", last)
	}
}
