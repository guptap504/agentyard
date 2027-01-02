package broker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

// snag has one call of a start hang, the first time it's made.
type snag struct {
	mu      sync.Mutex
	at      string
	after   bool // it has done its work by then
	in      chan struct{}
	release chan error // what it ends with, if it isn't by its context
}

// reach is do, but for the call the snag is at.
func (s *snag) reach(ctx context.Context, op string, do func() error) error {
	if err := ctx.Err(); err != nil {
		return err // a program isn't run then
	}
	s.mu.Lock()
	hit := s.at == op
	if hit {
		s.at = ""
	}
	s.mu.Unlock()
	if !hit {
		return do()
	}
	if s.after {
		if err := do(); err != nil {
			return err
		}
	}
	close(s.in)
	done := ctx.Done()
	if op == "window" { // whose limit is real time (launchWithin), and nothing else ends it
		lctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		done = lctx.Done()
	}
	select {
	case <-done:
		if err := ctx.Err(); err != nil {
			return err
		}
		return context.DeadlineExceeded
	case err := <-s.release:
		if err == nil && !s.after {
			return do()
		}
		return err
	}
}

type snagVM struct {
	driver.VM
	s *snag
}

func (v snagVM) Machine(ctx context.Context, n string) (m driver.Machine, err error) {
	err = v.s.reach(ctx, "look", func() (e error) { m, e = v.VM.Machine(ctx, n); return e })
	return m, err
}

func (v snagVM) Create(ctx context.Context, argv []string) error {
	return v.s.reach(ctx, "create", func() error { return v.VM.Create(ctx, argv) })
}

func (v snagVM) Start(ctx context.Context, n string) error {
	return v.s.reach(ctx, "start", func() error { return v.VM.Start(ctx, n) })
}

type snagTemplates struct {
	driver.Templates
	s *snag
}

func (t snagTemplates) Have(ctx context.Context, p spec.TemplatePlan) (ok bool, err error) {
	err = t.s.reach(ctx, "have", func() (e error) { ok, e = t.Templates.Have(ctx, p); return e })
	return ok, err
}

func (t snagTemplates) Build(ctx context.Context, p spec.TemplatePlan) error {
	return t.s.reach(ctx, "build", func() error { return t.Templates.Build(ctx, p) })
}

type snagRex struct {
	*fake.Rex
	s *snag
}

func (r snagRex) FindSession(ctx context.Context, l string) (id string, ok bool, err error) {
	err = r.s.reach(ctx, "session", func() (e error) { id, ok, e = r.Rex.FindSession(ctx, l); return e })
	return id, ok, err
}

func (r snagRex) NewSession(ctx context.Context, argv []string) (b driver.Block, err error) {
	err = r.s.reach(ctx, "window", func() (e error) { b, e = r.Rex.NewSession(ctx, argv); return e })
	return b, err
}

func (r snagRex) NewWindow(ctx context.Context, argv []string) (b driver.Block, err error) {
	err = r.s.reach(ctx, "window", func() (e error) { b, e = r.Rex.NewWindow(ctx, argv); return e })
	return b, err
}

type snagHarness struct {
	driver.Harness
	s *snag
}

func (x snagHarness) Render(ctx context.Context, s *spec.Spec, p *spec.Plan, created bool) error {
	return x.s.reach(ctx, "render", func() error { return x.Harness.Render(ctx, s, p, created) })
}

// interrupted is a broker with an agent in isolation iso, one call of whose
// start hangs.
type interrupted struct {
	*harness
	s   *snag
	at  string
	iso string
	box *fake.VM // what runs its sandbox
}

func newInterrupted(t *testing.T, iso, at string, after bool) *interrupted {
	x := &interrupted{at: at, iso: iso, s: &snag{after: after, in: make(chan struct{}), release: make(chan error, 1)}}
	tool := func(ctx context.Context) error { return x.s.reach(ctx, "tool", func() error { return nil }) }
	opts := []option{withStore(), withKillStore()}
	tpl := fake.NewTemplates()
	switch iso {
	case "none":
		opts = append(opts, withHost())
	case "container":
		x.box = fake.NewVM()
		opts = append(opts, withContainers(x.box, tpl, &fake.Harness{}),
			withMesh(strings.Replace(testMesh, "backend:  { path: $ROOT/backend", "backend:  { isolation: devcontainer, path: $ROOT/backend", 1)))
	case "gvisor":
		x.box = fake.NewVM()
		opts = append(opts, withGVisor(x.box, tpl, &fake.Harness{}, true))
	}
	opts = append(opts, func(h *harness, c *Config) {
		if iso == "vm" {
			x.box, tpl = h.vm, h.tpl
		}
		c.Rex = snagRex{h.rex, x.s}
		c.VM, c.Templates, c.Harness = snagVM{c.VM, x.s}, snagTemplates{c.Templates, x.s}, snagHarness{c.Harness, x.s}
		if c.Container != nil {
			c.Container, c.ContainerTemplates, c.ContainerHarness = snagVM{c.Container, x.s}, snagTemplates{c.ContainerTemplates, x.s}, snagHarness{c.ContainerHarness, x.s}
		}
		if c.GVisor != nil {
			c.GVisor, c.GVisorTemplates, c.ContainerHarness = snagVM{c.GVisor, x.s}, snagTemplates{c.GVisorTemplates, x.s}, snagHarness{c.ContainerHarness, x.s}
		}
		c.HostHarness = snagHarness{&fake.Harness{}, x.s}
		c.HostTool = func(ctx context.Context, _ string, _ *progress.Reporter) (string, error) { return "1.0.0", tool(ctx) }
		c.VMTool = func(ctx context.Context, _ *progress.Reporter) (string, error) { return "1.0.0", tool(ctx) }
		c.GVisorTool = func(ctx context.Context, _ *progress.Reporter) error { return tool(ctx) }
		c.ContainerTool = func(ctx context.Context, _ *progress.Reporter) ([]Tool, error) { return nil, tool(ctx) }
		c.Login = func(ctx context.Context, _ *spec.Spec, _ *spec.Plan) *signin.Need {
			_ = x.s.reach(ctx, "login", func() error { return nil })
			return nil
		}
	})
	x.harness = newHarness(t, opts...)
	x.rex.OnLaunch = func(l fake.Launch) {
		if x.box != nil {
			c := x.claude("backend")
			m, _ := x.box.Machine(context.Background(), vmName(x.b.specOf("backend")))
			x.harness.mu.Lock()
			c.crashes, c.crash = 0, []string{"Error: the sandbox isn't running"}
			if !m.Running {
				c.crashes = 1
			}
			x.harness.mu.Unlock()
		}
		x.onLaunch(l)
	}
	s := x.b.specOf("backend")
	if at == "build" {
		tpl.Forget(s.TemplateHash())
	} else if err := tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()}); err != nil {
		t.Fatal(err)
	}
	return x
}

// begin starts it, and returns once it hangs.
func (x *interrupted) begin() {
	x.t.Helper()
	x.s.mu.Lock()
	x.s.at = x.at
	x.s.mu.Unlock()
	if err := x.b.Up("backend"); err != nil {
		x.t.Fatal(err)
	}
	go x.advance(3 * time.Second)
	select {
	case <-x.s.in:
	case <-time.After(20 * time.Second):
		x.t.Fatal("its start never got there")
	}
}

// settles moves the time on until what's asked is so: slowly at first, as a
// start goes on beside it in real time, then by minutes.
func (x *interrupted) settles(what string, ok func() bool) {
	x.t.Helper()
	end := time.Now().Add(20 * time.Second)
	for i := 0; !ok(); i++ {
		if time.Now().After(end) {
			x.t.Fatalf("%s: %v; windows %d; sandbox %v", what, x.live("backend"), x.windows(), x.calls())
		}
		step := time.Second
		if i > 40 {
			step = time.Minute
		}
		x.advance(step)
		time.Sleep(time.Millisecond)
	}
}

// boxDies has its sandbox end, and what runs in it.
func (x *interrupted) boxDies() {
	if x.box == nil {
		return
	}
	x.box.StopMachine(vmName(x.b.specOf("backend")))
	c := x.claude("backend")
	x.harness.mu.Lock()
	blk := c.block
	x.harness.mu.Unlock()
	if blk != "" {
		x.rex.Exit(blk)
	}
}

// gone is the daemon killed, and what it was doing with it.
func (x *interrupted) gone() {
	old := x.b
	x.killed()
	old.cancel()
}

func (x *interrupted) calls() []string {
	if x.box == nil {
		return nil
	}
	return x.box.Calls()
}

// windows are the agent's windows that are open.
func (x *interrupted) windows() int {
	id, ok, _ := x.rex.FindSession(context.Background(), "backend")
	if !ok {
		return 0
	}
	n, _ := x.rex.Windows(context.Background(), id)
	return n
}

func (x *interrupted) is(sts ...state.State) func() bool {
	return func() bool { return slices.Contains(sts, x.state("backend")) }
}

// left is what's wrong with what there is of an agent that's up, or that's
// stopped ("": nothing).
func (x *interrupted) left(up bool) string {
	want, n := 0, x.windows()
	if up {
		want = 1
	}
	if n != want {
		return fmt.Sprintf("it has %d windows", n)
	}
	if x.box == nil {
		return ""
	}
	ms, _ := x.box.List(context.Background())
	for _, m := range ms {
		switch {
		case m.Name != vmName(x.b.specOf("backend")):
			return "a sandbox was left behind: " + m.Name
		case m.Running != up:
			return fmt.Sprintf("its sandbox runs: %v", m.Running)
		}
	}
	if up && len(ms) == 0 {
		return "it has no sandbox"
	}
	return ""
}

// again starts it, if it isn't up, as a person would: once what's under way
// has ended, and a second time if that one came while the first still failed.
func (x *interrupted) again() {
	x.t.Helper()
	for range 2 {
		x.settles("the start has ended", func() bool {
			x.b.mu.Lock()
			defer x.b.mu.Unlock()
			a := x.b.agents["backend"]
			return !a.spawning && a.m.State(x.clk.Now()) != state.Starting
		})
		if x.is(state.Idle)() {
			return
		}
		if err := x.b.Up("backend"); err != nil {
			x.t.Fatal(err)
		}
		for i := 0; i < 60 && !x.is(state.Idle)(); i++ {
			x.advance(time.Second)
			time.Sleep(time.Millisecond)
		}
	}
	x.settles("started again", x.is(state.Idle))
}

// clean is that there's one window and one sandbox of it if it's up, and
// nothing if it's stopped, once what's under way has ended.
func (x *interrupted) clean(up bool) {
	x.t.Helper()
	for range 60 {
		if x.left(up) == "" {
			return
		}
		x.advance(time.Second)
		time.Sleep(2 * time.Millisecond)
	}
	x.t.Errorf("up %v: %s; sandbox %v; %v", up, x.left(up), x.calls(), x.live("backend"))
}

// interruptions are what may happen to an agent's start. Each says how it's
// left, for longer than any start takes.
var interruptions = []struct {
	name string
	do   func(x *interrupted)
	then []state.State
	ends bool // or it's stopped, as it ended
}{
	{"nothing ends it", func(x *interrupted) {}, []state.State{state.Idle}, false},
	{"stop", func(x *interrupted) {
		if err := x.b.Stop("backend"); err != nil {
			x.t.Error(err)
		}
	}, []state.State{state.Stopped}, false},
	{"restart", func(x *interrupted) {
		if err := x.b.Restart("backend"); err != nil {
			x.t.Error(err)
		}
	}, []state.State{state.Idle}, false},
	{"stop and start", func(x *interrupted) {
		if err := x.b.Stop("backend"); err != nil {
			x.t.Error(err)
		}
		if err := x.b.Up("backend"); err != nil {
			x.t.Error(err)
		}
	}, []state.State{state.Idle}, false},
	{"agentyard ends", func(x *interrupted) { x.ended(); x.restartBroker() }, []state.State{state.Idle}, false},
	{"agentyard is killed", func(x *interrupted) { x.gone(); x.restartBroker() }, []state.State{state.Error, state.Idle}, false},
	{"the computer goes off", func(x *interrupted) {
		x.gone()
		x.boxDies()
		x.reboot(false)
	}, []state.State{state.Error, state.Idle}, false},
	{"no disk space", func(x *interrupted) { x.s.release <- fmt.Errorf("writing: %w", syscall.ENOSPC) }, []state.State{state.Error, state.Idle}, false},
	{"no network", func(x *interrupted) { x.s.release <- errors.New("dial tcp: lookup example.com: no such host") }, []state.State{state.Idle}, false},
	{"its program dies", func(x *interrupted) { x.s.release <- errors.New("signal: killed") }, []state.State{state.Error, state.Idle}, false},
	{"its sandbox dies", func(x *interrupted) {
		x.boxDies()
		x.s.release <- nil
	}, []state.State{state.Error, state.Idle}, true},
}

// Whatever happens to an agent's start, at any of its steps and in every
// isolation: it isn't left at starting, and starting it again works, with
// nothing of the first one left behind.
func TestInterruptedStarts(t *testing.T) {
	for _, iso := range []string{"none", "vm", "gvisor", "container"} {
		steps := []string{"tool", "login", "have", "build", "look", "create", "start", "render", "session", "window"}
		if iso == "none" {
			steps = []string{"tool", "login", "render", "session", "window"}
		}
		for _, at := range steps {
			for _, after := range []bool{false, true} {
				for _, in := range interruptions {
					if iso == "none" && in.name == "its sandbox dies" {
						continue
					}
					when := "before"
					if after {
						when = "after"
					}
					t.Run(iso+"/"+at+"/"+when+"/"+strings.ReplaceAll(in.name, " ", "-"), func(t *testing.T) {
						t.Parallel()
						x := newInterrupted(t, iso, at, after)
						x.begin()
						in.do(x)
						x.settles("it's left", func() bool {
							if in.ends && x.is(state.Stopped)() { // it was up already, and ended
								return x.live("backend")["state_reason"] == string(state.ReasonEnded)
							}
							return x.is(in.then...)()
						})
						if x.is(state.Stopped)() {
							x.clean(false)
						}
						if l := x.live("backend"); l["state"] == "error" && l["state_reason"] == nil {
							t.Errorf("it doesn't say what's wrong: %v", l)
						}
						if in.ends { // it may be up still, its sandbox's end not seen yet
							for range 20 {
								x.advance(time.Second)
								time.Sleep(time.Millisecond)
							}
						}
						x.again()
						x.clean(true)
						if err := x.b.Stop("backend"); err != nil {
							t.Errorf("stopping it: %v", err)
						}
						x.settles("it stops", x.is(state.Stopped))
						x.clean(false)
					})
				}
			}
		}
	}
}

// Started again while what its harness left is being put down: its sandbox
// stays up. (The late stop took the new start's, and the agent was up with
// none.)
func TestStartedAgainAsItsSandboxStops(t *testing.T) {
	x := newInterrupted(t, "vm", "start", true)
	x.b.mu.Lock()
	x.b.agents["backend"].stopWhy = "idle_exit"
	x.b.mu.Unlock()
	late := make(chan error, 1)
	go func() {
		<-x.s.in // the new start has the sandbox
		late <- x.b.finishStop("backend", vmName(x.b.specOf("backend")), "")
	}()
	x.begin()
	time.Sleep(20 * time.Millisecond)
	x.s.release <- nil
	if err := <-late; err != nil {
		t.Fatal(err)
	}
	x.settles("it's up", x.is(state.Idle))
	x.clean(true)
}
