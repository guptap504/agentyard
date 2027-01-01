package broker

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/checkpoint"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// The walking skeleton's five runs (the Phase 1 prototype, whose README
// listed them; it is in the history before its removal), replayed as
// scripted fake-driver event sequences. Times follow the recorded runs.

const humanPrompt = "Make the frontend show users page by page. The backend GET /users has no pagination yet."
const taskMsg = "Add page and page_size query params to GET /users (default page_size 5) and document them in openapi.yaml."

// Run 1: wait=false (haiku's choice). backend is stopped, so the task
// starts it with the envelope as its first prompt; its reply is typed into
// frontend once frontend is stably idle.
func TestRun1Delegation(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.human("frontend", humanPrompt)
	h.advance(10 * time.Second)

	res := h.mustCall("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": taskMsg, "wait": false, "tool_use_id": "toolu_01"})
	if res["task_id"] != "t-1" || res["status"] != wire.TaskSubmitted || !strings.Contains(res["note"].(string), "typed into your pane") {
		t.Fatalf("send_task = %v", res)
	}
	h.advance(1 * time.Second)

	// backend was spawned: instance created from the template, config
	// rendered, Rex session with the envelope as claude's first prompt.
	if got := h.vm.Calls()[2:]; !slices.Equal(got, []string{"create backend-agent", "start backend-agent"}) {
		t.Errorf("smolvm calls = %v", got)
	}
	if got := h.hn.Renders(); !slices.Equal(got, []string{"frontend (created)", "backend (created)"}) {
		t.Errorf("renders = %v", got)
	}
	launches := h.rex.Launches()
	argv := launches[len(launches)-1].Argv
	if argv[0] != "rex" || argv[1] != "new" || argv[2] != "backend" || slices.Contains(argv, "--continue") {
		t.Errorf("launch = %q", argv)
	}
	if env := argv[len(argv)-1]; !strings.HasPrefix(env, "[a2a · from frontend · task t-1] "+taskMsg) || !strings.Contains(env, `a2a_reply once with task_id "t-1"`) {
		t.Errorf("first prompt = %q", env)
	}
	if h.gitRef("backend", checkpoint.Ref("t-1")) == "" {
		t.Error("no checkpoint before the task")
	}
	if st := h.state("backend"); st != state.Working {
		t.Errorf("backend = %s", st)
	}
	task := h.mustCall("frontend", wire.MethodGetTask, map[string]any{"task_id": "t-1"})
	if task["status"] != wire.TaskWorking || task["trace"] != "tr-1" || task["hop"] != 1.0 {
		t.Errorf("get_task = %v", task)
	}

	// frontend builds its side meanwhile and ends its turn.
	h.work("frontend", "Writing main.go")
	h.advance(20 * time.Second)
	h.stop("frontend", 0)
	h.advance(20 * time.Second)

	// backend replies; nobody waits in a call, so the reply is typed.
	h.work("backend", "Running go test")
	r := h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Added page/page_size to GET /users.",
		"artifacts": map[string]any{"commit": "066398c", "branch": "main", "files": []string{"main.go", "openapi.yaml"}, "tests": "go test ok"}})
	if r["ok"] != true || r["delivered_to"] != "frontend" {
		t.Fatalf("reply = %v", r)
	}
	h.stop("backend", 0)
	h.advance(5 * time.Second)

	got := h.pastes("frontend")
	if len(got) != 1 || !strings.HasPrefix(got[0], "[a2a reply · from backend · task t-1] Added page/page_size") ||
		!strings.Contains(got[0], "commit 066398c; branch main; files main.go, openapi.yaml; tests go test ok") {
		t.Fatalf("typed into frontend: %q", got)
	}
	if len(h.pastes("backend")) != 0 {
		t.Error("nothing is typed into backend: its task went in as the first prompt")
	}
	for _, kind := range []string{"task_created", "checkpoint", "delivered", "replied", "typed"} {
		if !slices.Contains(h.auditKinds("t-1"), kind) {
			t.Errorf("audit for t-1 lacks %s: %v", kind, h.auditKinds("t-1"))
		}
	}
}

// Runs 2–4: wait=true. Claude moves the call to the background at 120 s and
// frontend ends its turn waiting on it; the broker keeps the call open with
// progress every 30 s, and the reply comes back as the tool result. Nothing
// is typed into frontend, even with a human's unsent text in the box (run
// 4).
func TestRun2BackgroundHandOff(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	h.human("frontend", humanPrompt+" Get that done in the backend first.")
	h.advance(10 * time.Second)

	call := h.callAsync("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": taskMsg})
	call.waitStarted(t)
	if msgs := call.messages(); len(msgs) != 1 || msgs[0] != "task t-1 sent to backend (idle)" {
		t.Fatalf("first progress = %v", msgs)
	}
	if call.progress[0].TaskID != "t-1" {
		t.Error("the first progress carries the task id")
	}
	h.advance(1500 * time.Millisecond)
	if p := h.pastes("backend"); len(p) != 1 || !strings.HasPrefix(p[0], "[a2a · from frontend · task t-1]") {
		t.Fatalf("typed into backend: %q", p)
	}
	h.work("backend", "Running pre-commit check script including soak test")

	h.advance(120 * time.Second) // Claude backgrounds the call; frontend ends its turn
	h.stop("frontend", 1)
	h.advance(100 * time.Millisecond)
	if st := h.state("frontend"); st != state.Waiting {
		t.Errorf("frontend = %s, want waiting", st)
	}
	h.keys("frontend", "quick question: how is the backend part going?") // run 4: a human's unsent text
	h.advance(37 * time.Second)

	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Paginated GET /users.",
		"artifacts": map[string]any{"commit": "5ef9f32", "branch": "agentyard/t-1", "breaking": "GET /users now returns {users, page, page_size, total}"}})
	res := call.result(t)
	if res["status"] != wire.TaskCompleted || res["summary"] != "Paginated GET /users." || res["artifacts"].(map[string]any)["breaking"] == nil {
		t.Fatalf("tool result = %v", res)
	}
	msgs := call.messages()
	if len(msgs) != 6 || !strings.HasPrefix(msgs[1], "backend: working · Running pre-commit check script including soak test · task t-1 · 30s") ||
		!strings.HasSuffix(msgs[5], "2m30s") {
		t.Errorf("progress = %q", msgs)
	}
	// The reply starts frontend's next turn by itself (a task notification).
	h.submit("frontend", "<task-notification>task completed</task-notification>")
	h.advance(30 * time.Second)
	if p := h.pastes("frontend"); len(p) != 0 {
		t.Errorf("nothing may be typed into frontend: %q", p)
	}
	if v := h.mustCall("frontend", wire.MethodCheckInbox, nil); len(v["replies"].([]any)) != 1 {
		t.Errorf("a tool-result reply stays in check_inbox (a written result isn't proof it was read): %v", v)
	}
}

// Run 5: the wait is capped (75 s), so the reply is typed. A human is at
// frontend's pane with unsent text when it arrives: it's held with an ask
// badge, never typed over the text, and goes in once the human's own turn
// is done and the pane has been idle for 2 s.
func TestRun5HumanActiveHold(t *testing.T) {
	h := newHarness(t)
	fe := h.up("frontend")
	h.up("backend")
	h.human("frontend", humanPrompt)
	h.advance(5 * time.Second)

	call := h.callAsync("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": taskMsg, "timeout": 75})
	call.waitStarted(t)
	h.advance(75 * time.Second)
	res := call.result(t)
	if res["status"] != wire.TaskWorking || res["task_id"] != "t-1" || !strings.Contains(res["note"].(string), "typed into your pane") {
		t.Fatalf("capped result = %v", res)
	}
	h.stop("frontend", 0)
	h.advance(20 * time.Second)

	// The human focuses frontend in Rex.app and types without Enter.
	h.rex.Attach(fe.session, true, fe.block)
	h.keys("frontend", "quick question: how is the backend part going?")
	h.advance(60 * time.Second)

	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Done: commit 4647321."})
	h.stop("backend", 0)
	h.advance(10 * time.Second)
	if p := h.pastes("frontend"); len(p) != 0 {
		t.Fatalf("typed over the human: %q", p)
	}
	live, _ := h.b.Live(t.Context())
	if in := live["frontend"].Inbox; in.AwaitingAccept != 1 {
		t.Errorf("inbox = %+v, want one awaiting accept", in)
	}
	if !h.badged("frontend", "blocked", "backend → t-1 waiting") {
		t.Errorf("no ask badge: %q", h.badges("frontend"))
	}

	// The human presses Enter: their own turn runs; the reply waits for it.
	h.keys("frontend", "\r")
	h.human("frontend", "quick question: how is the backend part going?")
	h.advance(13 * time.Second)
	if p := h.pastes("frontend"); len(p) != 0 {
		t.Fatalf("typed during the human's turn: %q", p)
	}
	h.stop("frontend", 0)
	h.advance(1500 * time.Millisecond)
	if p := h.pastes("frontend"); len(p) != 0 {
		t.Fatal("typed before 2 s of stable idle")
	}
	h.advance(2 * time.Second)
	p := h.pastes("frontend")
	if len(p) != 1 || !strings.HasPrefix(p[0], "[a2a reply · from backend · task t-1] Done: commit 4647321.") {
		t.Fatalf("typed = %q", p)
	}
	h.advance(time.Second)
	if live, _ := h.b.Live(t.Context()); live["frontend"].Inbox.Total() != 0 {
		t.Errorf("inbox after delivery = %+v", live["frontend"].Inbox)
	}
}

// The same hold when the human is in a terminal with `agentyard attach`
// (P12): Rex.app isn't even open, but the attached terminal owns the
// agent's block, so the person counts as at the pane.
func TestHumanAtAttachedTerminalHold(t *testing.T) {
	h := newHarness(t)
	fe := h.up("frontend")
	h.up("backend")
	h.human("frontend", humanPrompt)
	h.advance(5 * time.Second)
	call := h.callAsync("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": taskMsg, "timeout": 75})
	call.waitStarted(t)
	h.advance(75 * time.Second)
	call.result(t)
	h.stop("frontend", 0)
	h.advance(20 * time.Second)

	h.rex.AttachTerminal(fe.session, fe.block) // no Rex.app: h.rex.Attach is never called
	h.keys("frontend", "half a thought")
	h.advance(10 * time.Second)
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Done."})
	h.stop("backend", 0)
	h.advance(10 * time.Second)
	if p := h.pastes("frontend"); len(p) != 0 {
		t.Fatalf("typed over the attached human: %q", p)
	}
	if live, _ := h.b.Live(t.Context()); live["frontend"].Inbox.AwaitingAccept != 1 {
		t.Errorf("inbox = %+v, want one awaiting accept", live["frontend"].Inbox)
	}

	// They detach with the box cleared: the reply goes in.
	h.keys("frontend", "\x03")
	h.rex.AttachTerminal(fe.session)
	h.advance(5 * time.Second)
	if p := h.pastes("frontend"); len(p) != 1 {
		t.Fatalf("after detach typed = %q, want the reply", p)
	}
}

// Run 5, the surprise: the human's question made frontend read the reply
// through a2a_get_task, so the typed copy is dropped instead of costing a
// wasted turn (§3 guard 8).
func TestRun5SeenReplyDrop(t *testing.T) {
	h := newHarness(t)
	fe := h.up("frontend")
	h.up("backend")
	call := h.callAsync("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": taskMsg, "timeout": 75})
	call.waitStarted(t)
	h.advance(76 * time.Second)
	call.result(t)
	h.rex.Attach(fe.session, true, fe.block)
	h.keys("frontend", "quick question: how is the backend part going?")
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Done."})
	h.advance(10 * time.Second)

	h.keys("frontend", "\r")
	h.human("frontend", "quick question: how is the backend part going?")
	got := h.mustCall("frontend", wire.MethodGetTask, map[string]any{"task_id": "t-1"})
	if got["status"] != wire.TaskCompleted || got["summary"] != "Done." {
		t.Fatalf("get_task = %v", got)
	}
	h.advance(35 * time.Second)
	h.stop("frontend", 0)
	h.advance(10 * time.Second)
	if p := h.pastes("frontend"); len(p) != 0 {
		t.Fatalf("a seen reply was typed: %q", p)
	}
	if !slices.Contains(h.auditKinds("t-1"), "dropped") {
		t.Errorf("audit = %v", h.auditKinds("t-1"))
	}
	if v := h.mustCall("frontend", wire.MethodCheckInbox, nil); len(v["replies"].([]any)) != 0 {
		t.Errorf("read replies leave check_inbox: %v", v)
	}
}

// The VM stops (or the exec dies) mid-task: no hook fires, Rex reports the
// block's child_exited, the agent is stopped, and the in-flight task is
// re-delivered, which starts it again with --continue (P1: about 4 s).
func TestChildExitedRecovery(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	be := h.up("backend")
	h.mustCall("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": taskMsg, "wait": false})
	h.advance(1500 * time.Millisecond)
	h.work("backend", "Editing main.go")
	h.advance(30 * time.Second)

	h.vm.StopMachine("backend-agent")
	h.rex.Exit(be.block)
	h.advance(100 * time.Millisecond)
	h.advance(3 * time.Second)

	if got := h.vm.Calls()[4:]; !slices.Equal(got, []string{"start backend-agent"}) {
		t.Errorf("recovery should only start the existing instance: %v", got)
	}
	launches := h.rex.Launches()
	l := launches[len(launches)-1]
	if l.Argv[1] != "window" || !slices.Contains(l.Argv, "--continue") || !strings.HasPrefix(l.Argv[len(l.Argv)-1], "[a2a · from frontend · task t-1]") {
		t.Errorf("relaunch = %q", l.Argv)
	}
	if st := h.state("backend"); st != state.Working {
		t.Errorf("backend after recovery = %s", st)
	}
	if c := h.claude("backend"); len(c.prompts) != 2 || c.prompts[0] != c.prompts[1] {
		t.Errorf("the task's message is re-delivered once: %d prompts", len(c.prompts))
	}
	// The re-delivered task can be finished as usual.
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Done after a restart."})
	h.stop("backend", 0)
	h.advance(5 * time.Second)
	if p := h.pastes("frontend"); len(p) != 1 || !strings.Contains(p[0], "Done after a restart.") {
		t.Errorf("reply = %q", p)
	}
}

// badges returns the agentyard badges written into an agent (decoded).
func (h *harness) badges(addr string) []string {
	var out []string
	for _, argv := range h.vm.Execs(addr + "-agent") {
		out = append(out, decodeBadge(argv[len(argv)-1]))
	}
	return out
}

func (h *harness) badged(addr, st, msgPrefix string) bool {
	for _, b := range h.badges(addr) {
		if strings.HasPrefix(b, st+" ") && strings.Contains(b, msgPrefix) {
			return true
		}
	}
	return false
}

// decodeBadge turns an OSC 7501 badge into "state msg" (or "clear").
func decodeBadge(seq string) string {
	body := strings.TrimSuffix(strings.TrimPrefix(seq, "\x1b]7501;"), "\x1b\\")
	fields := map[string]string{}
	for kv := range strings.SplitSeq(body, ":") {
		k, v, _ := strings.Cut(kv, "=")
		fields[k] = v
	}
	if fields["state"] == "clear" {
		return "clear"
	}
	msg, _ := decodeB64(fields["msg"])
	return fields["state"] + " " + msg
}

func decodeB64(s string) (string, error) {
	var out []byte
	err := json.Unmarshal([]byte(`"`+s+`"`), &out)
	return string(out), err
}

// A harness that ends with nothing to do and nobody stopping it says so,
// until it's started again or stopped by someone. It isn't started again by
// itself, and its VM stops too (it used to stay up, 8 GB, for good).
func TestEndedByItself(t *testing.T) {
	h := newHarness(t)
	be := h.up("backend")
	reason := func() state.Reason {
		live, _ := h.b.Live(t.Context())
		return live["backend"].StateReason
	}
	h.rex.Exit(be.block)
	h.advance(3 * time.Second)
	if st, why := h.state("backend"), reason(); st != state.Stopped || why != state.ReasonEnded {
		t.Errorf("after its exit: %s %q", st, why)
	}
	if n := h.launchesOf("backend-agent"); n != 1 || h.running("backend-agent") {
		t.Errorf("after its exit: launched %d times, VM calls %v", n, h.vm.Calls())
	}
	h.up("backend")
	if why := reason(); why != "" {
		t.Errorf("up again: %q", why)
	}
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	if st, why := h.state("backend"), reason(); st != state.Stopped || why != "" {
		t.Errorf("stopped: %s %q", st, why)
	}
}
