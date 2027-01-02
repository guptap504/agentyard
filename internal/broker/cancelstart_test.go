package broker

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// building starts backend with its template missing and holds the build
// open, as a VM's first boot does, until release or the start's context
// ends (finish: the build ends well even then, a start that won the race
// with a stop). It returns once the build is under way, and a channel
// closed when the advance that runs the start is over.
func building(h *harness, start func(), finish bool) (release func(), over <-chan struct{}) {
	h.t.Helper()
	s, _ := spec.Resolve(h.mesh, "backend")
	h.tpl.Forget(s.TemplateHash())
	in, rel := make(chan struct{}), make(chan struct{})
	h.tpl.Hold = func(ctx context.Context) error {
		h.tpl.Hold = nil // the next build (a restart's) runs straight through
		close(in)
		select {
		case <-rel:
			return nil
		case <-ctx.Done():
			if finish {
				return nil
			}
			return ctx.Err()
		}
	}
	start()
	done := make(chan struct{})
	go func() { h.advance(3 * time.Second); close(done) }()
	select {
	case <-in:
	case <-time.After(5 * time.Second):
		h.t.Fatal("the build never started")
	}
	var once bool
	return func() {
		if !once {
			once = true
			close(rel)
		}
	}, done
}

func wait(t *testing.T, over <-chan struct{}) {
	t.Helper()
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		t.Fatal("the start never ended")
	}
}

// A stop while the agent's VM template builds cancels the start: nothing
// of it is left running, it isn't retried, and it stays stopped (it used
// to carry on and bring the agent up after the stop).
func TestStopCancelsAStart(t *testing.T) {
	h := newHarness(t)
	release, over := building(h, func() {
		if err := h.b.Up("backend"); err != nil {
			t.Fatal(err)
		}
	}, false)
	defer release()
	if st := h.state("backend"); st != state.Building && st != state.Starting {
		t.Fatalf("during the build: %s", st)
	}
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	wait(t, over)
	h.advance(5 * time.Minute) // no retry comes
	if st := h.state("backend"); st != state.Stopped {
		t.Errorf("after the stop: %s", st)
	}
	if n := h.launchesOf("backend-agent"); n != 0 {
		t.Errorf("backend launched %d times", n)
	}
	s, _ := spec.Resolve(h.mesh, "backend")
	if have, _ := h.tpl.Have(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()}); have {
		t.Error("the cancelled build was kept as built")
	}
	if c, f := len(h.audited("spawn_cancelled")), len(h.audited("spawn_failed")); c != 1 || f != 0 {
		t.Errorf("audit: %d cancelled, %d failed", c, f)
	}
	// A start afterwards starts it afresh.
	h.up("backend")
}

// A stop while the agent starts for a task fails the task back to its
// sender, as any stop does.
func TestStopCancelsAStartForATask(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	release, over := building(h, func() { sendNoWait(h, "frontend", "backend", taskMsg) }, false)
	defer release()
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	wait(t, over)
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Errorf("backend = %s", st)
	}
	if tk := h.task("t-1"); tk["status"] != wire.TaskFailed || tk["error"] != stoppedByUser {
		t.Errorf("t-1 = %v", tk)
	}
	if p := h.pastes("frontend"); len(p) != 1 || !strings.Contains(p[0], "failed: stopped by user") {
		t.Errorf("frontend got %q", p)
	}
	h.advance(5 * time.Minute)
	if n := h.launchesOf("backend-agent"); n != 0 {
		t.Errorf("backend launched %d times", n)
	}
}

// A restart while the agent starts cancels that start and starts it again
// (it used to be refused: "try again once it's up").
func TestRestartWhileStarting(t *testing.T) {
	evs := &eventLog{}
	h := newHarness(t, withEvents(evs))
	release, over := building(h, func() {
		if err := h.b.Up("backend"); err != nil {
			t.Fatal(err)
		}
	}, false)
	defer release()
	if err := h.b.Restart("backend"); err != nil {
		t.Fatalf("restart while starting: %v", err)
	}
	wait(t, over)
	h.advance(3 * time.Second)
	if st := h.state("backend"); st != state.Idle {
		t.Errorf("after the restart: %s", st)
	}
	if n := h.launchesOf("backend-agent"); n != 1 {
		t.Errorf("backend launched %d times", n)
	}
	// Whoever follows the start (agentyard up or restart, the app) sees
	// one final event, the restart's ready: the cancelled start isn't a
	// failure.
	var finals []string
	for _, e := range evs.take("backend") {
		if e.Final() {
			finals = append(finals, string(e.Op)+" "+e.Step+" "+string(e.Status))
		}
	}
	if len(finals) != 1 || finals[0] != "restart ready ok" {
		t.Errorf("final events: %q", finals)
	}
}

// Stop, then start, while the agent starts: it ends up running, once.
func TestStopThenStartWhileStarting(t *testing.T) {
	h := newHarness(t)
	release, over := building(h, func() {
		if err := h.b.Up("backend"); err != nil {
			t.Fatal(err)
		}
	}, false)
	defer release()
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	wait(t, over)
	h.advance(3 * time.Second)
	if st := h.state("backend"); st != state.Idle {
		t.Errorf("after stop and start: %s", st)
	}
	if n := h.launchesOf("backend-agent"); n != 1 {
		t.Errorf("backend launched %d times", n)
	}
}

// What's asked last counts, also between the end of a cancelled start and what
// was asked while it ran: a start there isn't undone by the stop before it.
func TestAskedAsACancelledStartEnds(t *testing.T) {
	stop, up := (*Broker).Stop, (*Broker).Up
	restart := (*Broker).Restart
	for _, c := range []struct {
		name        string
		first, then func(*Broker, string) error
		launches    int
	}{
		{"a start after a stop", stop, up, 1},
		{"a restart after a stop", stop, restart, 1},
		{"a stop after a restart", restart, stop, 0},
		{"a stop after a stop", stop, stop, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.b.beforeAfterCancel = func() {
				h.b.beforeAfterCancel = nil
				if err := c.then(h.b, "backend"); err != nil {
					t.Error(err)
				}
			}
			release, over := building(h, func() {
				if err := h.b.Up("backend"); err != nil {
					t.Fatal(err)
				}
			}, false)
			defer release()
			if err := c.first(h.b, "backend"); err != nil {
				t.Fatal(err)
			}
			wait(t, over)
			h.advance(5 * time.Minute)
			want := state.Stopped
			if c.launches > 0 {
				want = state.Idle
			}
			if st := h.state("backend"); st != want {
				t.Errorf("it's %s, not %s", st, want)
			}
			if n := h.launchesOf("backend-agent"); n != c.launches {
				t.Errorf("launched %d times, not %d", n, c.launches)
			}
		})
	}
}

// A start that wins the race (its last step ends as the stop comes) is
// stopped as soon as it's up: its window closes and its VM stops.
func TestStopAfterAStartWonTheRace(t *testing.T) {
	h := newHarness(t)
	release, over := building(h, func() {
		if err := h.b.Up("backend"); err != nil {
			t.Fatal(err)
		}
	}, true)
	defer release()
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	wait(t, over)
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Errorf("backend = %s", st)
	}
	if !slices.Contains(h.vm.Calls(), "stop backend-agent") {
		t.Errorf("VM not stopped: %v", h.vm.Calls())
	}
	h.advance(5 * time.Minute)
	if st := h.state("backend"); st != state.Stopped {
		t.Errorf("later: %s", st)
	}
}

// A stop as Rex makes the agent's window: the window is closed again. (The
// command that made it was killed, so nobody knew of the window, and the
// harness ran on in it.)
func TestStopAsTheWindowIsMade(t *testing.T) {
	for _, tabs := range []bool{false, true} { // in a new session, and in one with a shell left
		h := newHarness(t)
		if tabs {
			h.up("backend")
			if _, err := h.rex.UserTab("backend", true); err != nil {
				t.Fatal(err)
			}
			if err := h.b.Stop("backend"); err != nil {
				t.Fatal(err)
			}
			h.advance(5 * time.Second)
		}
		asked := false
		h.rex.OnAnswer = func(ctx context.Context) error {
			if !asked {
				asked = true
				if err := h.b.Stop("backend"); err != nil {
					t.Error(err)
				}
			}
			return ctx.Err()
		}
		if err := h.b.Up("backend"); err != nil {
			t.Fatal(err)
		}
		h.advance(5 * time.Minute)
		if !asked {
			t.Fatal("it never launched")
		}
		if st := h.state("backend"); st != state.Stopped {
			t.Errorf("tabs %v: after the stop: %s", tabs, st)
		}
		ls := h.rex.Launches()
		if _, up := h.rex.BlockArgv(ls[len(ls)-1].Block.ID); up {
			t.Errorf("tabs %v: the window that was being made is still there", tabs)
		}
	}
}

// A stop, or the project's removal, while a restart is stopping the
// harness: it stays stopped. (The restart started it again, a removed
// project's agent too.)
func TestStopWhileARestartStops(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(h *harness)
		up   bool
	}{
		{"stop", func(h *harness) { _ = h.b.Stop("backend") }, false},
		{"removed", func(h *harness) {
			h.b.SetMesh(parseMesh(t, h.root, "version: 1\nprojects:\n  frontend: { path: $ROOT/frontend }\n"))
		}, false},
		{"stop, then start", func(h *harness) { _ = h.b.Stop("backend"); _ = h.b.Up("backend") }, true},
	} {
		h := newHarness(t)
		h.up("backend")
		n := h.launchesOf("backend-agent")
		h.rex.OnClose = func(string) {
			h.rex.OnClose = nil
			tc.do(h)
		}
		if err := h.b.Restart("backend"); err != nil {
			t.Fatal(err)
		}
		h.advance(5 * time.Minute)
		if again := h.launchesOf("backend-agent") > n; again != tc.up {
			t.Errorf("%s: started again: %v, want %v", tc.name, again, tc.up)
		}
	}
}

// A project removed while its agent starts: the start is cancelled. (It
// ran on, in no list, until its machine restarted.)
func TestRemovedWhileStarting(t *testing.T) {
	h := newHarness(t)
	release, over := building(h, func() {
		if err := h.b.Up("backend"); err != nil {
			t.Fatal(err)
		}
	}, false)
	defer release()
	h.b.SetMesh(parseMesh(t, h.root, "version: 1\nprojects:\n  frontend: { path: $ROOT/frontend }\n"))
	wait(t, over)
	h.advance(5 * time.Minute)
	if n := h.launchesOf("backend-agent"); n != 0 {
		t.Errorf("backend launched %d times", n)
	}
}

// A daemon that ends in order while a template is built (an update, say)
// goes on with the start when it's back.
func TestStartGoesOnAfterTheDaemon(t *testing.T) {
	h := newHarness(t, withStore())
	release, over := building(h, func() {
		if err := h.b.Up("backend"); err != nil {
			t.Fatal(err)
		}
	}, false)
	h.b.Close()
	release()
	<-over
	h.restartBroker()
	eventually(t, "it's up", func() bool {
		h.advance(500 * time.Millisecond)
		return h.state("backend") == state.Idle
	})
}

// A daemon that's killed while a template is built (its computer ran out of
// memory, say) starts the agent once more. Killed in that one too, it leaves
// an agent that says so, not one that's just stopped as if nobody had started
// it, and doesn't start it again by itself.
func TestStartCutShort(t *testing.T) {
	h := newHarness(t, withStore(), withKillStore())
	cut := func(start func()) {
		t.Helper()
		release, over := building(h, start, false)
		h.advance(10 * time.Second)
		h.killed()
		release()
		<-over
		h.kill() // what that start came to is written by nobody
	}
	up := func() {
		if err := h.b.Up("backend"); err != nil {
			t.Fatal(err)
		}
	}
	cut(up)
	h.restartBroker()
	eventually(t, "it's up by itself", func() bool {
		h.advance(500 * time.Millisecond)
		return h.state("backend") == state.Idle
	})
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	cut(up) // a later one counts anew
	cut(h.restartBroker)
	h.restartBroker()
	for range 2 {
		h.advance(time.Minute)
		l := h.live("backend")
		if why, _ := l["start_error"].(string); l["state"] != "error" || !strings.Contains(why, "start it again") {
			t.Fatalf("after a start that was cut short: %v", l)
		}
		h.restartBroker() // it's still so
	}
	n := h.claude("backend").launches
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it's up", func() bool {
		h.advance(500 * time.Millisecond)
		return h.state("backend") == state.Idle
	})
	if l := h.live("backend"); l["start_error"] != nil || h.claude("backend").launches != n+1 {
		t.Errorf("started again: %v, %d launches", l, h.claude("backend").launches-n)
	}
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.restartBroker()
	h.advance(time.Second)
	if l := h.live("backend"); l["state"] != "stopped" {
		t.Errorf("stopped by a person: %v", l)
	}
}
