package broker

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// roomMesh has backend with four subagents, and its settings for them.
func roomMesh(settings string) string {
	return fmt.Sprintf(`
version: 1
projects:
  frontend: { path: $ROOT/frontend }
  backend:
    path: $ROOT/backend
    %s
    subagents: { a: {}, b: {}, c: {}, d: {} }
peers:
  frontend: [backend]
`, settings)
}

func (h *harness) states(names string) string {
	var out []string
	for _, n := range strings.Fields(names) {
		out = append(out, string(h.state("backend/"+n)))
	}
	return strings.Join(out, " ")
}

// subDone has the subagent reply to its task and end its turn.
func (h *harness) subDone(name, id string) {
	h.t.Helper()
	h.mustCall("backend/"+name, wire.MethodReply, map[string]any{"task_id": id, "summary": "done"})
	h.stop("backend/"+name, 0)
}

// Left alone, a subagent stops after its main agent's subagent_idle_timeout,
// 5 minutes if it's not said, however it was started; the main agent doesn't.
func TestSubagentIdleTimeout(t *testing.T) {
	for _, c := range []struct {
		set         string
		runs, stops time.Duration // 0: never
	}{
		{"", 4*time.Minute + 50*time.Second, 5*time.Minute + 5*time.Second},
		{"subagent_idle_timeout: 1h", 59 * time.Minute, 61 * time.Minute},
		{"idle_timeout: 1m", 4 * time.Minute, 6 * time.Minute}, // the main agent's own
		{"subagent_idle_timeout: off", 5 * time.Hour, 0},
	} {
		t.Run(c.set, func(t *testing.T) {
			h := newHarness(t, withMesh(roomMesh(c.set)))
			h.up("backend")
			h.up("backend/a") // by hand, and looked at a while
			a := h.claude("backend/a")
			h.rex.AttachTerminal(a.session, a.block)
			h.advance(10 * time.Minute)
			if c.runs > 0 && h.state("backend/a") != state.Idle {
				t.Fatal("it stopped while on screen")
			}
			h.rex.AttachTerminal(a.session)
			h.advance(c.runs)
			if st := h.state("backend/a"); st != state.Idle {
				t.Fatalf("after %v: %s", c.runs, st)
			}
			if c.stops == 0 {
				return
			}
			h.advance(c.stops - c.runs)
			if st := h.state("backend/a"); st != state.Stopped {
				t.Fatalf("after %v: %s", c.stops, st)
			}
			if st := h.state("backend"); st != state.Idle || h.vmCalls("stop") != 0 {
				t.Errorf("the main agent is %s", st)
			}
			// The next message brings it back.
			h.up("frontend")
			sendNoWait(h, "frontend", "backend/a", "more")
			h.advance(2 * time.Second)
			if st := h.state("backend/a"); st != state.Working {
				t.Errorf("after a message: %s", st)
			}
		})
	}
	t.Run("a change applies at once", func(t *testing.T) {
		h := newHarness(t, withMesh(roomMesh("subagent_idle_timeout: 1h")))
		h.up("backend/a")
		h.advance(10 * time.Minute)
		h.b.SetMesh(parseMesh(t, h.root, roomMesh("subagent_idle_timeout: 2m")))
		h.advance(5 * time.Second)
		if st := h.state("backend/a"); st != state.Stopped {
			t.Errorf("it's %s", st)
		}
	})
	t.Run("text left in it", func(t *testing.T) {
		h := newHarness(t, withMesh(roomMesh("subagent_idle_timeout: 1m")))
		h.up("backend/a")
		h.b.Keys("backend/a", false)
		h.advance(3 * time.Minute)
		if st := h.state("backend/a"); st != state.Idle {
			t.Errorf("with text in it, it's %s", st)
		}
		h.b.Keys("backend/a", true)
		h.human("backend/a", "that text")
		h.advance(3 * time.Minute)
		if st := h.state("backend/a"); st != state.Working {
			t.Errorf("working, it's %s", st)
		}
		h.stop("backend/a", 0)
		h.advance(2 * time.Minute)
		if st := h.state("backend/a"); st != state.Stopped {
			t.Errorf("done, it's %s", st)
		}
	})
}

// Messages have so many run at once: others wait, the first first.
func TestMaxRunningSubagents(t *testing.T) {
	var log eventLog
	h := newHarness(t, withMesh(roomMesh("max_running_subagents: 2")), withEvents(&log))
	h.up("frontend")
	id := map[string]string{}
	for _, n := range []string{"a", "b", "d", "c"} {
		id[n] = sendNoWait(h, "frontend", "backend/"+n, "work")
		h.advance(time.Second)
	}
	h.advance(5 * time.Second)
	if got := h.states("a b c d"); got != "working working stopped stopped" {
		t.Fatal(got)
	}
	queued := 0
	for _, e := range eventsOf(log.all(), progress.OpTasks, progress.StepTaskQueued) {
		if strings.Contains(e.Msg, "2 subagents run at once (max_running_subagents)") {
			queued++
		}
	}
	if queued != 2 {
		t.Errorf("the senders hear of it %d times", queued)
	}
	if got := h.mustCall("frontend", wire.MethodGetTask, wire.TaskIDParams{TaskID: id["c"]}); !strings.Contains(fmt.Sprint(got), "it starts when one of them is done") {
		t.Errorf("its task says %v", got)
	}

	// One that's done makes room, for the one that waited longest, without
	// its idle timeout; not at once, as its sender may have more.
	h.subDone("a", id["a"])
	h.advance(5 * time.Second)
	if got := h.states("a b c d"); got != "idle working stopped stopped" {
		t.Fatal(got)
	}
	h.advance(10 * time.Second)
	if got := h.states("a b c d"); got != "stopped working stopped working" {
		t.Fatal(got)
	}
	if es, _ := h.aud.Query(context.Background(), audit.Filter{Agent: "backend/a", Kind: "room_made"}); len(es) != 1 || es[0].Detail["for"] != "backend/d" {
		t.Errorf("the log: %+v", es)
	}
	// One that's on screen stays; the next that's free goes.
	h.subDone("b", id["b"])
	b := h.claude("backend/b")
	h.rex.AttachTerminal(b.session, b.block)
	h.advance(30 * time.Second)
	if got := h.states("a b c d"); got != "stopped idle stopped working" {
		t.Fatal(got)
	}
	h.subDone("d", id["d"])
	h.advance(15 * time.Second)
	if got := h.states("a b c d"); got != "stopped idle working stopped" {
		t.Fatal(got)
	}
	// What the user starts, or sends now, doesn't wait.
	h.up("backend/d")
	next := sendNoWait(h, "frontend", "backend/a", "now")
	h.advance(2 * time.Second)
	if got := h.states("a"); got != "stopped" {
		t.Fatal(got)
	}
	if _, err := h.b.SendNow(next); err != nil {
		t.Fatal(err)
	}
	h.advance(2 * time.Second)
	if got := h.states("a b c d"); got != "working idle working idle" {
		t.Error(got)
	}
}

// Subagents that wait for each other, or for the user, don't keep what they
// wait for from running.
func TestMaxRunningSubagentsIsNoDeadlock(t *testing.T) {
	h := newHarness(t, withMesh(roomMesh("max_running_subagents: 1")))
	h.up("frontend")
	sendNoWait(h, "frontend", "backend/a", "work")
	h.advance(2 * time.Second)
	sendNoWait(h, "backend/a", "backend/b", "help")
	h.advance(2 * time.Second)
	sendNoWait(h, "backend/b", "backend/c", "help")
	h.advance(2 * time.Second)
	if got := h.states("a b c"); got != "working working working" {
		t.Fatal(got)
	}
	sendNoWait(h, "frontend", "backend/d", "work")
	h.advance(5 * time.Second)
	if got := h.states("d"); got != "stopped" {
		t.Fatal(got)
	}
	h.hookAt("backend/c", "PermissionRequest", map[string]any{"tool_name": "Bash"})
	h.advance(5 * time.Second)
	if got := h.states("c d"); got != "blocked working" {
		t.Error(got)
	}
}

// A higher limit applies to those that wait already.
func TestMaxRunningSubagentsChanges(t *testing.T) {
	h := newHarness(t, withMesh(roomMesh("max_running_subagents: 1")), withStore())
	h.up("frontend")
	for _, n := range []string{"a", "b", "c", "d"} {
		sendNoWait(h, "frontend", "backend/"+n, "work")
		h.advance(time.Second)
	}
	h.advance(3 * time.Second)
	if got := h.states("a b c d"); got != "working stopped stopped stopped" {
		t.Fatal(got)
	}
	h.restartBroker()
	h.advance(3 * time.Second)
	if got := h.states("b c d"); got != "stopped stopped stopped" {
		t.Fatalf("after a daemon restart: %s", got)
	}
	h.b.SetMesh(parseMesh(t, h.root, roomMesh("max_running_subagents: 3")))
	h.advance(5 * time.Second)
	if got := h.states("b c d"); got != "working working stopped" {
		t.Fatal(got)
	}
	h.b.SetMesh(parseMesh(t, h.root, roomMesh(""))) // no limit
	h.advance(5 * time.Second)
	if got := h.states("b c d"); got != "working working working" {
		t.Error(got)
	}
}

// With no limit set they all run, but while the computer is short of memory
// one more waits for another to be done. They then start one by one, and with
// none to wait for one starts all the same.
func TestSubagentsWaitForMemory(t *testing.T) {
	var short atomic.Bool
	var log eventLog
	h := newHarness(t, withMesh(roomMesh("")), withEvents(&log), func(_ *harness, c *Config) { c.LowMemory = short.Load })
	h.up("frontend")
	short.Store(true)
	id := map[string]string{}
	for _, n := range []string{"a", "b", "c", "d"} {
		id[n] = sendNoWait(h, "frontend", "backend/"+n, "work")
		h.advance(time.Second)
	}
	h.advance(3 * time.Second)
	if got := h.states("a b c d"); got != "working stopped stopped stopped" {
		t.Fatal(got)
	}
	if got := fmt.Sprint(h.mustCall("frontend", wire.MethodGetTask, wire.TaskIDParams{TaskID: id["b"]})); !strings.Contains(got, "this computer is short of memory: it starts when there's room, or another subagent is done") {
		t.Errorf("its task says %v", got)
	}
	// One that's done makes room, without its idle timeout.
	h.subDone("a", id["a"])
	h.advance(15 * time.Second)
	if got := h.states("a b c d"); got != "stopped working stopped stopped" {
		t.Fatal(got)
	}
	short.Store(false)
	h.advance(10 * time.Second)
	if got := h.states("a b c d"); got != "stopped working working working" {
		t.Error(got)
	}
	if n := len(slices.DeleteFunc(eventsOf(log.all(), progress.OpTasks, progress.StepTaskQueued), func(e progress.Event) bool { return e.Detail["reason"] != "memory" })); n != 3 {
		t.Errorf("the senders hear of it %d times", n)
	}
}
