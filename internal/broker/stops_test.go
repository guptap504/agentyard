package broker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

func (h *harness) running(vm string) bool {
	m, _ := h.vm.Machine(context.Background(), vm)
	return m.Running
}

func (h *harness) audited(kind string) []audit.Entry {
	es, err := h.aud.Query(context.Background(), audit.Filter{Kind: kind})
	if err != nil {
		h.t.Fatal(err)
	}
	return es
}

// B2: the agent's Rex session disappears (a person closed it, or its last
// tab, in Rex.app) with no child_exited first: a stop, not a crash. Its VM
// is stopped, its task fails back as stopped by user, nothing respawns.
func TestSessionClosedIsStop(t *testing.T) {
	h := newHarness(t)
	working(h)
	h.rex.KillSession("backend")
	stoppedBack(t, h)
	if h.running("backend-agent") {
		t.Error("backend's VM is still running")
	}
	if es := h.audited("stopped"); len(es) != 1 || es[0].Detail["by"] != "session_closed" {
		t.Errorf("stopped audit = %+v", es)
	}
}

// B2: the harness exits with nothing in flight: it stays stopped, and its
// VM is stopped too (it used to stay up, 8 GB, for good).
func TestIdleExitStopsVM(t *testing.T) {
	h := newHarness(t)
	be := h.up("backend")
	h.rex.Exit(be.block)
	h.advance(3 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Errorf("backend = %s", st)
	}
	if h.launchesOf("backend-agent") != 1 {
		t.Error("backend was relaunched")
	}
	if h.running("backend-agent") {
		t.Errorf("VM still running: %v", h.vm.Calls())
	}
}

// B2: a VM that won't stop is reported (event and audit), not swallowed.
func TestStopVMFailureReported(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	be := h.up("backend")
	h.vm.Fail["stop"] = errors.New("smolvm: machine busy")
	log.news()
	h.rex.CloseByUser(be.block) // a person closed the window: a stop
	h.advance(time.Second)
	e := findStep(log.news(), progress.StepStopped)
	if e == nil || e.Status != progress.Fail || !strings.Contains(e.Msg, "couldn't stop its VM backend-agent: agentyard") && !strings.Contains(e.Msg, "machine busy") {
		t.Fatalf("stop event = %+v", e)
	}
	if e.Final() {
		t.Error("a stop event must not end a start's wait")
	}
	if es := h.audited("vm_stop_failed"); len(es) != 1 || es[0].Detail["error"] != "smolvm: machine busy" {
		t.Errorf("audit = %+v", es)
	}
	h.vm.Fail["stop"] = errors.New("still busy")
	if err := h.b.Stop("frontend"); err != nil {
		t.Errorf("stop of a stopped agent: %v", err)
	}
}

// B4: a stop that leaves the project's Rex session with no windows
// destroys it; one with other windows keeps it. A later start makes a new
// session, and its events arrive.
func TestStopRemovesEmptiedSession(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	be := h.up("backend")
	sid := be.session
	log.news()
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.rex.Destroys(), []string{sid}) {
		t.Errorf("destroys = %v", h.rex.Destroys())
	}
	e := findStep(log.news(), progress.StepStopped)
	if e == nil || e.Msg != "stopped (agentyard stop): stopped its VM backend-agent; removed its Rex session backend, which had no windows left" {
		t.Errorf("stop event = %+v", e)
	}
	be = h.up("backend")
	if be.session == sid {
		t.Error("the start reused the destroyed session")
	}
	h.work("backend", "Editing")
	h.advance(100 * time.Millisecond)
	if st := h.state("backend"); st != state.Working {
		t.Errorf("events of the new session: %s", st)
	}

	// With another window in the session (a shell), the session stays.
	fe := h.up("frontend")
	if _, err := h.rex.AddShell("frontend"); err != nil {
		t.Fatal(err)
	}
	h.b.Stop("frontend")
	if slices.Contains(h.rex.Destroys(), fe.session) {
		t.Error("a session with a shell left was destroyed")
	}
}

// PLAN "Stops and restarts": a Rex session left with no windows (not by a
// agentyard stop) is reused by the next start.
func TestEmptiedSessionReused(t *testing.T) {
	h := newHarness(t)
	be := h.up("backend")
	shell, err := h.rex.AddShell("backend")
	if err != nil {
		t.Fatal(err)
	}
	h.b.Stop("backend") // the shell keeps the session
	h.rex.CloseByUser(shell.ID)
	if n, _ := h.rex.Windows(context.Background(), be.session); n != 0 {
		t.Fatalf("windows = %d", n)
	}
	be2 := h.up("backend")
	l := h.rex.Launches()[len(h.rex.Launches())-1]
	if be2.session != be.session || l.Argv[1] != "window" {
		t.Errorf("not reused: session %s → %s, launch %q", be.session, be2.session, l.Argv[:3])
	}
}

// PLAN "Stops and restarts": a block that vanished while the daemon was
// down counts as stopped, not crashed. Its task fails back to the sender,
// nothing restarts it, its VM is stopped; a new task starts it.
func TestVanishedBlockIsStop(t *testing.T) {
	h := newHarness(t, withStore())
	be := working(h)
	h.b.Close()
	h.rex.CloseByUser(be.block) // nobody's listening
	h.restartBroker()
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Fatalf("backend = %s", st)
	}
	if n := h.launchesOf("backend-agent"); n != 1 {
		t.Errorf("backend launched %d times", n)
	}
	if tk := h.task("t-1"); tk["status"] != wire.TaskFailed || !strings.Contains(tk["error"].(string), "closed while the agentyard daemon was down") {
		t.Errorf("t-1 = %v", tk)
	}
	if h.running("backend-agent") {
		t.Error("backend's VM is still running")
	}
	sendNoWait(h, "frontend", "backend", "again")
	h.advance(3 * time.Second)
	if n := h.launchesOf("backend-agent"); n != 2 {
		t.Errorf("a new task: %d launches", n)
	}
}

// B2 startup sweep: a VM labelled as this home's agent that runs while the
// agent is stopped is stopped at start; one that isn't this home's (another
// home's create args, or no agentyard labels) is left alone.
func TestStartupSweep(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	h.b.Stop("backend")
	h.b.Close()
	h.vm.Start(context.Background(), "backend-agent") // started again behind agentyard's back
	h.vm.Put(driver.Machine{Name: "frontend-agent", Running: true, Labels: map[string]string{spec.LabelAgent: "frontend", spec.LabelCreate: "0ther0home00"}})
	h.vm.Put(driver.Machine{Name: "infra-agent", Running: true})
	h.restartBroker()
	h.advance(time.Second)
	if h.running("backend-agent") {
		t.Error("backend's VM is still running")
	}
	if !h.running("frontend-agent") || !h.running("infra-agent") {
		t.Errorf("a VM that isn't ours was stopped: %v", h.vm.Calls())
	}
}

// PLAN "Stops and restarts": hooks from a stopped agent's old session
// don't bring it back (a SessionStart still gets its brief).
func TestStoppedAgentHooksIgnored(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	h.b.Stop("backend")
	h.advance(time.Second)
	h.hookAt("backend", "UserPromptSubmit", map[string]any{"prompt": "late"})
	h.hookAt("backend", "Stop", nil)
	h.advance(3 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Errorf("backend = %s", st)
	}
	if n := len(h.audited("hook_ignored")); n != 2 {
		t.Errorf("%d hooks ignored", n)
	}
}

// PLAN "reset": the agent's open tasks fail (sent to it) or are cancelled
// (sent by it), and replies held for it are dropped, so the fresh agent
// gets no stale work.
func TestReset(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	sendNoWait(h, "frontend", "backend", "one") // t-1: backend replies while frontend is stopped
	sendNoWait(h, "frontend", "backend", "two") // t-2: open when frontend is reset
	h.advance(3 * time.Second)
	h.b.Stop("frontend")
	mustReply(t, h, "backend", "t-1")
	h.advance(time.Second)
	if _, _, _, err := h.b.Reset("backend"); err == nil {
		t.Error("reset of a running agent: no error")
	}
	sendNoWait(h, "backend", "frontend", "three") // t-3, for the stopped frontend: not yet started
	failed, cancelled, dropped, err := h.b.Reset("frontend")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(failed, []string{"t-3"}) || !slices.Equal(cancelled, []string{"t-2"}) || !slices.Equal(dropped, []string{"t-1"}) {
		t.Errorf("reset: failed %v cancelled %v dropped %v", failed, cancelled, dropped)
	}
	h.advance(5 * time.Second)
	if n := h.launchesOf("frontend-agent"); n != 1 {
		t.Errorf("frontend launched %d times", n)
	}
	h.b.Up("frontend")
	h.advance(5 * time.Second)
	if p := h.pastes("frontend"); len(p) != 0 {
		t.Errorf("the fresh frontend got %q", p)
	}
	if tk := h.task("t-2"); tk["status"] != wire.TaskCanceled {
		t.Errorf("t-2 = %v", tk)
	}
}
