package broker

import (
	"encoding/json"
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
	least := func(fn func()) time.Duration {
		d := time.Hour
		for range 20 {
			h.b.mu.Lock()
			start := time.Now()
			fn()
			d = min(d, time.Since(start))
			h.b.mu.Unlock()
		}
		return d
	}
	// Against what it took once, each time: to encode every task. How fast
	// this machine is, and what else runs on it, says nothing.
	each := least(h.b.persistLocked)
	encode := least(func() {
		for _, t := range h.b.tasks {
			_, _ = json.Marshal(t.record())
		}
	})
	t.Logf("%s for each, %s to encode them all", each, encode)
	if each > encode/2 {
		t.Errorf("%s for each: it takes %s to encode them all", each, encode)
	}
}
