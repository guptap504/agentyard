package broker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// Scenario tests for each send guard and each part of §3 not covered by
// the skeleton runs. Each starts both agents, then sends frontend → backend.

func sendNoWait(h *harness, from, to, msg string) string {
	h.t.Helper()
	res := h.mustCall(from, wire.MethodSendTask, map[string]any{"peer": to, "message": msg, "wait": false})
	return res["task_id"].(string)
}

// Guard 2: stable idle means 2 s since the last state change.
func TestGuardStableIdle(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	h.human("backend", "look around")
	h.advance(5 * time.Second)
	h.stop("backend", 0)
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(1900 * time.Millisecond)
	if p := h.pastes("backend"); len(p) != 0 {
		t.Fatalf("typed %s after the turn ended: %q", "1.9 s", p)
	}
	h.advance(400 * time.Millisecond)
	if p := h.pastes("backend"); len(p) != 1 {
		t.Fatalf("not typed at 2.3 s: %q", p)
	}
}

// Background tasks running is waiting, at its prompt: a message goes in then
// too, once it's been there for 2 s, however long those tasks still run.
func TestGuardBackgroundTasks(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	h.human("backend", "run the soak test in the background")
	h.stop("backend", 1)
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(1900 * time.Millisecond)
	if st := h.state("backend"); st != state.Waiting {
		t.Fatalf("backend = %s", st)
	}
	if p := h.pastes("backend"); len(p) != 0 {
		t.Fatalf("typed before it was at its prompt for 2 s: %q", p)
	}
	h.advance(400 * time.Millisecond)
	if p := h.pastes("backend"); len(p) != 1 {
		t.Fatalf("not typed into a waiting agent: %q", p)
	}
	h.stop("backend", 1) // the message's turn ends; the task still runs
	sendNoWait(h, "frontend", "backend", "and this")
	h.advance(500 * time.Millisecond)
	// It finishes just then: Claude's own turn, which the message waits for.
	h.submit("backend", "<task-notification>done</task-notification>")
	h.rex.Status(h.claude("backend").block, "working", "")
	h.advance(20 * time.Second)
	if p := h.pastes("backend"); len(p) != 1 {
		t.Fatalf("typed during its turn: %q", p)
	}
	h.stop("backend", 0)
	h.advance(3 * time.Second)
	if p := h.pastes("backend"); len(p) != 2 {
		t.Fatalf("not typed once it was idle: %q", p)
	}
}

// Signals that disagree (Stop, but Claude's status still says working) are
// unknown, and unknown holds.
func TestGuardSignalsDisagree(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	h.human("backend", "go")
	h.hookAt("backend", "Stop", nil) // no done status follows
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(10 * time.Second)
	live, _ := h.b.Live(context.Background())
	if l := live["backend"]; l.State != state.Unknown || l.StateReason != state.ReasonSignalsDisagree {
		t.Fatalf("backend = %s (%s)", l.State, l.StateReason)
	}
	if p := h.pastes("backend"); len(p) != 0 {
		t.Fatalf("typed while unknown: %q", p)
	}
	h.rex.Status(h.claude("backend").block, "done", "")
	h.advance(3 * time.Second)
	if p := h.pastes("backend"); len(p) != 1 {
		t.Fatalf("not typed once the signals agree: %q", p)
	}
}

// Claude's question at its first start ("Make auto mode your default
// permission mode?") comes some 350 ms after its SessionStart with no hook,
// and only its status says so: it needs you, once, and a task sent just
// before it or during it waits until you've answered.
func TestQuestionAtFirstStart(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("frontend")
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	h.keys("backend", "\r") // your answer to an earlier question (the folder's trust), just now
	for h.state("backend") != state.Idle {
		h.advance(50 * time.Millisecond)
	}
	sendNoWait(h, "frontend", "backend", "sent before it")
	h.advance(350 * time.Millisecond)
	h.rex.Status(h.claude("backend").block, "blocked", "question")
	sendNoWait(h, "frontend", "backend", "sent during it")
	for range 30 {
		h.advance(2 * time.Second)
		live, _ := h.b.Live(context.Background())
		if l := live["backend"]; l.State != state.Blocked {
			t.Fatalf("backend = %s (%s)", l.State, l.StateReason)
		}
		if p := h.pastes("backend"); len(p) != 0 {
			t.Fatalf("typed into the question: %q", p)
		}
	}
	h.rex.Status(h.claude("backend").block, "idle", "")
	h.advance(3 * time.Second)
	if p := h.pastes("backend"); len(p) != 1 || !strings.Contains(p[0], "sent before it") {
		t.Fatalf("after the answer: %q", p)
	}
	blocks := 0
	for _, e := range log.takeAll("backend") {
		if strings.HasPrefix(e.Msg, "blocked") {
			blocks++
		}
	}
	if blocks != 1 {
		t.Errorf("blocked %d times in Activity, want 1", blocks)
	}
}

// A menu you open yourself (/model) while it's idle is blocked to its status
// too: no news to you, until a task waits for you to close it. Nothing is
// typed into it.
func TestMenuOfYourOwn(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("frontend")
	h.up("backend")
	blk := h.claude("backend").block
	log.takeAll("backend")
	live := func() registry.Live {
		l, _ := h.b.Live(context.Background())
		return l["backend"]
	}
	h.keys("backend", "/model\r")
	h.advance(300 * time.Millisecond)
	h.rex.Status(blk, "blocked", "question")
	for range 20 {
		h.advance(time.Second)
		if l := live(); l.State != state.Idle {
			t.Fatalf("backend = %s (%s) in a menu you opened", l.State, l.StateReason)
		}
	}
	for _, e := range log.takeAll("backend") {
		if strings.HasPrefix(e.Msg, "blocked") {
			t.Errorf("Activity: %s", e.Msg)
		}
	}
	id := sendNoWait(h, "frontend", "backend", "do it")
	for range 10 {
		h.advance(2 * time.Second)
		if l := live(); l.State != state.Blocked || l.Inbox.AwaitingAccept != 0 {
			t.Fatalf("backend = %s, %+v with a task waiting for the menu to close", l.State, l.Inbox)
		}
		if p := h.pastes("backend"); len(p) != 0 {
			t.Fatalf("typed into the menu: %q", p)
		}
	}
	h.keys("backend", "\x1b")
	h.rex.Status(blk, "idle", "")
	h.advance(10 * time.Second)
	if p := h.pastes("backend"); len(p) != 1 {
		t.Fatalf("after the menu closed: %q", p)
	}
	// One of its own later needs you, though you were in its window before.
	h.advance(time.Minute)
	h.replied("backend", id)
	h.hookAt("backend", "Stop", nil)
	h.rex.Status(blk, "done", "")
	h.advance(10 * time.Second)
	h.rex.Status(blk, "blocked", "question")
	h.advance(time.Second)
	if l := live(); l.State != state.Blocked {
		t.Fatalf("backend = %s at a question of its own", l.State)
	}
}

// A permission prompt is blocked from its PermissionRequest on, though
// Claude's own status still says working for about 6 s: no "unknown" in
// between (which showed as blocked, unknown, blocked again, and notified
// twice). Your keys in its window settle a prompt answered in that time:
// approving fires no hook until the tool ends.
func TestPromptBeforeClaudeStatusSaysSo(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("backend")
	h.human("backend", "deploy it")
	h.work("backend", "Running")
	blk := h.claude("backend").block
	h.hookAt("backend", "PermissionRequest", map[string]any{"tool_name": "Bash"})
	h.rex.SetDialog(blk, "Bash command", "  make deploy", "Do you want to proceed?", "❯ 1. Yes", "  2. No")
	for range 10 {
		h.advance(500 * time.Millisecond)
		if st := h.state("backend"); st != state.Blocked {
			t.Fatalf("%s while the prompt is up", st)
		}
	}
	h.keys("backend", "1") // approved, still no hook
	h.advance(500 * time.Millisecond)
	if st := h.state("backend"); st != state.Working {
		t.Fatalf("%s after the prompt was answered", st)
	}
	var blocks int
	for _, e := range log.takeAll("backend") {
		if strings.HasPrefix(e.Msg, "blocked") {
			blocks++
		}
		if strings.HasPrefix(e.Msg, "unknown") {
			t.Errorf("Activity: %s", e.Msg)
		}
	}
	if blocks != 1 {
		t.Errorf("blocked %d times in Activity, want 1", blocks)
	}
}

// Guard 3: text you typed in its window and didn't send holds a delivery,
// even with nobody focused, until you send or clear it, or for
// Options.UnsentFor after your last key.
func TestGuardUnsentInput(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	h.keys("backend", "half a thought")
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(5 * time.Second)
	if p := h.pastes("backend"); len(p) != 0 {
		t.Fatalf("typed over unsent input: %q", p)
	}
	h.keys("backend", "\x03") // cleared
	h.advance(3 * time.Second)
	if p := h.pastes("backend"); len(p) != 1 {
		t.Fatalf("not typed once it was cleared: %q", p)
	}

	h2 := newHarness(t)
	h2.up("frontend")
	h2.up("backend")
	h2.keys("backend", "left for lunch")
	sendNoWait(h2, "frontend", "backend", "do it")
	h2.advance(4 * time.Minute)
	if p := h2.pastes("backend"); len(p) != 0 {
		t.Fatalf("typed over unsent input after 4 min: %q", p)
	}
	h2.advance(70 * time.Second)
	if p := h2.pastes("backend"); len(p) != 1 {
		t.Fatalf("not typed 5 min after the last key: %q", p)
	}
}

// The screen isn't read: a harness that says it's idle is idle, whatever
// its window shows, and a delivery goes in.
func TestScreenIsNotRead(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	be := h.up("backend")
	h.rex.SetDialog(be.block, "Do you want to proceed?", "❯ 1. Yes", "  2. No")
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(3 * time.Second)
	if st := h.state("backend"); st != state.Working && st != state.Idle {
		t.Errorf("backend = %s with a dialog drawn and its signals idle", st)
	}
	if p := h.pastes("backend"); len(p) != 1 {
		t.Fatalf("held by the screen: %q", p)
	}
}

// Guard 4 and 7: control characters go; there's exactly one write, a
// bracketed paste plus Enter (checkNoHazards runs after every test).
func TestGuardEnvelope(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	sendNoWait(h, "frontend", "backend", "line one\r\nline two\x1b[201~\r\x03\x1b\x1b tail\tend\x7f")
	h.advance(3 * time.Second)
	p := h.pastes("backend")
	if len(p) != 1 {
		t.Fatalf("writes = %q", p)
	}
	if !strings.HasPrefix(p[0], "[a2a · from frontend · task t-1] line one\nline two[201~\n tail\tend\n\n(agentyard: task t-1") {
		t.Errorf("envelope = %q", p[0])
	}
}

// Guard 10: past MaxInline the paste is a notice, and check_inbox has the
// body.
func TestGuardSizeNotice(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	big := strings.Repeat("all work and no play. ", 1000)
	sendNoWait(h, "frontend", "backend", big)
	h.advance(3 * time.Second)
	p := h.pastes("backend")
	if len(p) != 1 || len(p[0]) > 400 || !strings.Contains(p[0], "run a2a_check_inbox for the full text") {
		t.Fatalf("paste = %.300q", p)
	}
	in := h.mustCall("backend", wire.MethodCheckInbox, nil)
	tasks := in["tasks"].([]any)
	if len(tasks) != 1 || tasks[0].(map[string]any)["message"] != big {
		t.Errorf("check_inbox doesn't carry the full body")
	}
}

// Guard 6: no UserPromptSubmit with the header within 5 s → one retry
// through every guard, then an error badge and a failed task.
func TestGuardConfirmRetryOnce(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	be := h.up("backend")
	be.deaf = true
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(3 * time.Second)
	if n := len(h.pastes("backend")); n != 1 {
		t.Fatalf("writes = %d", n)
	}
	h.advance(5 * time.Second)
	if n := len(h.pastes("backend")); n != 2 {
		t.Fatalf("no retry: %d writes", n)
	}
	h.advance(10 * time.Second)
	if n := len(h.pastes("backend")); n != 2 {
		t.Fatalf("retried more than once: %d writes", n)
	}
	task := h.mustCall("frontend", wire.MethodGetTask, map[string]any{"task_id": "t-1"})
	if task["status"] != wire.TaskFailed {
		t.Errorf("task = %v", task)
	}
	if !h.badged("backend", "error", "couldn't deliver t-1") {
		t.Errorf("badges = %q", h.badges("backend"))
	}
	if !slices.Contains(h.auditKinds("t-1"), "undeliverable") {
		t.Errorf("audit = %v", h.auditKinds("t-1"))
	}
}

// A prompt without the header (a human's, say) doesn't confirm the send:
// the task is still not delivered, and goes again after that turn.
func TestConfirmNeedsTheHeader(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	be := h.up("backend")
	be.deaf = true
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(3 * time.Second)
	h.human("backend", "something else entirely")
	h.advance(5 * time.Second)
	if got := h.mustCall("frontend", wire.MethodGetTask, map[string]any{"task_id": "t-1"}); got["status"] != wire.TaskSubmitted {
		t.Fatalf("a prompt without the header confirmed the send: %v", got)
	}
	h.stop("backend", 0)
	be.deaf = false
	h.advance(3 * time.Second)
	if n := len(h.pastes("backend")); n != 2 {
		t.Fatalf("writes = %d, want the retry after the human's turn", n)
	}
	if got := h.mustCall("frontend", wire.MethodGetTask, map[string]any{"task_id": "t-1"}); got["status"] != wire.TaskWorking {
		t.Fatalf("after the retry: %v", got)
	}
}

// Badges: a working badge for the current task with the queue count, and
// a cleared one after.
func TestBadges(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	sendNoWait(h, "frontend", "backend", "Add pagination to GET /users")
	h.advance(3 * time.Second)
	sendNoWait(h, "frontend", "backend", "and a /healthz")
	h.advance(time.Second)
	if !h.badged("backend", "working", "frontend → t-1: Add pagination to GET /users · 1 queued") {
		t.Fatalf("badges = %q", h.badges("backend"))
	}
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "done"})
	h.stop("backend", 0)
	h.advance(3 * time.Second)
	if !h.badged("backend", "working", "frontend → t-2: and a /healthz") {
		t.Fatalf("badges = %q", h.badges("backend"))
	}
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-2", "summary": "done"})
	h.stop("backend", 0)
	h.advance(3 * time.Second)
	if b := h.badges("backend"); b[len(b)-1] != "clear" {
		t.Errorf("last badge = %q", b[len(b)-1])
	}
	for _, argv := range h.vm.Execs("backend-agent") {
		if argv[0] != "sh" || !strings.HasPrefix(argv[4], "\x1b]7501;") {
			t.Errorf("badge exec = %q", argv)
		}
	}
}

// Inbound policy: auto types into a focused, still pane; ask asks there.
func TestInboundFocusedStill(t *testing.T) {
	for _, c := range []struct {
		policy string
		typed  bool
	}{{"auto", true}, {"ask", false}, {"queue", false}} {
		t.Run(c.policy, func(t *testing.T) {
			h := newHarness(t, withMesh(strings.Replace(testMesh, `description: "Go stdlib`, "inbound: "+c.policy+`, description: "Go stdlib`, 1)))
			h.up("frontend")
			be := h.up("backend")
			h.rex.Attach(be.session, true, be.block)
			sendNoWait(h, "frontend", "backend", "do it")
			h.advance(5 * time.Second)
			if got := len(h.pastes("backend")) == 1; got != c.typed {
				t.Fatalf("typed = %v", got)
			}
			if c.typed {
				return
			}
			if err := h.b.Accept("t-1"); err != nil {
				t.Fatal(err)
			}
			h.advance(time.Second)
			if len(h.pastes("backend")) != 1 {
				t.Fatal("not typed after agentyard accept")
			}
		})
	}
}

// Spawn: a missing template is built first, and the agent shows building
// meanwhile; the sender's progress says so.
func TestSpawnBuildsTemplate(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	s, _ := spec.Resolve(h.mesh, "backend")
	h.tpl.Forget(s.TemplateHash())
	var during state.State
	h.tpl.OnBuild = func(spec.TemplatePlan) { during = h.state("backend") }
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(2 * time.Second)
	if during != state.Building {
		t.Errorf("during the build: %s", during)
	}
	if b := h.tpl.Builds(); b[len(b)-1] != s.TemplateHash() {
		t.Errorf("builds = %v", b)
	}
	if st := h.state("backend"); st != state.Working {
		t.Errorf("after: %s", st)
	}
}

// Spawn: an instance whose labels don't match the plan is recreated; one
// that matches is only started.
func TestSpawnRecreatesOnLabelMismatch(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.vm.Put(driver.Machine{Name: "backend-agent", Exists: true, Labels: map[string]string{spec.LabelAgent: "backend", spec.LabelTemplate: "0ld"}})
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(2 * time.Second)
	if got := h.vm.Calls()[2:]; !slices.Equal(got, []string{"delete backend-agent", "create backend-agent", "start backend-agent"}) {
		t.Errorf("calls = %v", got)
	}
	if got := h.hn.Renders(); got[len(got)-1] != "backend (created)" {
		t.Errorf("renders = %v", got)
	}
}

// Start timers: no SessionStart within 15 s is a late start (a warning;
// still starting), and within 60 s an error; a SessionStart without an
// empty input box within 5 s is blocked.
func TestStartTimers(t *testing.T) {
	t.Run("no SessionStart", func(t *testing.T) {
		var log eventLog
		h := newHarness(t, withEvents(&log))
		h.claude("backend").noStart = true
		h.b.Up("backend")
		h.advance(14 * time.Second)
		if st := h.state("backend"); st != state.Starting {
			t.Fatalf("at 14 s: %s", st)
		}
		h.advance(1500 * time.Millisecond)
		if st := h.state("backend"); st != state.Starting {
			t.Fatalf("at 15.5 s: %s, not still starting", st)
		}
		eventually(t, "the late warning", func() bool {
			for _, e := range log.take("backend") {
				if e.Step == progress.StepReady && e.Status == progress.Warn && strings.Contains(e.Msg, "not up after 15s") {
					return true
				}
			}
			return false
		})
		h.advance(45 * time.Second)
		live, _ := h.b.Live(context.Background())
		if l := live["backend"]; l.State != state.Error || l.StateReason != state.ReasonStartTimeout {
			t.Fatalf("at 60.5 s: %s (%s)", l.State, l.StateReason)
		}
	})
	t.Run("a late SessionStart", func(t *testing.T) {
		var log eventLog
		h := newHarness(t, withEvents(&log))
		h.claude("backend").late = 18 * time.Second
		h.b.Up("backend")
		var warned bool
		var ready *progress.Event
		eventually(t, "ready", func() bool {
			h.advance(500 * time.Millisecond)
			for _, e := range log.take("backend") {
				if e.Step == progress.StepReady && e.Status == progress.Warn {
					warned = true
				}
				if e.Final() {
					e := e
					ready = &e
				}
			}
			return ready != nil
		})
		if !warned || ready.Status == progress.Fail || !strings.Contains(ready.Msg, "late") {
			t.Fatalf("warned %v, then %s: %q", warned, ready.Status, ready.Msg)
		}
		if st := h.state("backend"); st != state.Idle {
			t.Errorf("after a late start: %s", st)
		}
	})
	t.Run("a dialog drawn at start", func(t *testing.T) {
		// Its SessionStart came: it's idle, whatever its window shows.
		h := newHarness(t)
		h.claude("backend").dialog = []string{"Do you trust the files in this folder?", "❯ 1. Yes, proceed", "  2. No, exit"}
		h.b.Up("backend")
		h.advance(30 * time.Second)
		if st := h.state("backend"); st != state.Idle {
			t.Fatalf("after 30 s: %s", st)
		}
	})
}

// A failed start is retried, not dropped.
func TestSpawnFailureRetries(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.vm.Fail["create"] = context.DeadlineExceeded
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Fatalf("after a failed start: %s", st)
	}
	h.advance(spawnRetry)
	if st := h.state("backend"); st != state.Working {
		t.Fatalf("after the retry: %s", st)
	}
	if n := len(h.claude("backend").prompts); n != 1 {
		t.Errorf("prompts = %d", n)
	}
}

// A Rex restart kills every harness (the VMs keep running): each is
// relaunched with claude --continue and no prompt, and the in-flight task
// is typed again once it's idle.
func TestRexRestart(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(3 * time.Second)
	calls := len(h.vm.Calls())
	h.rex.RestartServer()
	h.advance(500 * time.Millisecond)
	h.advance(5 * time.Second)
	if got := h.vm.Calls()[calls:]; len(got) != 0 {
		t.Errorf("the VMs were still running: %v", got)
	}
	// frontend comes back as it was; backend comes back with the message
	// of the turn that was cut off as its first prompt.
	for _, l := range h.rex.Launches()[2:] {
		name := flagValue(l.Argv, "--name")
		last := l.Argv[len(l.Argv)-1]
		if !slices.Contains(l.Argv, "--continue") || strings.HasPrefix(last, "[a2a") != (name == "backend-agent") {
			t.Errorf("relaunch = %q", l.Argv)
		}
	}
	if c := h.claude("backend"); len(c.prompts) != 2 || c.prompts[0] != c.prompts[1] {
		t.Errorf("the in-flight task wasn't re-delivered: %q", c.prompts)
	}
	if st := h.state("frontend"); st != state.Idle {
		t.Errorf("frontend = %s", st)
	}
}

// A session killed and recreated is watched again (a subscription by label
// goes blind after a recreate).
func TestSessionRecreated(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	h.rex.KillSession("backend")
	h.advance(time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Fatalf("after kill: %s", st)
	}
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(2 * time.Second)
	h.work("backend", "Editing")
	h.advance(time.Second)
	if st := h.state("backend"); st != state.Working {
		t.Fatalf("after respawn: %s", st)
	}
	h.stop("backend", 0)
	h.advance(100 * time.Millisecond)
	if st := h.state("backend"); st != state.Idle {
		t.Fatalf("status events don't arrive after the recreate: %s", st)
	}
}

// Checkpoint: a ref before every inbound task, with the folder's state
// (tested in depth in internal/checkpoint).
func TestCheckpointBeforeTask(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	sendNoWait(h, "frontend", "backend", "one")
	h.advance(3 * time.Second)
	sha := h.gitRef("backend", "refs/agentyard/checkpoints/t-1")
	if sha == "" {
		t.Fatal("no checkpoint")
	}
	es, _ := h.aud.Query(context.Background(), audit.Filter{Task: "t-1", Kind: "checkpoint"})
	if len(es) != 1 || es[0].Detail["sha"] != sha {
		t.Errorf("audit = %+v", es)
	}
}

// Traces: a task sent while working on another is in its trace, one hop
// deeper; max_hops and max_tasks_per_trace refuse past the limit.
func TestGuardrails(t *testing.T) {
	h := newHarness(t, withGuardrails(config.Guardrails{MaxHops: 2, MaxTasksPerTrace: 3, MaxTurnsPerTask: 3}))
	h.up("frontend")
	h.up("backend")
	sendNoWait(h, "frontend", "backend", "one")
	h.advance(3 * time.Second)
	// backend, working on t-1, asks frontend: hop 2 in trace tr-1.
	sub := sendNoWait(h, "backend", "frontend", "a question")
	got := h.mustCall("backend", wire.MethodGetTask, map[string]any{"task_id": sub})
	if got["trace"] != "tr-1" || got["hop"] != 2.0 {
		t.Fatalf("sub-task = %v", got)
	}
	h.advance(3 * time.Second)
	// frontend, working on t-2 (hop 2), can't go deeper.
	_, err := h.call("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": "deeper", "wait": false})
	if err == nil || !strings.Contains(err.Error(), "max_hops 2") {
		t.Fatalf("max_hops: %v", err)
	}
	sendNoWait(h, "backend", "frontend", "another question") // t-3, the trace's third
	_, err = h.call("backend", wire.MethodSendTask, map[string]any{"peer": "frontend", "message": "one more", "wait": false})
	if err == nil || !strings.Contains(err.Error(), "max_tasks_per_trace 3") {
		t.Fatalf("max_tasks_per_trace: %v", err)
	}
	// max_turns_per_task: backend's fourth prompt within t-1 fails it.
	h.submit("backend", "go on")
	h.submit("backend", "and on")
	h.submit("backend", "and on again")
	got = h.mustCall("frontend", wire.MethodGetTask, map[string]any{"task_id": "t-1"})
	if got["status"] != wire.TaskFailed || !strings.Contains(got["error"].(string), "max_turns_per_task") {
		t.Fatalf("max_turns: %v", got)
	}
	es, _ := h.aud.Query(context.Background(), audit.Filter{Trace: "tr-1", Kind: "guardrail"})
	if len(es) != 2 {
		t.Errorf("guardrail audit = %d", len(es))
	}
}

// approval_required: the task waits for agentyard approve before anything
// happens (no spawn); deny fails it and tells the sender.
func TestApproval(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	id := sendNoWait(h, "backend", "infra", "plan the db")
	h.advance(5 * time.Second)
	if got := h.mustCall("backend", wire.MethodGetTask, map[string]any{"task_id": id}); got["status"] != wire.TaskAwaitingApproval {
		t.Fatalf("task = %v", got)
	}
	if st := h.state("infra"); st != state.Stopped {
		t.Fatalf("infra started before approval: %s", st)
	}
	live, _ := h.b.Live(context.Background())
	if live["infra"].Inbox.AwaitingApproval != 1 {
		t.Errorf("inbox = %+v", live["infra"].Inbox)
	}
	if err := h.b.Approve(id); err != nil {
		t.Fatal(err)
	}
	h.advance(2 * time.Second)
	if st := h.state("infra"); st != state.Working {
		t.Fatalf("after approve: %s", st)
	}

	id2 := sendNoWait(h, "backend", "infra", "drop the db")
	if err := h.b.Deny(id2); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	p := h.pastes("backend")
	if len(p) != 1 || !strings.Contains(p[0], "failed: denied by the host user") {
		t.Fatalf("typed into backend: %q", p)
	}
}

// ACL: send_task only to peers; list_peers shows peers only.
func TestACL(t *testing.T) {
	h := newHarness(t)
	_, err := h.call("frontend", wire.MethodSendTask, map[string]any{"peer": "infra", "message": "x"})
	if err == nil || !strings.Contains(err.Error(), `"infra" isn't one of your peers. Your peers: backend`) {
		t.Fatalf("err = %v", err)
	}
	raw, err := h.call("frontend", wire.MethodListPeers, nil)
	if err != nil {
		t.Fatal(err)
	}
	var cards []map[string]any
	json.Unmarshal(raw, &cards)
	if len(cards) != 1 || cards[0]["name"] != "backend" || cards[0]["state"] != "stopped" || cards[0]["description"] == "" {
		t.Fatalf("list_peers = %s", raw)
	}
	for _, k := range []string{"host", "address", "accepts", "harness"} {
		if _, ok := cards[0][k]; !ok {
			t.Errorf("card lacks %s", k)
		}
	}
}

// get_task with no id, or a task id that isn't agentyard's, lists the
// caller's open tasks.
func TestGetTaskUnknown(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	sendNoWait(h, "frontend", "backend", "one")
	for _, id := range []string{"", "bash_8f2", "t-99"} {
		got := h.mustCall("frontend", wire.MethodGetTask, map[string]any{"task_id": id})
		tasks, _ := got["tasks"].([]any)
		if len(tasks) != 1 || tasks[0].(map[string]any)["task_id"] != "t-1" {
			t.Errorf("get_task(%q) = %v", id, got)
		}
		if id != "" && !strings.Contains(got["note"].(string), "look like t-N") {
			t.Errorf("note = %v", got["note"])
		}
	}
}

// cancel_task: a delivered task gets a cancel notice; replying fails.
func TestCancel(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	sendNoWait(h, "frontend", "backend", "one")
	h.advance(3 * time.Second)
	h.stop("backend", 0)
	got := h.mustCall("frontend", wire.MethodCancelTask, map[string]any{"task_id": "t-1"})
	if got["status"] != wire.TaskCanceled {
		t.Fatalf("cancel = %v", got)
	}
	h.advance(3 * time.Second)
	p := h.pastes("backend")
	if len(p) != 2 || !strings.HasPrefix(p[1], "[a2a cancel · from frontend · task t-1]") {
		t.Fatalf("typed = %q", p)
	}
	if _, err := h.call("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "x"}); err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Errorf("reply after cancel: %v", err)
	}
}

// A queued task cancelled before delivery is dropped, not typed.
func TestCancelBeforeDelivery(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	h.human("backend", "busy")
	sendNoWait(h, "frontend", "backend", "one")
	h.mustCall("frontend", wire.MethodCancelTask, map[string]any{"task_id": "t-1"})
	h.stop("backend", 0)
	h.advance(5 * time.Second)
	if p := h.pastes("backend"); len(p) != 0 {
		t.Fatalf("typed = %q", p)
	}
}

// The task outlives the wait: when the call is cancelled (Esc, TaskStop),
// the reply is typed in later.
func TestWaiterGone(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	call := h.callAsync("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": "one"})
	call.waitStarted(t)
	h.advance(3 * time.Second)
	call.cancel()
	<-call.done
	if call.err == nil {
		t.Fatal("a cancelled wait returned a result")
	}
	h.human("frontend", "never mind, carry on")
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "done anyway"})
	h.stop("frontend", 0)
	h.advance(3 * time.Second)
	if p := h.pastes("frontend"); len(p) != 1 || !strings.Contains(p[0], "done anyway") {
		t.Fatalf("typed = %q", p)
	}
}

// A reply with deviations and a breaking change puts them first.
func TestReplyDeviationsFirst(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	sendNoWait(h, "frontend", "backend", "one")
	h.advance(3 * time.Second)
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Paginated.",
		"artifacts": map[string]any{"deviations": "default page_size 10, not 5", "breaking": "the body is now an object"}})
	h.advance(3 * time.Second)
	p := h.pastes("frontend")
	if len(p) != 1 || !strings.HasPrefix(p[0], "[a2a reply · from backend · task t-1] BREAKING: the body is now an object\nDeviations from what you asked: default page_size 10, not 5\nPaginated.") {
		t.Fatalf("typed = %q", p)
	}
}

// The SessionStart brief names the a2a tools exactly, and the peers with
// their descriptions and read-only mounts.
func TestBrief(t *testing.T) {
	h := newHarness(t)
	raw, _ := json.Marshal(map[string]any{"source": "startup"})
	res, err := h.b.Hook("frontend", wire.HookParams{Event: "SessionStart", Input: raw}, h.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"you are `frontend`", "`backend`: Go stdlib HTTP API; owns openapi.yaml.", "/peers/backend",
		"a2a_send_task", "a2a_reply", "a2a_get_task", "a2a_check_inbox", "a2a_list_peers", "a2a_cancel_task", "replaces any earlier"} {
		if !strings.Contains(res.Stdout, want) {
			t.Errorf("brief lacks %q:\n%s", want, res.Stdout)
		}
	}
	if strings.Contains(res.Stdout, "infra") {
		t.Error("the brief names a non-peer")
	}
	res, _ = h.b.Hook("lead", wire.HookParams{Event: "SessionStart", Input: raw}, h.clk.Now())
	if !strings.Contains(res.Stdout, "orchestrator") || !strings.Contains(res.Stdout, "`frontend`") {
		t.Errorf("lead's brief:\n%s", res.Stdout)
	}
}

// Subagent hooks never confirm a send or count a turn.
func TestSubagentHooksIgnored(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	be := h.up("backend")
	be.deaf = true
	sendNoWait(h, "frontend", "backend", "one")
	h.advance(3 * time.Second)
	h.hookAt("backend", "UserPromptSubmit", map[string]any{"prompt": h.pastes("backend")[0], "agent_id": "sub-1"})
	h.advance(5 * time.Second)
	if n := len(h.pastes("backend")); n != 2 {
		t.Fatalf("a subagent hook confirmed the send: %d writes", n)
	}
}

// Live updates go to subscribers, and Watch serves registry cards.
func TestLiveWatch(t *testing.T) {
	h := newHarness(t)
	var mu sync.Mutex
	var saw []state.State
	cancel := h.b.Subscribe(func(addr string, l registry.Live) {
		if addr == "backend" {
			mu.Lock()
			saw = append(saw, l.State)
			mu.Unlock()
		}
	})
	defer cancel()
	h.up("backend")
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(saw, state.Starting) || saw[len(saw)-1] != state.Idle {
		t.Errorf("backend states seen = %v", saw)
	}
}

// A peer linked while a session runs reaches it with its next prompt, as
// context; an unchanged mesh adds nothing.
func TestBriefRefreshedWhenPeersChange(t *testing.T) {
	h := newHarness(t)
	start, _ := json.Marshal(map[string]any{"source": "startup"})
	prompt := func(p string) string {
		raw, _ := json.Marshal(map[string]any{"prompt": p})
		res, err := h.b.Hook("frontend", wire.HookParams{Event: "UserPromptSubmit", Input: raw}, h.clk.Now())
		if err != nil {
			t.Fatal(err)
		}
		return res.Stdout
	}
	h.up("frontend")
	h.b.Hook("frontend", wire.HookParams{Event: "SessionStart", Input: start}, h.clk.Now())
	if out := prompt("hello"); out != "" {
		t.Errorf("an unchanged mesh re-briefed: %q", out)
	}
	h.b.SetMesh(parseMesh(t, h.root, strings.Replace(testMesh, "frontend: [backend]", "frontend: [backend, infra]", 1)))
	out := prompt("ask infra about the DNS")
	if !strings.Contains(out, "peers changed") || !strings.Contains(out, "`infra`") || !strings.Contains(out, "a2a_send_task") {
		t.Errorf("the new peer's brief: %q", out)
	}
	if out := prompt("again"); out != "" {
		t.Errorf("briefed twice for one change: %q", out)
	}
}

// Spawn: an isolated agent whose project folder is the home folder doesn't
// start: its sandbox would get everything there.
func TestSpawnRefusesTheHomeFolder(t *testing.T) {
	var home string
	h := newHarness(t, func(h *harness, c *Config) {
		home = filepath.Join(h.root, "backend")
		c.UserHome = home
	})
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	live, _ := h.b.Live(context.Background())
	if l := live["backend"]; l.State != state.Error || !strings.Contains(l.StartError, "home folder") {
		t.Errorf("backend: %s %s %q", l.State, l.StateReason, l.StartError)
	}
	if !homeFolder(filepath.Dir(home), home) || !homeFolder("/", home) || homeFolder(filepath.Join(home, "code"), home) {
		t.Error("homeFolder")
	}
}

// Spawn: a start in a microVM gets smolvm first (VMTool), before its
// template is built; when that fails, the start fails with its error and
// nothing is built.
func TestSpawnGetsSmolvmFirst(t *testing.T) {
	var calls, builtBefore int
	var h *harness
	fail := false
	h = newHarness(t, func(_ *harness, c *Config) {
		c.VMTool = func(ctx context.Context, rep *progress.Reporter) (string, error) {
			calls++
			builtBefore = len(h.tpl.Builds())
			if fail {
				return "", errors.New("no network for the smolvm download")
			}
			return "1.45.1", nil
		}
	})
	h.up("frontend")
	s, _ := spec.Resolve(h.mesh, "backend")
	h.tpl.Forget(s.TemplateHash())
	before := len(h.tpl.Builds())
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(2 * time.Second)
	if calls < 2 || builtBefore != before || len(h.tpl.Builds()) != before+1 {
		t.Errorf("VMTool calls %d, builds before it %d (want %d), after %d", calls, builtBefore, before, len(h.tpl.Builds()))
	}

	// It fails: so does the start, with its error, and nothing is built.
	fail = true
	s, _ = spec.Resolve(h.mesh, "infra")
	h.tpl.Forget(s.TemplateHash())
	before = len(h.tpl.Builds())
	if err := h.b.Up("infra"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	if len(h.tpl.Builds()) != before {
		t.Errorf("built %v after VMTool failed", h.tpl.Builds()[before:])
	}
	live, _ := h.b.Live(context.Background())
	if l := live["infra"]; l.State != state.Error || !strings.Contains(l.StartError, "no network for the smolvm download") {
		t.Errorf("infra: %s %q", l.State, l.StartError)
	}
}

// An agent whose project folder is gone says that, at once, and starts once
// it's back.
func TestSpawnWithoutItsFolder(t *testing.T) {
	h := newHarness(t)
	dir := filepath.Join(h.root, "backend")
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	live, _ := h.b.Live(context.Background())
	if l := live["backend"]; l.State != state.Error || !strings.Contains(l.StartError, "was moved or deleted. Bring it back") {
		t.Errorf("backend: %s %s %q", l.State, l.StateReason, l.StartError)
	}
	if err := os.Rename(dir+".away", dir); err != nil {
		t.Fatal(err)
	}
	h.up("backend")
}

// A start that installs smolvm runs the plan that names it, so the agent
// isn't changed since it started (seen on Linux: every first agent was).
func TestVMToolBeforeThePlan(t *testing.T) {
	was := spec.SmolvmBin()
	defer spec.SetSmolvmBin(was)
	h := newHarness(t, func(_ *harness, c *Config) {
		c.VMTool = func(context.Context, *progress.Reporter) (string, error) {
			spec.SetSmolvmBin("/home/you/.agentyard/runtime/smolvm-1/smolvm")
			return "1", nil
		}
	})
	h.up("backend")
	h.b.mu.Lock()
	a := h.b.agents["backend"]
	h.b.mu.Unlock()
	now := h.b.printOf(a.spec)
	h.b.mu.Lock()
	defer h.b.mu.Unlock()
	if a.spawnPrint == "" || a.spawnPrint != now {
		t.Errorf("started from %q, now %q", a.spawnPrint, now)
	}
}

// A start's first prompt waits behind the harness's own question (trust
// this folder?) for as long as the user leaves it. Given up on meanwhile and
// queued again, it goes in when they answer: it isn't typed a second time.
func TestGuardLatePromptNotTypedTwice(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	be := h.claude("backend")
	h.mu.Lock()
	be.late = 3 * time.Minute
	h.mu.Unlock()
	sendNoWait(h, "frontend", "backend", "do it")
	eventually(t, "the late start", func() bool {
		h.advance(time.Second)
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(be.prompts) > 0
	})
	h.advance(3 * time.Second)
	h.replied("backend", "t-1")
	h.stop("backend", 0)
	h.advance(20 * time.Second)
	if n := len(h.pastes("backend")); n != 0 {
		t.Errorf("typed %d times after its first prompt", n)
	}
	if k := h.auditKinds("t-1"); !slices.Contains(k, "unconfirmed") || !slices.Contains(k, "delivered") {
		t.Errorf("t-1: %v", k)
	}
}
