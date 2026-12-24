// Package fake has in-memory drivers for broker tests: a smolvm with
// machines and labels, a template cache, a harness renderer, and a Rex
// server with sessions, blocks, screens and events.
package fake

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// VM is a fake smolvm. Calls records every operation as "op name", e.g.
// "create backend-agent".
type VM struct {
	mu       sync.Mutex
	machines map[string]*driver.Machine
	calls    []string
	execs    map[string][][]string
	creates  [][]string
	// Fail makes the named op ("create", "start", …) fail once.
	Fail map[string]error
	// MachineErr makes every Machine fail (smolvm isn't installed).
	MachineErr error
	hangs      bool
	asked      int // while it hung
	// OnExec, if set, runs each Exec (without the lock) and is its result:
	// a test plays what the command does in the VM.
	OnExec func(name string, argv []string) error
}

// NewVM returns a smolvm with no machines.
func NewVM() *VM {
	return &VM{machines: map[string]*driver.Machine{}, execs: map[string][][]string{}, Fail: map[string]error{}}
}

// Put adds or replaces a machine, as if made earlier.
func (v *VM) Put(m driver.Machine) {
	v.mu.Lock()
	defer v.mu.Unlock()
	m.Exists = true
	v.machines[m.Name] = &m
}

// Calls returns the operations so far.
func (v *VM) Calls() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.calls...)
}

// Creates returns the argv of every Create so far.
func (v *VM) Creates() [][]string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([][]string(nil), v.creates...)
}

// Execs returns the argv of every Exec into the named machine.
func (v *VM) Execs(name string) [][]string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([][]string(nil), v.execs[name]...)
}

// StopMachine stops a machine underneath the broker (the VM died).
func (v *VM) StopMachine(name string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if m := v.machines[name]; m != nil {
		m.Running = false
	}
}

func (v *VM) record(op, name string) error {
	v.calls = append(v.calls, op+" "+name)
	if err := v.Fail[op]; err != nil {
		delete(v.Fail, op)
		return err
	}
	return nil
}

// Break has every Machine fail with err, or with none hang until its context
// ends. Mend undoes it, and says how many hung.
func (v *VM) Break(err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.MachineErr, v.hangs, v.asked = err, err == nil, 0
}

func (v *VM) Mend() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.MachineErr, v.hangs = nil, false
	return v.asked
}

func (v *VM) Machine(ctx context.Context, name string) (driver.Machine, error) {
	v.mu.Lock()
	if v.hangs {
		v.asked++
		v.mu.Unlock()
		<-ctx.Done()
		return driver.Machine{}, ctx.Err()
	}
	defer v.mu.Unlock()
	if v.MachineErr != nil {
		return driver.Machine{}, v.MachineErr
	}
	if m := v.machines[name]; m != nil {
		c := *m
		return c, nil
	}
	return driver.Machine{Name: name}, nil
}

// Create reads --name, --label and -v from a `smolvm machine create` argv.
func (v *VM) Create(_ context.Context, argv []string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.creates = append(v.creates, append([]string(nil), argv...))
	m := &driver.Machine{Exists: true, Labels: map[string]string{}}
	for i := 0; i+1 < len(argv); i++ {
		switch argv[i] {
		case "--name":
			m.Name = argv[i+1]
		case "--label":
			k, val, _ := strings.Cut(argv[i+1], "=")
			m.Labels[k] = val
		case "-v":
			host, guest, _, _ := spec.SplitVolume(argv[i+1])
			m.Mounts = append(m.Mounts, driver.Mount{Host: host, Guest: guest})
		}
	}
	if err := v.record("create", m.Name); err != nil {
		return err
	}
	if v.machines[m.Name] != nil {
		return fmt.Errorf("fake smolvm: machine %s already exists", m.Name)
	}
	v.machines[m.Name] = m
	return nil
}

func (v *VM) Start(_ context.Context, name string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.record("start", name); err != nil {
		return err
	}
	m := v.machines[name]
	if m == nil {
		return fmt.Errorf("fake smolvm: no machine %s", name)
	}
	m.Running = true
	return nil
}

func (v *VM) Stop(_ context.Context, name string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.record("stop", name); err != nil {
		return err
	}
	if m := v.machines[name]; m != nil {
		m.Running = false
	}
	return nil
}

func (v *VM) Delete(_ context.Context, name string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.record("delete", name); err != nil {
		return err
	}
	delete(v.machines, name)
	return nil
}

// ExecRoot records argv like Exec, prefixed with "root:".
func (v *VM) ExecRoot(ctx context.Context, name string, argv []string) error {
	return v.Exec(ctx, name, append([]string{"root:"}, argv...))
}

func (v *VM) Exec(_ context.Context, name string, argv []string) error {
	v.mu.Lock()
	m := v.machines[name]
	if m == nil || !m.Running {
		v.mu.Unlock()
		return fmt.Errorf("fake smolvm: %s isn't running", name)
	}
	v.execs[name] = append(v.execs[name], append([]string(nil), argv...))
	on := v.OnExec
	v.mu.Unlock()
	if on != nil {
		return on(name, argv)
	}
	return nil
}

// List is every machine, sorted by name (smolvm machine ls).
func (v *VM) List(_ context.Context) ([]driver.Machine, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]driver.Machine, 0, len(v.machines))
	for _, m := range v.machines {
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Templates is a fake template cache.
type Templates struct {
	mu     sync.Mutex
	have   map[string]bool
	builds []string
	// OnBuild runs during Build, e.g. to look at the broker meanwhile.
	OnBuild func(t spec.TemplatePlan)
	// Steps, if set, are reported as the build's template.step progress,
	// as the real builder does.
	Steps []string
	// Fail, if set, fails the next Build at its last step.
	Fail error
	// Hold, if set, runs at the start of Build, which returns its error:
	// to keep a build going (as a VM's first boot does) until the test
	// releases it or ctx ends.
	Hold func(ctx context.Context) error
}

func NewTemplates(hashes ...string) *Templates {
	t := &Templates{have: map[string]bool{}}
	for _, h := range hashes {
		t.have[h] = true
	}
	return t
}

func (t *Templates) Have(_ context.Context, p spec.TemplatePlan) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.have[p.Hash], nil
}

func (t *Templates) Build(ctx context.Context, p spec.TemplatePlan) error {
	if t.OnBuild != nil {
		t.OnBuild(p)
	}
	if t.Hold != nil {
		if err := t.Hold(ctx); err != nil {
			return err
		}
	}
	rep := progress.From(ctx)
	t.mu.Lock()
	steps, fail := t.Steps, t.Fail
	t.Fail = nil
	t.mu.Unlock()
	for i, what := range steps {
		label := fmt.Sprintf("%d/%d %s", i+1, len(steps), what)
		detail := map[string]any{"i": i + 1, "of": len(steps), "what": what}
		rep.Start(progress.StepTemplateStep, label, detail)
		if fail != nil && i == len(steps)-1 {
			return fmt.Errorf("template %s, step %d (%s): %w", p.Hash, i+1, what, fail)
		}
		rep.Info(progress.StepTemplateOutput, "fake output of "+what, nil)
		rep.OK(progress.StepTemplateStep, label, detail)
	}
	if fail != nil {
		return fail
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.builds = append(t.builds, p.Hash)
	t.have[p.Hash] = true
	return nil
}

// Forget removes a template from the cache.
func (t *Templates) Forget(hash string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.have, hash)
}

// Builds lists the hashes built so far.
func (t *Templates) Builds() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.builds...)
}

// Harness records renders.
type Harness struct {
	mu      sync.Mutex
	renders []string
}

func (h *Harness) Render(_ context.Context, s *spec.Spec, _ *spec.Plan, created bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := s.Name
	if created {
		r += " (created)"
	}
	h.renders = append(h.renders, r)
	return nil
}

// Renders lists "name" or "name (created)" per render.
func (h *Harness) Renders() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.renders...)
}
