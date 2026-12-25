package broker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/memory"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

func TestClassify(t *testing.T) {
	_, ns := (&disk.Check{Paths: []string{"/x"}, Free: func(string) (int64, error) { return 1, nil }}).Need(context.Background(), "create VM x", disk.GB, disk.GB)
	for _, c := range []struct {
		step      string
		err       error
		permanent bool
		reason    state.Reason
	}{
		{progress.StepVM, ns, true, state.ReasonNoDiskSpace},
		{progress.StepTemplate, &memory.ErrNoRoom{What: "building the agent's template", Need: 1 << 30}, true, state.ReasonStartFailed},
		{progress.StepTemplateStep, errors.New("template abc, step 4 (pack create): smolvm pack create: No space left on device (os error 28)"), true, state.ReasonNoDiskSpace},
		{progress.StepSpec, errors.New("backend/.agentyard.yaml:3:1: unknown key"), true, state.ReasonStartFailed},
		{progress.StepTemplateStep, errors.New("template abc, step 2 (machine start (runs init)): exit 1"), true, state.ReasonStartFailed},
		{progress.StepTemplate, errors.New("template abc: init didn't finish (no /etc/agentyard-template)"), true, state.ReasonStartFailed},
		{progress.StepTemplateStep, errors.New("template abc, step 1 (machine create): the machine database is locked"), false, ""},
		{progress.StepTemplateStep, errors.New(`template abc, step 1 (machine create): crane manifest failed: Get "https://index.docker.io/v2/": dial tcp: lookup index.docker.io: no such host`), false, ""},
		{progress.StepSpec, fmt.Errorf("%w: ~/x was moved", errNoFolder), true, state.ReasonNoFolder},
		{progress.StepVM, context.DeadlineExceeded, false, ""},
		{progress.StepVM, errors.New("smolvm machine start: the VM didn't boot within 30 s"), false, ""},
		{progress.StepRex, errors.New("rex: connection refused"), false, ""},
		{progress.StepCreds, errors.New("no host login"), false, ""},
	} {
		p, r := classify(c.step, c.err)
		if p != c.permanent || r != c.reason {
			t.Errorf("classify(%s, %q) = %v %q, want %v %q", c.step, c.err, p, r, c.permanent, c.reason)
		}
	}
	for i, want := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 5 * time.Minute} {
		if got := backoff(i + 1); got != want {
			t.Errorf("backoff(%d) = %v, want %v", i+1, got, want)
		}
	}
}

func TestNetworkError(t *testing.T) {
	for in, want := range map[string]string{
		`pull image: crane manifest failed: 2026/12/25 13:13:31 retrying dial tcp: lookup index.docker.io on 100.100.100.100:53: dial udp: connect: operation not permitted\nError: Get "https://index.docker.io/v2/": dial tcp`: "couldn't reach index.docker.io: is this computer's network up?",
		"curl: (6) Could not resolve host: deb.debian.org":    "couldn't reach deb.debian.org: is this computer's network up?",
		"dial tcp 10.0.0.1:443: connect: no route to host":    "couldn't reach 10.0.0.1: is this computer's network up?",
		"network is unreachable":                              "couldn't reach the network: is it up?",
		"the machine database is locked (https://smolvm.dev)": "the machine database is locked (https://smolvm.dev)",
	} {
		if got := networkError(errors.New(in)).Error(); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// creates counts the VM creates of one machine so far.
func (h *harness) creates(name string) int {
	n := 0
	for _, c := range h.vm.Calls() {
		if c == "create "+name {
			n++
		}
	}
	return n
}

// Out of disk space (D1, D3): the preflight's failure isn't retried every
// 30 s. The agent shows error (no_disk_space), the task stays queued, its
// sender hears why, and the start goes ahead by itself once there's room.
func TestStartFailNoSpace(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("frontend")
	var free atomic.Int64
	free.Store(int64(1.3 * disk.GB))
	check := &disk.Check{Paths: []string{h.dir}, Free: func(string) (int64, error) { return free.Load(), nil },
		Reclaim: func(context.Context) disk.Reclaim {
			return disk.Reclaim{Frees: 2 * disk.GB, Biggest: []disk.Item{{Kind: "vm", Name: "old-agent", Bytes: 2 * disk.GB}}}
		}}
	_, err := check.Need(context.Background(), "create VM backend-agent", disk.GB*2, disk.GB)
	if err == nil {
		t.Fatal("no preflight failure")
	}
	h.vm.Fail["create"] = err
	p := h.callAsync("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": "add a field", "wait": true})
	p.waitStarted(t)
	h.advance(5 * time.Second)
	live, _ := h.b.Live(context.Background())
	l := live["backend"]
	if l.State != state.Error || l.StateReason != state.ReasonNoDiskSpace || !strings.Contains(l.StartError, "not enough disk space to create VM backend-agent: 1.3 GB free") {
		t.Fatalf("backend: %+v", l)
	}
	evs := log.takeAll("backend")
	fail := find(t, evs, progress.StepVM, progress.Fail)
	if !strings.HasPrefix(fail.Msg, "start failed, not retried until that's fixed: not enough disk space") || fail.Detail["retry"] != false ||
		!strings.Contains(fail.Str(progress.DetailHint), "agentyard clean shows what it would remove (2.0 GB)") || !strings.Contains(fail.Str(progress.DetailHint), "starts by itself once there's room") {
		t.Errorf("vm fail: %q %v", fail.Msg, fail.Detail)
	}
	var told bool
	for _, e := range evs {
		if e.Step == progress.StepTaskQueued && strings.Contains(e.Msg, "waits: backend can't start: out of disk space (1.3 GB free, needs about 2.0 GB); agentyard clean frees 2.0 GB") {
			told = true
		}
	}
	if !told {
		t.Errorf("no task event for the sender:\n%s", dump(evs))
	}
	// Ten minutes on, it's still not been tried again.
	h.advance(10 * time.Minute)
	if n := h.creates("backend-agent"); n != 1 {
		t.Fatalf("creates = %d, want 1 (no retry loop)", n)
	}
	if st := h.state("backend"); st != state.Error {
		t.Fatalf("state %s", st)
	}
	msgs := p.messages()
	if last := msgs[len(msgs)-1]; !strings.Contains(last, "backend: can't start: out of disk space") {
		t.Errorf("sender's progress: %q", last)
	}
	// agentyard clean frees space: the start goes ahead within 15 s.
	free.Store(10 * disk.GB)
	h.advance(16 * time.Second)
	if n := h.creates("backend-agent"); n != 2 {
		t.Fatalf("creates after there's room = %d, want 2", n)
	}
	if st := h.state("backend"); st != state.Working {
		t.Fatalf("after there's room: %s", st)
	}
	if e := find(t, log.takeAll("backend"), progress.StepRecover, progress.Info); !strings.Contains(e.Msg, "there's enough disk space now") {
		t.Errorf("recover: %q", e.Msg)
	}
	live, _ = h.b.Live(context.Background())
	if l := live["backend"]; l.StartError != "" {
		t.Errorf("start error kept: %+v", l)
	}
	p.cancel()
}

// Too little memory for the VM that builds the template: it says so with the
// numbers, and starts by itself once there's enough.
func TestStartFailNoMemory(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	s, _ := spec.Resolve(h.mesh, "backend")
	h.tpl.Forget(s.TemplateHash())
	var free atomic.Int64
	free.Store(700 << 20)
	h.tpl.Fail = memory.Need(func() (memory.Room, bool) { return memory.Room{Free: free.Load(), Total: 3794 << 20}, true }, "building the agent's template", 1<<30)
	h.b.Up("backend")
	h.advance(5 * time.Second)
	live, _ := h.b.Live(context.Background())
	if l := live["backend"]; l.State != state.Error || strings.Contains(l.StartError, "template "+s.TemplateHash()) || !strings.Contains(l.StartError, "1024 MB of memory, and this machine has 700 MB free of 3794 MB") {
		t.Fatalf("backend: %+v", l)
	}
	fail := find(t, log.takeAll("backend"), progress.StepTemplate, progress.Fail)
	if hint := fail.Str(progress.DetailHint); !strings.Contains(hint, "another isolation") || !strings.Contains(hint, "starts by itself once there's room") {
		t.Errorf("hint %q", hint)
	}
	h.advance(10 * time.Minute)
	if st := h.state("backend"); st != state.Error {
		t.Fatalf("still no memory, and it's %s", st)
	}
	free.Store(2 << 30)
	h.advance(16 * time.Second)
	if st := h.state("backend"); st != state.Idle {
		t.Fatalf("with memory it's %s", st)
	}
	if e := find(t, log.takeAll("backend"), progress.StepRecover, progress.Info); !strings.Contains(e.Msg, "there's enough memory now") {
		t.Errorf("recover: %q", e.Msg)
	}
}

// A failed template build (init failed) isn't retried by itself: building
// it (agentyard build) or agentyard up tries again.
func TestStartFailBuild(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	s, _ := spec.Resolve(h.mesh, "backend")
	h.tpl.Forget(s.TemplateHash())
	h.tpl.Steps = []string{"machine create", "machine start (runs init)"}
	h.tpl.Fail = errors.New("exit 1")
	h.b.Up("backend")
	h.advance(10 * time.Minute)
	builds := func() int {
		n := 0
		for _, e := range log.takeAll("backend") {
			if e.Step == progress.StepTemplate && e.Status == progress.Start {
				n++
			}
		}
		return n
	}
	if n := builds(); n != 1 {
		t.Fatalf("builds = %d, want 1", n)
	}
	live, _ := h.b.Live(context.Background())
	if l := live["backend"]; l.State != state.Error || l.StateReason != state.ReasonStartFailed {
		t.Fatalf("backend: %+v", l)
	}
	// agentyard up tries at once (and fails again).
	h.tpl.Fail = errors.New("exit 1")
	h.b.Up("backend")
	h.advance(time.Second)
	if n := builds(); n != 1 {
		t.Fatalf("builds after up = %d, want 1 more", n)
	}
	// agentyard build made the template: the start goes ahead by itself.
	h.tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	h.advance(2 * time.Second)
	if st := h.state("backend"); st != state.Idle {
		t.Fatalf("after the template appeared: %s", st)
	}
}

// Transient failures back off: 30 s, 1 m, 2 m, then every 5 m.
func TestStartFailBackoff(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	busy := fmt.Errorf("smolvm machine create: %w", context.DeadlineExceeded)
	h.vm.Fail["create"] = busy
	h.b.Up("backend")
	h.advance(0) // the first try fails at once
	now := time.Duration(0)
	at := func(d time.Duration) { h.advance(d - now); now = d }
	// Tries at 0, 30 s, 1m30s, 3m30s, 8m30s, 13m30s.
	for i, next := range []time.Duration{30 * time.Second, 90 * time.Second, 210 * time.Second, 510 * time.Second, 810 * time.Second} {
		h.vm.Fail["create"] = busy
		at(next - time.Second)
		if n := h.creates("backend-agent"); n != i+1 {
			t.Fatalf("just before %v: creates = %d, want %d", next, n, i+1)
		}
		at(next + time.Second)
		if n := h.creates("backend-agent"); n != i+2 {
			t.Fatalf("just after %v: creates = %d, want %d", next, n, i+2)
		}
	}
	var msgs []string
	for _, e := range log.takeAll("backend") {
		if e.Status == progress.Fail {
			msgs = append(msgs, e.Msg)
		}
	}
	if len(msgs) < 5 || !strings.Contains(msgs[1], "retrying in 1m") || !strings.Contains(msgs[3], "retrying in 5m") {
		t.Errorf("fail messages: %q", msgs)
	}
	live, _ := h.b.Live(context.Background())
	if l := live["backend"]; l.State != state.Stopped {
		t.Errorf("a transient failure shows %s", l.State)
	}
}

// agentyard stop on an agent whose start failed: it shows stopped, and the
// next task tries a start again (once: it fails the same way).
func TestStartFailStop(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	check := &disk.Check{Paths: []string{h.dir}, Free: func(string) (int64, error) { return 100, nil }}
	_, full := check.Need(context.Background(), "create VM backend-agent", disk.GB, disk.GB)
	h.vm.Fail["create"] = full
	h.b.Up("backend")
	h.advance(time.Second)
	if st := h.state("backend"); st != state.Error {
		t.Fatalf("after the failure: %s", st)
	}
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	live, _ := h.b.Live(context.Background())
	if l := live["backend"]; l.State != state.Stopped || l.StartError != "" {
		t.Fatalf("after stop: %+v", l)
	}
	h.vm.Fail["create"] = full
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(time.Minute)
	if n := h.creates("backend-agent"); n != 2 {
		t.Errorf("creates = %d, want 2", n)
	}
	if st := h.state("backend"); st != state.Error {
		t.Errorf("after the task's start failed: %s", st)
	}
}

// A start that waits for a login is tried once, though the plan it was
// made from isn't the one its spec comes to now (its git objects, a
// program installed on the way): that looped four times a second.
func TestWaitsForLoginOnce(t *testing.T) {
	var asked, looked atomic.Int64
	var there atomic.Bool
	h := newHarness(t, func(_ *harness, c *Config) {
		// Before the plan it's asked about, or that has the login of before.
		c.LoginAgain = func() {
			if looked.Add(1) != asked.Load()+1 {
				t.Error("the logins weren't looked at anew, once, before the plan")
			}
		}
		c.Login = func(context.Context, *spec.Spec, *spec.Plan) *signin.Need {
			if asked.Add(1); there.Load() {
				return nil
			}
			return &signin.Need{Harness: "claude", Label: "Claude Code", State: signin.Missing}
		}
	})
	h.b.mu.Lock()
	h.b.agents["backend"].wantPrint = "as before"
	h.b.mu.Unlock()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it waits", func() bool {
		h.advance(100 * time.Millisecond)
		l, _ := h.b.Live(context.Background())
		return l["backend"].StateReason == state.ReasonNoLogin
	})
	for range 40 {
		h.advance(250 * time.Millisecond)
		time.Sleep(2 * time.Millisecond)
	}
	if n := asked.Load(); n != 1 || looked.Load() != n {
		t.Errorf("tried %d times, looked for the login %d times", n, looked.Load())
	}
	if w := h.b.WaitingLogin(); len(w) != 1 || w[0].Agent != "backend" {
		t.Fatalf("waiting: %+v", w)
	}
	there.Store(true)
	h.b.LoginFound([]string{"backend", "frontend"}, "test")
	eventually(t, "it starts", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == state.Idle })
	if s := h.state("frontend"); s != state.Stopped {
		t.Errorf("frontend, which nobody started, is %s", s)
	}
}
