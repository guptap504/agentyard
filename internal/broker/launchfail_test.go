package broker

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
)

const staleExec = "Error: agent operation failed: run interactive: File exists (os error 17)"

func TestLaunchReason(t *testing.T) {
	for _, c := range []struct {
		lines []string
		want  string
	}{
		{[]string{"", staleExec, "", ""}, staleExec},
		{[]string{"booting", "sh: 1: claude: not found"}, "sh: 1: claude: not found"},
		{[]string{"a", "b", "c", "d", "e"}, "c d e"},
		{nil, ""},
	} {
		if got := launchReason(c.lines); got != c.want {
			t.Errorf("launchReason(%q) = %q, want %q", c.lines, got, c.want)
		}
	}
	if got := launchReason([]string{"error " + strings.Repeat("x", 1000)}); len(got) > maxLaunchErr+3 {
		t.Errorf("not cut: %d", len(got))
	}
}

// smolvm's broken exec: the VM is restarted once and the agent comes up,
// in the same start (its progress ends ready).
func TestLaunchStaleExecRestartsVM(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	c := h.claude("backend")
	h.mu.Lock()
	c.crashes, c.crash = 1, []string{staleExec}
	h.mu.Unlock()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "backend idle after the VM restart", func() bool {
		h.advance(500 * time.Millisecond)
		return h.state("backend") == state.Idle
	})
	evs := log.take("backend")
	var note bool
	for _, e := range evs {
		if e.Step == progress.StepRecover && strings.Contains(e.Msg, "exec is broken") {
			note = true
		}
		if e.Final() && e.Status == progress.Fail {
			t.Errorf("the start failed: %s", e.Msg)
		}
	}
	if !note {
		t.Errorf("no recovery note:\n%s", dump(evs))
	}
	calls := h.vm.Calls()
	if !slices.Contains(calls, "stop backend-agent") {
		t.Errorf("VM not restarted: %v", calls)
	}
	if h.claude("backend").launches != 2 {
		t.Errorf("launches %d", h.claude("backend").launches)
	}
	if l := h.live("backend"); l["start_error"] != nil {
		t.Errorf("a recovered start keeps no error: %v", l)
	}
}

// A harness that dies at launch for another reason: the window's words
// end the start, and the agent shows error with them until asked again.
func TestLaunchDiesWithReason(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	c := h.claude("backend")
	h.mu.Lock()
	c.crashes, c.crash = 5, []string{"booting", "sh: 1: claude: not found"}
	h.mu.Unlock()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	var fail *progress.Event
	eventually(t, "the start's failure", func() bool {
		h.advance(200 * time.Millisecond)
		for _, e := range log.take("backend") {
			if e.Final() && e.Status == progress.Fail {
				e := e
				fail = &e
			}
		}
		return fail != nil
	})
	if !strings.Contains(fail.Msg, "claude: not found") {
		t.Errorf("failure: %q", fail.Msg)
	}
	eventually(t, "error with the reason", func() bool {
		l := h.live("backend")
		return l["state"] == "error" && strings.Contains(asString(l["start_error"]), "claude: not found")
	})
	if l := h.live("backend"); l["state_reason"] != "start_failed" {
		t.Errorf("live %v", l)
	}
	n := h.claude("backend").launches
	h.advance(10 * time.Second)
	if got := h.claude("backend").launches; got != n {
		t.Errorf("relaunched without a message or a person: %d → %d", n, got)
	}
	dead := h.claude("backend").block
	// Asked again, it tries again, and this time it works; the dead
	// launch's window is closed first.
	h.mu.Lock()
	c.crashes = 0
	h.mu.Unlock()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "idle", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == state.Idle })
	if l := h.live("backend"); l["start_error"] != nil {
		t.Errorf("error kept after a good start: %v", l)
	}
	if !slices.Contains(h.rex.Closes(), dead) {
		t.Errorf("dead window %s not closed: %v", dead, h.rex.Closes())
	}
}

// A launch that hangs with no SessionStart: start_timeout says what its
// window shows.
func TestLaunchTimeoutShowsWindow(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	c := h.claude("backend")
	h.mu.Lock()
	c.hang = []string{"Waiting for the network…", "Error: connect ECONNREFUSED 10.0.0.1:443"}
	h.mu.Unlock()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	var fail *progress.Event
	eventually(t, "the timeout", func() bool {
		h.advance(time.Second)
		for _, e := range log.take("backend") {
			if e.Final() && e.Status == progress.Fail {
				e := e
				fail = &e
			}
		}
		return fail != nil
	})
	if !strings.HasPrefix(fail.Msg, "error (start_timeout)") || !strings.Contains(fail.Msg, "ECONNREFUSED") {
		t.Errorf("failure: %q", fail.Msg)
	}
	eventually(t, "the reason in live", func() bool {
		return strings.Contains(asString(h.live("backend")["start_error"]), "ECONNREFUSED")
	})
}

func asString(v any) string { s, _ := v.(string); return s }
