package broker

import (
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

// An agent that ends its turn with a task open is asked for the reply, once.
func TestReminded(t *testing.T) {
	var log eventLog
	h := newHarness(t, withStore(), withEvents(&log))
	h.up("frontend")
	h.up("backend")
	reminders := func() (n int) {
		for _, w := range h.rex.Writes(h.claude("backend").block) {
			n += strings.Count(w, "[a2a reminder · from agentyard")
		}
		return n
	}
	said := func(when string, want int) {
		t.Helper()
		if n := reminders(); n != want {
			t.Fatalf("%s: %d reminders, not %d", when, n, want)
		}
	}
	reply := func(id string) {
		h.replied("backend", id)
	}

	first := sendNoWait(h, "frontend", "backend", "write a story")
	h.advance(5 * time.Second)
	h.stop("backend", 2)
	h.advance(time.Minute)
	said("its own work runs on", 0)
	h.work("backend", "on it again")
	next := sendNoWait(h, "frontend", "backend", "and a poem") // waits its turn
	h.advance(5 * time.Second)
	h.stop("backend", 0)
	h.advance(time.Second)
	said("at once", 0)
	h.advance(10 * time.Second)
	said("its turn ended", 1)
	all := strings.Join(h.rex.Writes(h.claude("backend").block), "\n")
	if i := strings.Index(all, "[a2a reminder"); !strings.Contains(all[i:], first) || strings.Contains(all, "and a poem") {
		t.Errorf("another task is there before the first one's reply: %s", all)
	}
	h.stop("backend", 0) // and again no reply
	h.advance(5 * time.Second)
	said("the second time", 1)
	if tk := h.mustCall("frontend", wire.MethodGetTask, map[string]any{"task_id": first}); tk["status"] != wire.TaskWorking {
		t.Errorf("%v", tk)
	}
	reply(first) // it still can
	h.advance(10 * time.Second)
	reply(next)
	h.stop("backend", 0)
	h.advance(time.Minute)
	said("one that replied", 1)

	// What it sent comes back, and starts its turn by itself.
	id := sendNoWait(h, "frontend", "backend", "ask, then tell me")
	h.advance(5 * time.Second)
	asked := sendNoWait(h, "backend", "frontend", "which colour?")
	h.stop("backend", 0)
	h.advance(time.Minute)
	said("it waits for another", 1)
	h.mustCall("frontend", wire.MethodReply, map[string]any{"task_id": asked, "summary": "blue"})
	h.advance(10 * time.Second)
	said("it has the answer", 1)
	h.stop("backend", 0)
	h.advance(10 * time.Second)
	said("and then forgets", 2)
	reply(id)

	// Somebody is at it, and sees what it says.
	h.stop("backend", 0)
	h.advance(5 * time.Second)
	id = sendNoWait(h, "frontend", "backend", "a third")
	h.advance(5 * time.Second)
	h.stop("backend", 0)
	h.advance(time.Second)
	h.human("backend", "why so?")
	h.stop("backend", 0)
	h.advance(time.Minute)
	said("a person was at it", 2)
	reply(id)
}

// A task that was left for another is asked for too, once that's done.
func TestRemindedOfAnEarlierOne(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	first := sendNoWait(h, "frontend", "backend", "write a story")
	h.advance(5 * time.Second)
	h.stop("backend", 1) // it waits for its own work, and takes another task
	second := sendNoWait(h, "frontend", "backend", "and a poem")
	h.advance(10 * time.Second)
	h.replied("backend", second)
	h.stop("backend", 0)
	h.advance(10 * time.Second)
	last := h.pastes("backend")
	if s := last[len(last)-1]; !strings.HasPrefix(s, "[a2a reminder · from agentyard · task "+first+"]") {
		t.Errorf("%q", last)
	}
	live, _ := h.b.Live(t.Context())
	if id := live["backend"].Task; id == nil || *id != first {
		t.Errorf("it's on %v", id)
	}
	// A person is there before it's typed: it isn't.
	h.replied("backend", first)
	h.stop("backend", 0)
	h.advance(5 * time.Second)
	sendNoWait(h, "frontend", "backend", "a third")
	h.advance(5 * time.Second)
	n := len(h.pastes("backend"))
	h.stop("backend", 0)
	h.advance(500 * time.Millisecond)
	h.human("backend", "why so?")
	h.advance(5 * time.Second)
	h.stop("backend", 0)
	h.advance(time.Minute)
	if got := h.pastes("backend"); len(got) != n {
		t.Errorf("%q", got[n:])
	}
}

// A daemon's restart doesn't remind again, nor of what was left before it.
func TestRemindedOnceOverARestart(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("frontend")
	h.up("backend")
	id := sendNoWait(h, "frontend", "backend", "write a story")
	h.advance(5 * time.Second)
	h.stop("backend", 0)
	h.advance(10 * time.Second)
	n := len(h.rex.Writes(h.claude("backend").block))
	h.restartBroker()
	h.advance(10 * time.Second)
	h.stop("backend", 0)
	h.advance(time.Minute)
	if got := h.rex.Writes(h.claude("backend").block); len(got) != n {
		t.Errorf("%q", got[n:])
	}
	h.replied("backend", id)
}
