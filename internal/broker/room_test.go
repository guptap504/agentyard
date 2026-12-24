package broker

import (
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/wire"
)

// An agent can't fill the daemon's memory with messages: not with long ones,
// nor many, nor by cancelling them as it goes.
func TestRoomForMessages(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	send := func(text string) (string, error) {
		raw, err := h.call("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": text, "wait": false})
		if err != nil {
			return "", err
		}
		id := between(string(raw), `"task_id":"`, `"`)
		if id == "" {
			t.Fatalf("%s", raw)
		}
		return id, nil
	}
	if _, err := send(strings.Repeat("x", maxMessage+1)); err == nil {
		t.Error("took a message of more than 1 MB")
	}
	kept := 0
	for {
		id, err := send(strings.Repeat("x", maxMessage))
		if err != nil {
			if !strings.Contains(err.Error(), "32 MB") {
				t.Fatal(err)
			}
			break
		}
		if kept++; kept > 40 {
			t.Fatal("keeps any number of cancelled tasks")
		}
		h.mustCall("frontend", wire.MethodCancelTask, map[string]any{"task_id": id})
	}
	if gone, _ := h.b.Forget(nil); len(gone) != kept {
		t.Fatalf("forgot %d of %d", len(gone), kept)
	}
	n := 0
	for ; ; n++ {
		if _, err := send("hello"); err != nil {
			if !strings.Contains(err.Error(), "aren't done") {
				t.Fatal(err)
			}
			break
		}
		if n > 2*maxOpen {
			t.Fatal("takes any number of tasks")
		}
	}
	if n != maxOpen {
		t.Errorf("%d open tasks, want %d", n, maxOpen)
	}
}

func between(s, from, to string) string {
	_, s, _ = strings.Cut(s, from)
	s, _, _ = strings.Cut(s, to)
	return s
}
