package broker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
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

// fakeRunsc is the gVisor driver's create: the sandbox's name is its
// bundle dir's, and its labels are the bundle's annotations.
type fakeRunsc struct{ *fake.VM }

func (e fakeRunsc) Create(ctx context.Context, argv []string) error {
	dir, ok := spec.GVisorCreate(argv)
	if !ok {
		return errors.New("not a gvisor create")
	}
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return err
	}
	var cfg struct{ Annotations map[string]string }
	if err := json.Unmarshal(b, &cfg); err != nil {
		return err
	}
	vargv := []string{"gvisor", "create", "--name", filepath.Base(dir)}
	for k, v := range cfg.Annotations {
		vargv = append(vargv, "--label", k+"="+v)
	}
	return e.VM.Create(ctx, vargv)
}

func withGVisor(vm *fake.VM, tpl *fake.Templates, hn *fake.Harness, machine bool) option {
	return func(_ *harness, c *Config) {
		c.GVisor, c.GVisorTemplates, c.ContainerHarness = fakeRunsc{vm}, tpl, hn
		c.GVisorEnv = &spec.GVisorEnv{Runsc: "/opt/runsc", Root: "/opt/state"}
		if machine {
			c.Isolation = spec.IsolationGVisor
		}
	}
}

// On a machine whose sandbox is gVisor, agents run in it by default:
// made, started and rendered by the gVisor driver, never smolvm.
func TestGVisorAgentRunsOnTheGVisorDriver(t *testing.T) {
	var log eventLog
	gv, tpl, hn := fake.NewVM(), fake.NewTemplates(), &fake.Harness{}
	h := newHarness(t, withEvents(&log), withGVisor(gv, tpl, hn, true))
	s := h.b.specOf("backend")
	tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	h.up("backend")
	if c := h.vm.Calls(); len(c) != 0 {
		t.Errorf("smolvm calls for a gVisor agent: %v", c)
	}
	if n := len(gv.Creates()); n != 1 {
		t.Fatalf("gVisor creates: %d", n)
	}
	if _, err := os.Stat(filepath.Join(spec.GVisorDir(h.dir, "backend-agent"), "config.json")); err != nil {
		t.Errorf("no bundle: %v", err)
	}
	if r := hn.Renders(); len(r) == 0 {
		t.Error("the sandbox harness didn't render")
	}
	ls := h.rex.Launches()
	if launch := strings.Join(ls[len(ls)-1].Argv, " "); !strings.Contains(launch, "/opt/runsc --root /opt/state --rootless --ignore-cgroups exec") {
		t.Errorf("launch: %s", launch)
	}
	evs := log.take("backend")
	if e := find(t, evs, progress.StepVM, progress.Info); !strings.Contains(e.Msg, "mounts: ") {
		t.Errorf("mounts: %q", e.Msg)
	}
	noted := false
	for _, e := range evs {
		noted = noted || e.Msg == spec.GVisorNote
	}
	if !noted {
		t.Error("the start doesn't say cpus and memory aren't enforced")
	}
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	h.up("backend")
	if n := len(gv.Creates()); n != 1 {
		t.Errorf("a second start remade the sandbox (%d creates)", n)
	}
}

// A dev container agent on a machine with no engine and no smolvm (civo:
// unisolated, rootless Docker) doesn't stop the daemon starting: it's
// stopped, and its start says why.
func TestAnAgentThatCantRunHereDoesntStopTheDaemon(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log),
		withMesh(strings.Replace(testMesh, "backend:  { path: $ROOT/backend", "backend:  { isolation: devcontainer, path: $ROOT/backend", 1)),
		func(h *harness, c *Config) {
			c.Isolation, c.HostUser = spec.IsolationNone, "civo"
			h.vm.MachineErr = errors.New(`smolvm machine status: exec: "smolvm": executable file not found in $PATH`)
		})
	if st := h.state("backend"); st != "stopped" {
		t.Errorf("state %s", st)
	}
	// Stopping it isn't smolvm's business (orb: "smolvm machine status:
	// exec: smolvm: not found"): nothing of it is here.
	if err := h.b.Stop("backend"); err != nil {
		t.Errorf("stop: %v", err)
	}
	if c := h.vm.Calls(); len(c) != 0 {
		t.Errorf("it went to the VM driver: %v", c)
	}
}
