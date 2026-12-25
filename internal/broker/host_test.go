package broker

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

// withHost is a machine with no sandbox: agents run on the host as ada.
func withHost() option {
	return func(_ *harness, c *Config) {
		c.Isolation, c.HostExe, c.HostUser = spec.IsolationNone, "/opt/sm/agentyard", "ada"
	}
}

// With no sandbox an agent still starts, in its Rex session on the host:
// no template, no VM, and the start says plainly that nothing isolates it.
func TestHostAgentStartsWithoutAVM(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log), withHost())
	h.up("backend")
	evs := log.take("backend")
	checkSteps(t, evs, []string{"spec ok", "template skip", "vm warn", "render ok", "rex ok", "harness start", "harness ok", "ready ok"})
	if e := find(t, evs, progress.StepVM, progress.Warn); !strings.Contains(e.Msg, "runs as ada, and can read and change everything this account can") {
		t.Errorf("vm: %q", e.Msg)
	}
	if c := h.vm.Calls(); len(c) != 0 {
		t.Errorf("VM calls with no sandbox: %v", c)
	}
	ls := h.rex.Launches()
	launch := strings.Join(ls[len(ls)-1].Argv, " ")
	for _, want := range []string{"AGENTYARD_SOCK=", "--settings ", "--permission-mode default", filepath.Join(h.root, "backend")} {
		if !strings.Contains(launch, want) {
			t.Errorf("launch lacks %q: %s", want, launch)
		}
	}

	// A restart stops and starts the harness; there's no VM to keep.
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	log.take("backend")
	h.up("backend")
	if steps := steps(log.take("backend")); !slices.Contains(steps, "vm warn") {
		t.Errorf("every start says it's unisolated: %v", steps)
	}
}

// On a machine with a sandbox, isolation: none runs one agent on the host
// and says it was chosen; the others keep their VMs.
func TestIsolationNoneIsPerAgent(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log), withMesh(strings.Replace(testMesh, "backend:  { path: $ROOT/backend", "backend:  { isolation: none, path: $ROOT/backend", 1)),
		func(_ *harness, c *Config) { c.HostExe, c.HostUser = "/opt/sm/agentyard", "ada" })
	h.up("backend")
	evs := log.take("backend")
	if e := find(t, evs, progress.StepVM, progress.Warn); !strings.HasPrefix(e.Msg, "isolation: none in its settings") {
		t.Errorf("vm: %q", e.Msg)
	}
	if c := h.vm.Calls(); len(c) != 0 {
		t.Errorf("VM calls for an unisolated agent: %v", c)
	}
	// Its stop doesn't look for a VM either.
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	waitFor(t, func() bool { return len(eventsOf(log.all(), progress.OpStop, progress.StepStopped)) > 0 })
	for _, e := range eventsOf(log.all(), progress.OpStop, progress.StepStopped) {
		if strings.Contains(e.Msg, "VM") || e.Status == progress.Fail {
			t.Errorf("stop: %s %q", e.Status, e.Msg)
		}
	}
	if c := h.vm.Calls(); len(c) != 0 {
		t.Errorf("VM calls stopping an unisolated agent: %v", c)
	}
	h.up("frontend")
	if c := h.vm.Calls(); len(c) == 0 {
		t.Error("frontend didn't get its VM")
	}
}

// Its folder gone, a start says that, not what the harness's program makes of
// a folder that isn't there.
func TestHostAgentFolderGone(t *testing.T) {
	h := newHarness(t, withHost())
	if err := os.RemoveAll(filepath.Join(h.root, "backend")); err != nil {
		t.Fatal(err)
	}
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Minute)
	if n := len(h.rex.Launches()); n != 0 {
		t.Errorf("%d launches", n)
	}
	live, _ := h.b.Live(t.Context())
	if l := live["backend"]; l.State != state.Error || l.StateReason != state.ReasonNoFolder || !strings.Contains(l.StartError, "was moved or deleted. Bring it back") {
		t.Errorf("%+v", l)
	}
	// Back again, the start that was asked for goes ahead.
	if err := os.Mkdir(filepath.Join(h.root, "backend"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.advance(folderEvery)
	if live, _ := h.b.Live(t.Context()); live["backend"].State == state.Error {
		t.Errorf("with its folder back: %+v", live["backend"])
	}
	if n := len(h.rex.Launches()); n != 1 {
		t.Errorf("%d launches with its folder back", n)
	}
}

// Settings that take a running agent out of its VM apply at its next start.
// The VM goes then, or with a stop before that, also when the daemon
// restarted in between: it was left running, with its memory, and not even
// agentyard down ended it.
func TestLeavingAVMStopsIt(t *testing.T) {
	out := strings.Replace(testMesh, "backend:  { path: $ROOT/backend", "backend:  { isolation: none, path: $ROOT/backend", 1)
	runs := func(h *harness) bool {
		m, err := h.vm.Machine(t.Context(), "backend-agent")
		if err != nil {
			t.Fatal(err)
		}
		return m.Running
	}
	for name, act := range map[string]func(h *harness) error{
		"restart":             func(h *harness) error { return h.b.Restart("backend") },
		"stop":                func(h *harness) error { return h.b.Stop("backend") },
		"down":                func(h *harness) error { return h.b.Down() },
		"new daemon":          func(h *harness) error { h.restartBroker(); return h.b.Restart("backend") },
		"new daemon and down": func(h *harness) error { h.restartBroker(); return h.b.Down() },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, withStore(), func(_ *harness, c *Config) { c.HostExe, c.HostUser = "/opt/sm/agentyard", "ada" })
			h.up("backend")
			if !runs(h) {
				t.Fatal("it has no VM")
			}
			h.b.SetMesh(parseMesh(t, h.root, out))
			h.cfg.Mesh = parseMesh(t, h.root, out)
			if !runs(h) {
				t.Fatal("its VM went as the settings were saved, with the agent running in it")
			}
			if err := act(h); err != nil {
				t.Fatal(err)
			}
			h.advance(3 * time.Second)
			waitFor(t, func() bool { return !runs(h) })
		})
	}
}

// So it goes for every way an agent leaves the sandbox it runs in: to
// another harness, from gVisor, by another name or none in mesh.yaml, or
// with its project folder gone. Whatever ends it, no sandbox is left
// running that no agent runs in.
func TestNoSandboxIsLeftRunning(t *testing.T) {
	entry := "backend:  { path: $ROOT/backend"
	change := func(to string) func(*harness) string {
		return func(*harness) string { return strings.Replace(testMesh, entry, to, 1) }
	}
	for name, c := range map[string]struct {
		gvisor bool
		mesh   func(h *harness) string
		gone   bool // no agent of that name is in the mesh any more
	}{
		"another harness": {mesh: change("backend:  { harness: codex, path: $ROOT/backend")},
		"gvisor to none":  {gvisor: true, mesh: change("backend:  { isolation: none, path: $ROOT/backend")},
		"renamed":         {gone: true, mesh: func(*harness) string { return strings.ReplaceAll(testMesh, "backend", "server") }},
		"no folder": {mesh: func(h *harness) string {
			if err := os.RemoveAll(filepath.Join(h.root, "backend")); err != nil {
				t.Fatal(err)
			}
			return testMesh
		}},
	} {
		for how, act := range map[string]func(h *harness) error{
			"stop":                func(h *harness) error { return h.b.Stop("backend") },
			"down":                func(h *harness) error { return h.b.Down() },
			"window closed":       func(h *harness) error { h.rex.CloseByUser(h.b.agents["backend"].block.ID); return nil },
			"new daemon and stop": func(h *harness) error { h.restartBroker(); return h.b.Stop("backend") },
			"new daemon and down": func(h *harness) error { h.restartBroker(); return h.b.Down() },
			"new daemon after window closed": func(h *harness) error {
				h.rex.CloseByUser(h.b.agents["backend"].block.ID)
				h.restartBroker()
				return nil
			},
		} {
			t.Run(name+"/"+how, func(t *testing.T) {
				opts := []option{withStore(), func(_ *harness, c *Config) { c.HostExe, c.HostUser = "/opt/sm/agentyard", "ada" }}
				vm, tpl := (*fake.VM)(nil), fake.NewTemplates()
				if c.gvisor {
					vm = fake.NewVM()
					opts = append(opts, withGVisor(vm, tpl, &fake.Harness{}, true))
				}
				h := newHarness(t, opts...)
				if c.gvisor {
					tpl.Build(t.Context(), spec.TemplatePlan{Hash: h.b.specOf("backend").TemplateHash()})
				} else {
					vm = h.vm
				}
				runs := func() bool {
					m, err := vm.Machine(t.Context(), "backend-agent")
					if err != nil {
						t.Fatal(err)
					}
					return m.Running
				}
				h.up("backend")
				if !runs() {
					t.Fatal("it has no sandbox")
				}
				mesh := parseMesh(t, h.root, c.mesh(h))
				h.b.SetMesh(mesh)
				h.cfg.Mesh = mesh
				if !runs() {
					t.Fatal("its sandbox went as the settings were saved, with the agent running in it")
				}
				if err := act(h); err != nil {
					t.Fatal(err)
				}
				h.advance(3 * time.Second)
				waitFor(t, func() bool { return !runs() })
				if c.gone {
					waitFor(t, func() bool { s, _ := h.b.Spec("backend"); return s == nil })
				}
			})
		}
	}
}
