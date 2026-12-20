package broker

import (
	"bytes"
	"github.com/guptap504/agentyard/internal/testpath"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// news is the log's task, state and stop events (not a start's steps), in
// order, and forgets every event.
func (l *eventLog) news() []progress.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []progress.Event
	for _, e := range l.ev {
		if !e.Spawn() {
			out = append(out, e)
		}
	}
	l.ev = nil
	return out
}

func renderAll(evs []progress.Event, o progress.RenderOptions) string {
	var buf bytes.Buffer
	r := progress.NewRenderer(&buf, o)
	for _, e := range evs {
		r.Event(e)
	}
	return buf.String()
}

func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (go test -update)", err)
	}
	if got != string(want) {
		t.Errorf("%s:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

// B3: a delegation as `agentyard events` shows it, from a2a_send_task to
// the reply returning to the waiting call: created, checkpointed,
// delivered, worked on, replied (commit, deviations), returned; and the
// agents' state changes around it (testdata/task-events.*.golden).
func TestTaskEventsRendered(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("frontend")
	h.up("backend")
	h.human("frontend", humanPrompt)
	h.advance(10 * time.Second)
	log.news()

	call := h.callAsync("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": taskMsg})
	call.waitStarted(t)
	h.advance(1500 * time.Millisecond)
	h.work("backend", "Editing main.go")
	h.advance(28 * time.Second)
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Added page/page_size.",
		"artifacts": map[string]any{"commit": "a1ed2838c0ffee0123456789abcdef0123456789", "deviations": "page_size capped at 100"}})
	if res := call.result(t); res["status"] != wire.TaskCompleted {
		t.Fatalf("result = %v", res)
	}
	h.stop("backend", 0)
	h.advance(3 * time.Second)

	evs := log.news()
	sha := h.gitRef("backend", "refs/agentyard/checkpoints/t-1")
	for i := range evs {
		evs[i].Msg = strings.ReplaceAll(evs[i].Msg, sha[:7], "c0c0c0c")
		evs[i].Msg = testpath.UnixUnder(strings.ReplaceAll(evs[i].Msg, h.root, "~/code"), "~/code")
		if evs[i].Detail != nil {
			if _, ok := evs[i].Detail["sha"]; ok {
				evs[i].Detail["sha"] = "c0c0c0c0"
			}
		}
	}
	steps := map[string]bool{}
	for _, e := range evs {
		steps[e.Step] = true
		if e.Op == progress.OpTasks && (e.Str(progress.DetailTask) != "t-1" || e.Str("from") != "frontend" || e.Str("to") != "backend") {
			t.Errorf("%s: detail %v", e.Step, e.Detail)
		}
		if e.Final() {
			t.Errorf("%s %s is final: it would end a start's wait", e.Step, e.Status)
		}
	}
	for _, s := range []string{progress.StepTaskCreated, progress.StepTaskCheckpoint, progress.StepTaskDelivered, progress.StepTaskWorking, progress.StepTaskReplied, progress.StepTaskReturned, progress.StepState} {
		if !steps[s] {
			t.Errorf("no %s event:\n%s", s, dump(evs))
		}
	}
	checkGolden(t, "task-events.plain", renderAll(evs, progress.RenderOptions{Time: true, Loc: time.UTC, Agents: []string{"frontend", "backend"}}))
	checkGolden(t, "task-events.json", renderAll(evs, progress.RenderOptions{JSON: true}))
	checkGolden(t, "task-events.color", renderAll(evs, progress.RenderOptions{Color: true, Agents: []string{"frontend", "backend"}}))
}

// A task held by the inbound policy says why, once; a queued one says what
// it waits for; a stop fails it back with task.failed.
func TestTaskEventsHeldQueuedFailed(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("frontend")
	be := h.up("backend")
	// You're typing in backend's pane: auto asks first.
	h.rex.Attach(be.session, true, be.block)
	h.rex.SetBox(be.block, "half a thought")
	log.news()
	sendNoWait(h, "frontend", "backend", "one")
	h.advance(5 * time.Second)
	evs := log.news()
	held := 0
	for _, e := range evs {
		if e.Step == progress.StepTaskHeld {
			held++
			if !strings.Contains(e.Msg, "t-1 from frontend held: you're at the pane") || e.Str("policy") != "auto" {
				t.Errorf("held: %q %v", e.Msg, e.Detail)
			}
		}
	}
	if held != 1 {
		t.Errorf("%d held events:\n%s", held, dump(evs))
	}
	h.b.Accept("t-1")
	h.rex.Attach(be.session, false, "")
	h.rex.SetBox(be.block, "")
	h.advance(3 * time.Second)
	h.work("backend", "Editing")
	log.news()

	sendNoWait(h, "frontend", "backend", "two") // backend is working on t-1
	h.advance(3 * time.Second)
	evs = log.news()
	if e := findStep(evs, progress.StepTaskQueued); e == nil || !strings.Contains(e.Msg, "t-2 from frontend queued: backend is working") {
		t.Errorf("queued:\n%s", dump(evs))
	}
	h.b.Stop("backend")
	h.advance(time.Second)
	evs = log.news()
	n := 0
	for _, e := range evs {
		if e.Step == progress.StepTaskFailed {
			n++
			if e.Status != progress.Fail || !strings.HasSuffix(e.Msg, "failed: stopped by user") {
				t.Errorf("failed: %s %q", e.Status, e.Msg)
			}
		}
	}
	if n != 2 {
		t.Errorf("%d failed events:\n%s", n, dump(evs))
	}
}

func findStep(evs []progress.Event, step string) *progress.Event {
	for i := range evs {
		if evs[i].Step == step {
			return &evs[i]
		}
	}
	return nil
}
