package broker

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

// now is Send now, which says want.
func (h *harness) now(id, want string) {
	h.t.Helper()
	note, err := h.b.SendNow(id)
	if err != nil || !strings.Contains(note, want) || want == "" && note != "" {
		h.t.Fatalf("SendNow(%s) = %q, %v; want %q", id, note, err, want)
	}
}

// typed checks how many messages went into addr, and what the last one is.
func (h *harness) typed(addr string, n int, last string) {
	h.t.Helper()
	p := h.pastes(addr)
	if len(p) != n || n > 0 && !strings.Contains(p[n-1], "task "+last+"]") {
		h.t.Fatalf("typed into %s: %q, want %d, the last %s", addr, p, n, last)
	}
}

func pair(t *testing.T) *harness {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	return h
}

// Send now goes in during a turn, once, and ahead of what was queued before.
func TestSendNowDuringATurn(t *testing.T) {
	h := pair(t)
	h.human("backend", "a long job")
	h.advance(time.Minute)
	a, b := sendNoWait(h, "frontend", "backend", "first"), sendNoWait(h, "frontend", "backend", "second")
	h.advance(10 * time.Second)
	h.typed("backend", 0, "")
	if q := h.taskView(b).Queued; q != "message" {
		t.Errorf("Queued = %q", q)
	}
	h.now(b, "in the middle of a turn")
	h.advance(100 * time.Millisecond)
	h.typed("backend", 1, b)
	if v := h.taskView(b); v.Queued != "" || v.Status != wire.TaskWorking {
		t.Errorf("after: %+v", v)
	}
	if _, err := h.b.SendNow(b); err == nil || !strings.Contains(err.Error(), "delivered already") {
		t.Errorf("sent again: %v", err)
	}
	h.advance(time.Minute)
	h.typed("backend", 1, b) // the other one still waits for the turn's end
	h.replied("backend", b)
	h.stop("backend", 0)
	h.advance(3 * time.Second)
	h.typed("backend", 2, a)
}

// A harness that says it took a prompt only when it gets to it isn't typed
// into again, however long the turn it's in the middle of.
func TestSendNowConfirmedAfterTheTurn(t *testing.T) {
	h := pair(t)
	be := h.claude("backend")
	h.human("backend", "a long job")
	be.deaf = true
	id := sendNoWait(h, "frontend", "backend", "do it")
	h.advance(time.Second)
	h.now(id, "in the middle of a turn")
	h.advance(time.Hour)
	h.typed("backend", 1, id)
	h.now(id, "has it already")
	h.stop("backend", 0)
	h.advance(time.Second)
	h.submit("backend", h.pastes("backend")[0])
	h.advance(time.Minute)
	h.typed("backend", 1, id)
	if v := h.taskView(id); v.Status != wire.TaskWorking {
		t.Errorf("task: %+v", v)
	}
}

// One it never took is tried once more after the turn, and then fails.
func TestSendNowNeverTaken(t *testing.T) {
	h := pair(t)
	h.human("backend", "a long job")
	h.claude("backend").deaf = true
	id := sendNoWait(h, "frontend", "backend", "do it")
	h.advance(time.Second)
	h.now(id, "in the middle of a turn")
	h.advance(10 * time.Minute)
	h.typed("backend", 1, id)
	h.stop("backend", 0)
	h.advance(4 * time.Second)
	h.typed("backend", 1, id)
	h.advance(8 * time.Second)
	h.typed("backend", 2, id)
	h.advance(time.Minute)
	h.typed("backend", 2, id)
	if v := h.taskView(id); v.Status != wire.TaskFailed || !strings.Contains(v.Error, "couldn't deliver it") {
		t.Errorf("task: %+v", v)
	}
}

// A dialog holds it: its Enter would answer that. It goes in once you have.
func TestSendNowWaitsForADialog(t *testing.T) {
	h := pair(t)
	be := h.claude("backend")
	h.human("backend", "delete the old tables")
	h.hookAt("backend", "PermissionRequest", map[string]any{"tool_name": "Bash"})
	h.rex.Status(be.block, "blocked", "")
	id := sendNoWait(h, "frontend", "backend", "do it")
	h.advance(time.Second)
	h.now(id, "a question up in its window")
	h.advance(10 * time.Minute)
	h.typed("backend", 0, "")
	if v := h.taskView(id); v.Queued != "message" || !strings.Contains(v.PeerState, "once you've answered it") {
		t.Errorf("held: %+v", v)
	}
	h.work("backend", "deleting") // you said yes: its turn goes on
	h.advance(time.Second)
	h.typed("backend", 1, id)
}

// One message goes past a pause; the pause stays for the rest.
func TestSendNowWhilePaused(t *testing.T) {
	h := pair(t)
	a, b := sendNoWait(h, "frontend", "backend", "first"), ""
	if _, err := h.b.Pause(""); err != nil {
		t.Fatal(err)
	}
	b = sendNoWait(h, "frontend", "backend", "second")
	h.advance(10 * time.Second)
	h.typed("backend", 0, "")
	h.now(b, "")
	h.advance(time.Second)
	h.typed("backend", 1, b)
	h.stop("backend", 0)
	h.advance(time.Minute)
	h.typed("backend", 1, b)
	if v := h.taskView(a); v.Held != "paused" || v.Queued != "message" {
		t.Errorf("the other: %+v", v)
	}
}

// What you left typed there goes with it, and no longer holds the next one.
func TestSendNowWithTextLeft(t *testing.T) {
	h := pair(t)
	h.keys("backend", "hmm, wha")
	a := sendNoWait(h, "frontend", "backend", "first")
	h.advance(30 * time.Second)
	h.typed("backend", 0, "")
	h.now(a, "")
	h.advance(time.Second)
	h.typed("backend", 1, a)
	h.replied("backend", a)
	h.stop("backend", 0)
	b := sendNoWait(h, "frontend", "backend", "second")
	h.advance(3 * time.Second)
	h.typed("backend", 2, b)
}

// A reply waits for its sender like any message, and can be sent now too.
func TestSendNowAReply(t *testing.T) {
	h := pair(t)
	id := sendNoWait(h, "frontend", "backend", "do it")
	h.advance(3 * time.Second)
	h.human("frontend", "something long meanwhile")
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": id, "summary": "done"})
	h.advance(10 * time.Second)
	h.typed("frontend", 0, "")
	if v := h.taskView(id); v.Queued != "reply" || v.Status != wire.TaskCompleted {
		t.Errorf("task: %+v", v)
	}
	h.now(id, "frontend is in the middle of a turn")
	h.advance(time.Second)
	h.typed("frontend", 1, id)
	if v := h.taskView(id); v.Queued != "" {
		t.Errorf("after: %+v", v)
	}
}

// An agent you stopped is started with it; one that's starting gets it once
// it's up, and has had its 2 s for its input box.
func TestSendNowToAStoppedAgent(t *testing.T) {
	h := pair(t)
	id := sendNoWait(h, "frontend", "backend", "do it")
	h.advance(3 * time.Second)
	if err := h.b.Stop("frontend"); err != nil {
		t.Fatal(err)
	}
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": id, "summary": "done"})
	h.advance(time.Minute)
	if st := h.state("frontend"); st != "stopped" {
		t.Fatalf("a reply started an agent you stopped: %s", st)
	}
	n := h.claude("frontend").launches
	h.now(id, "this starts it")
	h.advance(5 * time.Second)
	if got := h.claude("frontend").launches; got != n+1 {
		t.Errorf("launches = %d, had %d", got, n)
	}
	if !slices.ContainsFunc(h.claude("frontend").prompts, func(p string) bool { return strings.Contains(p, "a2a reply") }) {
		t.Errorf("prompts = %q", h.claude("frontend").prompts)
	}
}

// It isn't a way past an approval, nor for tasks that aren't queued.
func TestSendNowRefused(t *testing.T) {
	h := newHarness(t, withMesh(strings.Replace(askMesh, "inbound: ask", "approval_required: true", 1)))
	h.up("frontend")
	h.up("backend")
	id := sendNoWait(h, "frontend", "backend", "drop the tables")
	h.advance(time.Second)
	if v := h.taskView(id); v.Queued != "" || v.Held != "approval" {
		t.Errorf("task: %+v", v)
	}
	for id, want := range map[string]string{id: "needs your approval first", "t-99": "no task t-99", "": "no task"} {
		if _, err := h.b.SendNow(id); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("SendNow(%q): %v, want %q", id, err, want)
		}
	}
	h.advance(time.Minute)
	h.typed("backend", 0, "")
}
