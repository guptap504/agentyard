package broker

import (
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

// A task from the user reaches the agent like a peer's, names the user as
// its sender, and its reply waits in the task list: nothing is typed
// anywhere. The list shows it with times; the detail has it in full.
func TestTaskFromTheUser(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	h.advance(5 * time.Second)

	long := "Add pagination to GET /users. " + strings.Repeat("Keep the old behaviour without page params. ", 4)
	sent, err := h.b.SendFromUser("backend", long)
	if err != nil {
		t.Fatal(err)
	}
	if sent.From != UserSender || sent.To != "backend" || sent.Created == "" {
		t.Fatalf("sent = %+v", sent)
	}
	h.advance(2 * time.Second)
	got := h.pastes("backend")
	if len(got) != 1 || !strings.HasPrefix(got[0], "[a2a · from the user · task "+sent.TaskID+"] Add pagination") {
		t.Fatalf("typed into backend: %q", got)
	}

	h.work("backend", "Writing the handler")
	r := h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": sent.TaskID, "summary": "Done: page and page_size on GET /users.",
		"artifacts": map[string]any{"commit": "066398c", "files": []string{"main.go"}}})
	if r["ok"] != true || r["delivered_to"] != UserSender {
		t.Fatalf("reply = %v", r)
	}
	h.stop("backend", 0)
	h.advance(5 * time.Second)

	var listed *wire.Task
	for _, v := range h.b.Tasks() {
		if v.TaskID == sent.TaskID {
			listed = &v
		}
	}
	if listed == nil || listed.Status != wire.TaskCompleted || listed.Updated == "" || len(listed.Message) > 90 {
		t.Fatalf("listed = %+v", listed)
	}
	d, err := h.b.TaskDetail(sent.TaskID)
	if err != nil || d.Message != long || d.Summary != "Done: page and page_size on GET /users." || d.Artifacts == nil || d.Artifacts.Commit != "066398c" {
		t.Fatalf("detail = %+v, %v", d, err)
	}

	// Finished, and from the user: it can go.
	removed, kept := h.b.Forget([]string{sent.TaskID})
	if len(removed) != 1 || len(kept) != 0 {
		t.Fatalf("forget: removed %v, kept %v", removed, kept)
	}
	if _, err := h.b.TaskDetail(sent.TaskID); err == nil {
		t.Error("the removed task is still there")
	}
	if _, err := h.b.SendFromUser("nobody", "hi"); err == nil {
		t.Error("a task for an agent that isn't here was accepted")
	}
	if _, err := h.b.SendFromUser("backend", "  "); err == nil {
		t.Error("an empty task was accepted")
	}
}

// An open task stays when it's asked for, and so does a finished one
// whose reply is still on its way to the agent that asked; clearing all
// skips them quietly.
func TestForgetKeepsWhatIsStillDue(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	h.human("frontend", humanPrompt)
	h.advance(10 * time.Second)
	h.mustCall("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": taskMsg, "wait": false, "tool_use_id": "toolu_01"})
	h.advance(time.Second)

	if removed, kept := h.b.Forget([]string{"t-1"}); len(removed) != 0 || len(kept) != 1 || !strings.Contains(kept[0], "still") {
		t.Fatalf("open task: removed %v, kept %v", removed, kept)
	}
	// backend replies while frontend is busy: the reply is queued.
	h.work("frontend", "Writing main.go")
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Done."})
	if removed, kept := h.b.Forget([]string{"t-1"}); len(removed) != 0 || len(kept) != 1 || !strings.Contains(kept[0], "hasn't reached frontend") {
		t.Fatalf("reply due: removed %v, kept %v", removed, kept)
	}
	if removed, kept := h.b.Forget(nil); len(removed) != 0 || len(kept) != 1 {
		t.Fatalf("clear all while due: removed %v, kept %v", removed, kept)
	}
	// Once it's typed into frontend, it can go.
	h.stop("frontend", 0)
	h.advance(10 * time.Second)
	if len(h.pastes("frontend")) != 1 {
		t.Fatalf("the reply wasn't typed: %q", h.pastes("frontend"))
	}
	if removed, _ := h.b.Forget(nil); len(removed) != 1 {
		t.Fatalf("clear all: removed %v", removed)
	}
}
