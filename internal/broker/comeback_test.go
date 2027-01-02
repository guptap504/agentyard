package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

func withKillStore() option {
	return func(_ *harness, c *Config) { c.Store = &killStore{Store: c.Store} }
}

// ended ends the daemon in order: it writes what it has.
func (h *harness) ended() {
	h.b.Close()
	h.cfg.Store.Flush()
}

// killed ends the daemon at once, after what it wrote by now.
func (h *harness) killed() {
	h.cfg.Store.(*killStore).Flush()
	h.kill()
}

// reboot is the computer starting again, with a new daemon: no sandbox runs,
// and Rex has the windows as plain shells, or, with gone, not at all.
func (h *harness) reboot(gone bool) {
	h.t.Helper()
	for _, a := range h.b.agentList() {
		h.vm.StopMachine(vmName(a.spec))
		if blk := a.block.ID; gone && blk != "" {
			h.rex.CloseByUser(blk)
		}
	}
	h.rex.RestartServer()
	if _, ok := h.cfg.Store.(*killStore); ok {
		h.kill() // it heard nothing of that
	}
	h.restartBroker()
}

// starting counts the agents that are starting, or about to, but not those
// that wait for their turn.
func (h *harness) starting() (n int) {
	h.b.mu.Lock()
	defer h.b.mu.Unlock()
	for _, a := range h.b.agents {
		if a.spawning || a.taken || a.block.ID != "" && a.m.State(h.clk.Now()) == state.Starting {
			n++
		}
	}
	return n
}

// The computer went down with one agent idle and one at a task: both come
// back in their conversation, and the task goes on instead of failing.
func TestAgentsComeBackAfterAReboot(t *testing.T) {
	for name, c := range map[string]struct {
		end  func(*harness)
		gone bool
	}{
		"shut down in order":         {(*harness).ended, false},
		"lost its power":             {(*harness).killed, false},
		"and Rex forgot its windows": {(*harness).killed, true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, withStore(), withKillStore())
			working(h)
			c.end(h)
			h.reboot(c.gone)
			if l := h.live("frontend"); l["state"] != "starting" {
				t.Errorf("before its turn: %v", l)
			}
			h.advance(5 * time.Second)
			for _, a := range []string{"frontend", "backend"} {
				if n := h.launchesOf(a + "-agent"); n != 2 {
					t.Errorf("%s launched %d times", a, n)
				}
			}
			for _, l := range h.rex.Launches()[2:] {
				if slices.Contains(l.Argv, "claude") && !slices.Contains(l.Argv, "--continue") {
					t.Errorf("not in its conversation: %q", l.Argv)
				}
			}
			if f, b := h.state("frontend"), h.state("backend"); f != state.Idle || b != state.Working {
				t.Errorf("frontend %s, backend %s", f, b)
			}
			if tk := h.task("t-1"); tk["status"] != wire.TaskWorking {
				t.Errorf("t-1 = %v", tk)
			}
			if n := h.launchesOf("infra-agent"); n != 0 {
				t.Error("infra, which never ran, was started")
			}
		})
	}
}

// Whatever stopped an agent, short of the computer going down, it stays
// stopped after a reboot.
func TestStoppedAgentsStayStopped(t *testing.T) {
	for name, stop := range map[string]func(*harness, *fakeClaude){
		"agentyard stop": func(h *harness, _ *fakeClaude) { _ = h.b.Stop("backend") },
		"agentyard down": func(h *harness, _ *fakeClaude) { _ = h.b.stopAs("backend", "down") },
		"idle_timeout":   func(h *harness, _ *fakeClaude) { _ = h.b.stopAs("backend", idleStopWhy) },
		"window closed":  func(h *harness, be *fakeClaude) { h.rex.CloseByUser(be.block) },
		"session closed": func(h *harness, be *fakeClaude) { h.rex.KillSession("backend") },
		"/exit": func(h *harness, be *fakeClaude) {
			h.hookAt("backend", "SessionEnd", map[string]any{"reason": "prompt_input_exit"})
			h.rex.ExitWith(be.block, 0)
		},
		"it ended by itself long before": func(h *harness, be *fakeClaude) {
			h.rex.Exit(be.block)
			h.advance(endedWith + time.Second)
		},
	} {
		for how, end := range map[string]func(*harness){"in order": (*harness).ended, "killed": (*harness).killed} {
			t.Run(name+" "+how, func(t *testing.T) {
				h := newHarness(t, withStore(), withKillStore())
				be := h.up("backend")
				stop(h, be)
				h.advance(0) // the computer goes down right after
				end(h)
				h.reboot(false)
				h.advance(time.Minute)
				if st, n := h.state("backend"), h.launchesOf("backend-agent"); st != state.Stopped || n != 1 {
					t.Errorf("%s, %d launches", st, n)
				}
			})
		}
	}
}

// A computer that shuts down in order ends the harness first, and the daemon
// hears of it. That agent ran when it went down all the same. With the same
// Rex server after, only the daemon was restarted: it ended by itself.
func TestEndedAsTheComputerWentDown(t *testing.T) {
	for name, end := range map[string]func(*harness){"in order": (*harness).ended, "killed": (*harness).killed} {
		for _, reboot := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s reboot %v", name, reboot), func(t *testing.T) {
				h := newHarness(t, withStore(), withKillStore())
				h.hookAt("backend", "SessionEnd", nil) // of nothing: no harm
				be := h.up("backend")
				h.hookAt("backend", "SessionEnd", map[string]any{"reason": "other"})
				h.rex.ExitWith(be.block, 143)
				h.advance(time.Second)
				end(h)
				want, st := 1, state.Stopped
				if reboot {
					h.reboot(false)
					want, st = 2, state.Idle
				} else {
					h.restartBroker()
				}
				h.advance(5 * time.Second)
				if got, n := h.state("backend"), h.launchesOf("backend-agent"); got != st || n != want {
					t.Errorf("%s, %d launches; want %s, %d", got, n, st, want)
				}
			})
		}
	}
}

// manyMesh is n unlinked projects, p0 and up.
func manyMesh(n int) option {
	return func(h *harness, c *Config) {
		y := "version: 1\nprojects:\n"
		for i := range n {
			p := fmt.Sprintf("p%d", i)
			gitRepo(h.t, filepath.Join(h.root, p))
			y += "  " + p + ": { path: $ROOT/" + p + " }\n"
		}
		withMesh(y)(h, c)
	}
}

// Many agents come back two at a time. One that never gets there, or waits
// for an answer, doesn't hold up the rest for good.
func TestManyComeBackInTurn(t *testing.T) {
	h := newHarness(t, withStore(), manyMesh(7))
	for i := range 7 {
		h.up(fmt.Sprintf("p%d", i))
	}
	h.claude("p0").noStart = true
	h.claude("p1").noStart = true
	h.b.Close()
	h.reboot(false)
	most := 0
	up := func() (n int) {
		for i := 2; i < 7; i++ {
			if h.state(fmt.Sprintf("p%d", i)) == state.Idle {
				n++
			}
		}
		return n
	}
	for range 60 * 10 {
		h.advance(100 * time.Millisecond)
		most = max(most, h.starting())
	}
	if most != startsAtOnce {
		t.Errorf("%d started at once", most)
	}
	h.advance(5 * time.Minute)
	if n := up(); n != 5 {
		t.Errorf("%d of 5 are up", n)
	}
}

// While agents wait for their turn: one you start doesn't wait, one you stop
// or remove isn't started, and a daemon that ends again forgets none.
func TestWaitingForItsTurn(t *testing.T) {
	setup := func(t *testing.T) *harness {
		h := newHarness(t, withStore(), withKillStore(), manyMesh(6))
		for i := range 6 {
			h.up(fmt.Sprintf("p%d", i))
		}
		h.claude("p0").noStart, h.claude("p1").noStart = true, true
		h.killed()
		h.reboot(false)
		h.advance(time.Second)
		for i := range 6 {
			want := 1
			if i < startsAtOnce {
				want = 2
			}
			if n := h.launchesOf(fmt.Sprintf("p%d-agent", i)); n != want {
				t.Fatalf("p%d launched %d times, want %d", i, n, want)
			}
		}
		if l := h.live("p5"); l["state"] != "starting" {
			t.Fatalf("p5 waits: %v", l)
		}
		return h
	}
	launches := func(h *harness, p string) int { return h.launchesOf(p + "-agent") }

	t.Run("started and stopped and removed", func(t *testing.T) {
		h := setup(t)
		if err := h.b.Up("p5"); err != nil {
			t.Fatal(err)
		}
		if err := h.b.Stop("p4"); err != nil {
			t.Fatal(err)
		}
		if err := h.b.Restart("p3"); err != nil {
			t.Fatal(err)
		}
		if l := h.live("p4"); l["state"] != "stopped" {
			t.Errorf("p4, stopped: %v", l)
		}
		h.advance(time.Second)
		if a, b := launches(h, "p5"), launches(h, "p3"); a != 2 || b != 2 {
			t.Errorf("asked for, but p5 launched %d times, p3 %d", a, b)
		}
		less := *h.b.Mesh()
		less.Projects = slices.DeleteFunc(slices.Clone(less.Projects), func(p *config.Project) bool { return p.Name == "p2" })
		h.b.SetMesh(&less)
		h.advance(10 * time.Minute)
		if a, b := launches(h, "p4"), launches(h, "p2"); a != 1 || b != 1 {
			t.Errorf("p4, stopped, launched %d times; p2, removed, %d", a, b)
		}
	})
	for name, end := range map[string]func(*harness){"in order": (*harness).ended, "killed": (*harness).killed} {
		for _, reboot := range []bool{false, true} {
			t.Run(fmt.Sprintf("the daemon ends %s reboot %v", name, reboot), func(t *testing.T) {
				h := setup(t)
				end(h)
				h.claude("p0").noStart, h.claude("p1").noStart = false, false
				if reboot {
					h.reboot(true)
				} else {
					h.restartBroker()
				}
				h.advance(time.Minute)
				for i := 2; i < 6; i++ {
					p := fmt.Sprintf("p%d", i)
					if st, n := h.state(p), launches(h, p); st != state.Idle || n != 2 {
						t.Errorf("%s: %s after %d launches", p, st, n)
					}
				}
			})
		}
	}
}

// A start that takes the daemon with it (no memory left, say) is tried once
// more, and then that agent says so, and the others come back.
func TestAStartThatEndsTheDaemon(t *testing.T) {
	h := newHarness(t, withStore(), withKillStore())
	h.up("backend")
	h.up("frontend")
	h.killed()
	h.rex.OnLaunch = func(l fake.Launch) {
		if flagValue(l.Argv, "--name") == "backend-agent" && slices.Contains(l.Argv, "claude") {
			h.killed()
			return
		}
		h.onLaunch(l)
	}
	launches := func() int { return h.launchesOf("backend-agent") }
	h.reboot(true)
	h.advance(time.Second)
	if n := launches(); n != 2 {
		t.Fatalf("backend launched %d times", n)
	}
	for range 3 {
		h.reboot(true)
		h.advance(time.Minute)
	}
	if n := launches(); n != 3 {
		t.Errorf("backend launched %d times: each time it ended the daemon", n)
	}
	if l := h.live("backend"); l["state"] != "error" || !strings.Contains(fmt.Sprint(l["start_error"]), "start it again") {
		t.Errorf("backend = %v", l)
	}
	if st := h.state("frontend"); st != state.Idle {
		t.Errorf("frontend = %s", st)
	}
}

// Coming back that fails is retried as any start is: later and later. It's
// still to come back when the daemon is restarted meanwhile.
func TestComingBackFails(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	h.b.Close()
	starts := 0
	h.reboot(true)
	fail := func() {
		if calls := h.vm.Calls(); slices.Contains(calls[max(0, len(calls)-3):], "start backend-agent") {
			starts++
		}
	}
	for range 60 * 4 {
		h.vm.Fail["start"] = errors.New("smolvm is busy")
		was := len(h.vm.Calls())
		h.advance(time.Second)
		if len(h.vm.Calls()) != was {
			fail()
		}
	}
	if starts < 2 || starts > 5 {
		t.Errorf("%d tries in 4 minutes", starts)
	}
	delete(h.vm.Fail, "start")
	h.restartBroker()
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Idle {
		t.Errorf("backend = %s", st)
	}
}

// A project taken out of mesh.yaml while the computer was off isn't started,
// and is forgotten.
func TestRemovedDoesNotComeBack(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	h.b.Close()
	h.cfg.Mesh = parseMesh(t, h.root, "version: 1\nprojects:\n  frontend: { path: $ROOT/frontend }\n")
	h.reboot(false)
	h.advance(time.Minute)
	if n := h.launchesOf("backend-agent"); n != 1 {
		t.Errorf("backend launched %d times", n)
	}
	if s, _ := h.b.Spec("backend"); s != nil {
		t.Error("backend is still there")
	}
}

// The first reboot after an update: the record is an older daemon's.
func TestOlderRecordComesBack(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	h.b.Close()
	h.cfg.Store.Flush()
	rows, err := h.cfg.Store.Load(keyAgent + "backend")
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	var rec map[string]any
	if err := json.Unmarshal(rows[keyAgent+"backend"], &rec); err != nil {
		t.Fatal(err)
	}
	if rec["under"] == nil {
		t.Fatalf("no under in %v", rec)
	}
	delete(rec, "under")
	raw, _ := json.Marshal(rec)
	h.cfg.Store.Put(keyAgent+"backend", raw)
	h.reboot(true)
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Idle {
		t.Errorf("backend = %s", st)
	}
}

// rex: vm: its own Rex server went with the VM, so the daemon's tells. A VM
// that stopped alone, while the daemon was away, is a stop as before.
func TestRexVMComesBack(t *testing.T) {
	for _, reboot := range []bool{true, false} {
		h := newHarness(t, withStore(), withVMRex(), backendWith("rex: vm"))
		s, _ := spec.Resolve(h.mesh, "backend")
		h.tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
		old := h.up("backend").block
		h.b.Close()
		h.vm.StopMachine("backend-agent")
		h.vmrex.Gone()
		h.vmrex.Back(true)
		want := state.Stopped
		if reboot {
			h.rex.RestartServer()
			want = state.Idle
		}
		h.restartBroker()
		h.advance(5 * time.Second)
		if st := h.state("backend"); st != want {
			t.Errorf("reboot %v: %s", reboot, st)
		}
		if cl := h.vmrex.Closes(); reboot && !slices.Contains(cl, old) {
			t.Errorf("its old window, a plain shell now, is still there: closed %q", cl)
		}
	}
}
