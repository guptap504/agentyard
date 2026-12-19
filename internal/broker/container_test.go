package broker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smolmesh/smolmesh/internal/driver/fake"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/spec"
)

// fakeEngine is a container engine whose create reads the
// devcontainer.json the broker wrote, as devcontainer up does: the
// container's name and labels are in its runArgs.
type fakeEngine struct{ *fake.VM }

func (e fakeEngine) Create(ctx context.Context, argv []string) error {
	b, err := os.ReadFile(flagValue(argv, "--config"))
	if err != nil {
		return err
	}
	var dc struct{ RunArgs []string }
	if err := json.Unmarshal(b, &dc); err != nil {
		return err
	}
	return e.VM.Create(ctx, append(argv[:2:2], dc.RunArgs...))
}

func withContainers(vm *fake.VM, tpl *fake.Templates, hn *fake.Harness) option {
	return func(_ *harness, c *Config) {
		c.Container, c.ContainerTemplates, c.ContainerHarness = fakeEngine{vm}, tpl, hn
		c.ContainerEnv = &spec.ContainerEnv{Engine: "/usr/bin/docker"}
	}
}

// A dev container agent is built, made, started and rendered by the
// container driver, never smolvm; its devcontainer.json is written first,
// and a second start reuses the container.
func TestDevcontainerAgentRunsOnTheContainerDriver(t *testing.T) {
	var log eventLog
	ctr, tpl, hn := fake.NewVM(), fake.NewTemplates(), &fake.Harness{}
	h := newHarness(t, withEvents(&log), withContainers(ctr, tpl, hn),
		withMesh(strings.Replace(testMesh, "backend:  { path: $ROOT/backend", "backend:  { isolation: devcontainer, path: $ROOT/backend", 1)))
	s := h.b.specOf("backend")
	tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	h.up("backend")
	if c := h.vm.Calls(); len(c) != 0 {
		t.Errorf("smolvm calls for a dev container agent: %v", c)
	}
	creates := ctr.Creates()
	if len(creates) != 1 || creates[0][0] != "devcontainer" {
		t.Fatalf("container creates: %v", creates)
	}
	cfg := filepath.Join(h.dir, "containers", "backend", "devcontainer.json")
	if b, err := os.ReadFile(cfg); err != nil || !strings.Contains(string(b), `"--network=none"`) {
		t.Errorf("devcontainer.json: %v %s", err, b)
	}
	if r := hn.Renders(); len(r) == 0 {
		t.Error("the container harness didn't render")
	}
	ls := h.rex.Launches()
	if launch := strings.Join(ls[len(ls)-1].Argv, " "); !strings.Contains(launch, "/usr/bin/docker exec -it -u agent") {
		t.Errorf("launch: %s", launch)
	}
	evs := log.take("backend")
	if e := find(t, evs, progress.StepVM, progress.Info); !strings.Contains(e.Msg, "mounts: ") || !strings.Contains(e.Msg, ":/workspace") {
		t.Errorf("mounts: %q", e.Msg)
	}

	// Stopped and started again: the same container, not a new one.
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	h.up("backend")
	if n := len(ctr.Creates()); n != 1 {
		t.Errorf("a second start recreated the container (%d creates)", n)
	}
	if c := h.vm.Calls(); len(c) != 0 {
		t.Errorf("smolvm calls: %v", c)
	}
}

// Without an engine, a dev container agent doesn't start, and says why.
func TestDevcontainerWithoutAnEngineSaysSo(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log), withMesh(strings.Replace(testMesh, "backend:  { path: $ROOT/backend", "backend:  { isolation: devcontainer, path: $ROOT/backend", 1)))
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	waitFor(t, func() bool { return len(failures(log.all())) > 0 })
	for _, e := range failures(log.all()) {
		if !strings.Contains(e.Msg, "isolation: devcontainer can't run here: it needs Docker or Podman") || strings.Contains(e.Msg, "this machine has none") {
			t.Errorf("the failure: %q", e.Msg)
		}
	}
	if c := h.vm.Calls(); len(c) != 0 {
		t.Errorf("it fell back to a VM: %v", c)
	}
}

func failures(evs []progress.Event) []progress.Event {
	var out []progress.Event
	for _, e := range evs {
		if e.Status == progress.Fail {
			out = append(out, e)
		}
	}
	return out
}
