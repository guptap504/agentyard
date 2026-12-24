package broker

import (
	"fmt"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

// Finished tasks taken off the list stay off it when the daemon restarts.
func TestForgottenStaysForgotten(t *testing.T) {
	h := newHarness(t, withStore())
	if err := h.b.Start(); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if _, err := h.b.SendFromUser("backend", fmt.Sprint("job ", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.b.Kill(""); err != nil {
		t.Fatal(err)
	}
	if out, _ := h.b.Forget([]string{"t-2"}); len(out) != 1 {
		t.Fatalf("removed %v", out)
	}
	h.restartBroker()
	var ids []string
	for _, x := range h.b.Tasks() {
		ids = append(ids, x.TaskID)
	}
	if fmt.Sprint(ids) != "[t-1 t-3]" {
		t.Errorf("after a restart: %v", ids)
	}
}

// Sending one more doesn't take longer for all those there.
func TestThousandsOfTasks(t *testing.T) {
	h := newHarness(t, withStore())
	h.b.mu.Lock()
	for i := range 20000 {
		id := fmt.Sprintf("t-%d", i+1)
		h.b.tasks[id] = &Task{ID: id, From: UserSender, To: "backend", Message: "m", Status: wire.TaskCompleted, done: make(chan struct{})}
	}
	h.b.nTask = 20000
	h.b.persistLocked()
	h.b.mu.Unlock()
	start := time.Now()
	for range 100 {
		h.b.mu.Lock()
		h.b.persistLocked()
		h.b.mu.Unlock()
	}
	if d := time.Since(start) / 100; d > 150*time.Millisecond { // a few ms; the race detector's 50
		t.Errorf("%s for each", d)
	}
}
