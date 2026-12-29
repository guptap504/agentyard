package template

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/testkit"
)

// itHome is for a real machine, of this computer's kind: the other tests say
// another.
func itHome(t *testing.T) string {
	was := layer.GuestArch
	t.Cleanup(func() { layer.GuestArch = was })
	layer.GuestArch = func() string { return runtime.GOARCH }
	return testkit.ITHome(t)
}

// TestITBuildDefault builds the built-in default template for real (about
// a minute), unless the shared IT home has it already
// (AGENTYARD_IT_REBUILD=1 forces a build), then checks an instance of it.
func TestITBuildDefault(t *testing.T) {
	testkit.RequireIT(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	home := itHome(t)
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
	tools[0].Via = "" // an agent's own machine has links there
	path, _, _ := layer.PathEnv(tools)
	argv := []string{"smolvm", "machine", "create", "--name", name, "--from", p.Template.Path, "-u", "agent", "--allow-host", "api.anthropic.com",
		"-v", filepath.Join(home, layer.Dir) + ":" + layer.Mount + ":ro", "-e", "PATH=" + path}
	if err := vm.Create(ctx, argv); err != nil {
		t.Fatal(err)
	}
	if err := vm.Start(ctx, name); err != nil {
		t.Fatal(err)
	}
	out, err := vm.Output(ctx, name, smolvm.ExecOpts{}, []string{"sh", "-c", `id -un; claude --version 2>&1 || { echo "PATH=$PATH"; ls -la /opt/layers /opt/layers/*; } 2>&1 | head -60; cat ` + Marker + `; ls -a ~ | grep -c claude || true`})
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

// TestITRefresh makes the default template a month old while a machine made
// from it runs. It's built anew, and that machine keeps its files and its
// own system, also over a stop and a start, and after what the old template
// left is gone; a new machine gets the new template.
func TestITRefresh(t *testing.T) {
	testkit.RequireIT(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	home := itHome(t)
	p := planIn(t, home)
	vm := smolvm.New(home)
	b := &Builder{VM: vm, Memory: sys.MemoryNow}
	if err := b.Build(ctx, p); err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	machine := func() string {
		t.Helper()
		n++
		name := fmt.Sprintf("smtest-refresh-%d-%d", os.Getpid(), n)
		t.Cleanup(func() { vm.Delete(context.Background(), name) })
		must(vm.Create(ctx, []string{"smolvm", "machine", "create", "--name", name, "--from", p.Path, "-u", "agent", "--mem", "512"}))
		must(vm.Start(ctx, name))
		return name
	}
	sh := func(name, script string) string {
		t.Helper()
		out, err := vm.Output(ctx, name, smolvm.ExecOpts{}, []string{"sh", "-c", script})
		must(err)
		return strings.TrimSpace(string(out))
	}
	const built = "grep ^built= " + Marker
	lg := slog.New(slog.NewTextHandler(t.Output(), nil))
	refresh := func(by *Builder) {
		t.Helper()
		start := time.Now()
		Refresh(ctx, []InUse{{p, by}}, time.Now(), lg)
		t.Logf("took %s", time.Since(start).Round(time.Second))
	}
	seeds := func() []smolvm.Seed {
		s, err := smolvm.Seeds(smolvm.CacheDir())
		must(err)
		return s
	}

	one := machine()
	first := sh(one, built)
	sh(one, "echo mine > ~/keep; sync")
	refresh(b) // young: only notes the seed
	before := seeds()

	at := time.Now().Add(-month)
	must(os.Chtimes(p.Path, at, at))
	must(vm.Stop(ctx, one)) // one that smolvm hashed as it was; started again below
	must(vm.Start(ctx, one))
	refresh(&Builder{VM: failingPack{vm}})
	if at2, _ := modTime(p.Path); !at2.Equal(at) && at2.Sub(at).Abs() > time.Second {
		t.Fatal("a failed build replaced the template")
	}
	os.Remove(filepath.Join(filepath.Dir(p.Path), "."+p.Hash+".failed"))
	refresh(b)
	if at, _ := modTime(p.Path); time.Since(at) > 10*time.Minute {
		t.Fatal("not built anew")
	}
	kept := func() {
		t.Helper()
		if got := sh(one, "cat ~/keep; "+built); got != "mine\n"+first {
			t.Fatalf("the running machine has %q, not its file and %q", got, first)
		}
	}
	kept()
	must(vm.Stop(ctx, one))
	refresh(b) // drops the old one's seed
	t.Logf("seeds before %v, after %v", before, seeds())
	must(vm.Start(ctx, one))
	kept()
	must(vm.Stop(ctx, one))

	two := machine()
	if second := sh(two, built); second == first || second == "" {
		t.Fatalf("a new machine is from the old template: %q", second)
	} else {
		t.Logf("%s → %s", first, second)
	}
	for _, m := range []string{one, two} {
		must(vm.Delete(ctx, m))
	}
}

// failingPack is a smolvm whose pack fails.
type failingPack struct{ *smolvm.CLI }

func (f failingPack) CommandLines(ctx context.Context, argv []string, line func(string)) ([]byte, error) {
	if isCmd(argv, "pack", "create") {
		return nil, errors.New("no pack today")
	}
	return f.CLI.CommandLines(ctx, argv, line)
}

// planIn is the default template, alone, in home.
func planIn(t *testing.T, home string) spec.TemplatePlan {
	t.Helper()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+t.TempDir()+", memory: 1024 }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(m, "a")
	if err != nil {
		t.Fatal(err)
	}
	pl, err := spec.PlanSpawn(s, spec.Env{Dir: home})
	if err != nil {
		t.Fatal(err)
	}
	pl.Template.Layers = nil
	return pl.Template
}
