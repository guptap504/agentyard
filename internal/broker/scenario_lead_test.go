package broker

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/checkpoint"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// Scenario 3 (PLAN §1): you talk to the lead orchestrator, which plans
// across projects and delegates to the project agents. Scripted like the
// skeleton runs in scenario_test.go:
//
//  1. lead sends backend and frontend their parts at once (two waiting
//     a2a_send_task calls, as Claude makes parallel tool calls);
//  2. both are stopped, so each starts with its task as its first prompt;
//  3. backend, on its task, asks frontend two questions (hop 2 of its
//     trace), and the trace's fan-out cap refuses a third;
//  4. frontend finishes its own part first, then answers backend, and
//     can't delegate a hop deeper (max_hops);
//  5. both replies come back to lead as tool results, nothing is typed
//     into lead, and lead summarises.
func TestLeadParallelDelegation(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log), withGuardrails(config.Guardrails{MaxHops: 2, MaxTasksPerTrace: 3, MaxTurnsPerTask: 25}))
	h.up("lead")
	h.human("lead", "Paginate GET /users in the backend, and page through users in the frontend.")
	h.advance(8 * time.Second)

	apiMsg := "Add page and page_size query params to GET /users and document them in openapi.yaml."
	uiMsg := "Show users page by page using GET /users?page=N&page_size=M; add next/prev."
	be := h.callAsync("lead", wire.MethodSendTask, map[string]any{"peer": "backend", "message": apiMsg, "tool_use_id": "toolu_be"})
	be.waitStarted(t)
	fe := h.callAsync("lead", wire.MethodSendTask, map[string]any{"peer": "frontend", "message": uiMsg, "tool_use_id": "toolu_fe"})
	fe.waitStarted(t)
	if m := be.messages(); m[0] != "task t-1 sent to backend (stopped)" {
		t.Errorf("backend's first progress = %q", m)
	}
	if m := fe.messages(); m[0] != "task t-2 sent to frontend (stopped)" {
		t.Errorf("frontend's first progress = %q", m)
	}
	h.advance(2 * time.Second)

	// Both started for their task, in parallel, each checkpointed first.
	for _, p := range []string{"backend", "frontend"} {
		if st := h.state(p); st != state.Working {
			t.Fatalf("%s = %s", p, st)
		}
	}
	for p, id := range map[string]string{"backend": "t-1", "frontend": "t-2"} {
		if h.gitRef(p, checkpoint.Ref(id)) == "" {
			t.Errorf("no checkpoint of %s before %s", p, id)
		}
	}
	var firsts []string
	for _, l := range h.rex.Launches()[1:] {
		firsts = append(firsts, l.Argv[len(l.Argv)-1][:len("[a2a · from lead · task t-1]")])
	}
	slices.Sort(firsts)
	if !slices.Equal(firsts, []string{"[a2a · from lead · task t-1]", "[a2a · from lead · task t-2]"}) {
		t.Errorf("first prompts = %q", firsts)
	}
	// Each of lead's sends is its own trace (lead isn't working on a task).
	if t1, t2 := h.taskView("t-1"), h.taskView("t-2"); t1.Trace != "tr-1" || t2.Trace != "tr-2" || t1.Hop != 1 || t2.Hop != 1 {
		t.Errorf("traces: t-1 %s/%d, t-2 %s/%d", t1.Trace, t1.Hop, t2.Trace, t2.Hop)
	}

	// backend, on t-1, asks frontend: hop 2 in tr-1. frontend is busy, so
	// both questions queue.
	h.work("backend", "Reading main.go")
	q1 := sendNoWait(h, "backend", "frontend", "Which page_size does the UI want by default?")
	q2 := sendNoWait(h, "backend", "frontend", "Do you need a total count in the response?")
	if v := h.taskView(q1); v.Trace != "tr-1" || v.Hop != 2 {
		t.Errorf("%s: %s hop %d", q1, v.Trace, v.Hop)
	}
	// tr-1 now has 3 tasks: max_tasks_per_trace refuses a fourth.
	_, err := h.call("backend", wire.MethodSendTask, map[string]any{"peer": "frontend", "message": "And the sort order?", "wait": false})
	if err == nil || !strings.Contains(err.Error(), "trace tr-1 already has 3 tasks (max_tasks_per_trace 3)") {
		t.Fatalf("fan-out cap: %v", err)
	}

	// frontend finishes its own part first: the reply returns in lead's
	// waiting call.
	h.work("frontend", "Editing ui.go")
	h.advance(40 * time.Second)
	h.mustCall("frontend", wire.MethodReply, map[string]any{"task_id": "t-2", "summary": "Added next/prev paging to the users view.",
		"artifacts": map[string]any{"commit": "7c1d2e3", "files": []string{"ui.go"}, "tests": "go test ok"}})
	feRes := fe.result(t)
	if feRes["status"] != wire.TaskCompleted || feRes["artifacts"].(map[string]any)["commit"] != "7c1d2e3" {
		t.Fatalf("lead's frontend call = %v", feRes)
	}
	h.stop("frontend", 0)
	h.advance(3 * time.Second)

	// backend's first question goes in once frontend is stably idle.
	if p := h.pastes("frontend"); len(p) != 1 || !strings.HasPrefix(p[0], "[a2a · from backend · task "+q1+"]") {
		t.Fatalf("typed into frontend: %q", p)
	}
	// frontend, on q1 (hop 2), can't go a hop deeper.
	_, err = h.call("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": "What's the max page_size?", "wait": false})
	if err == nil || !strings.Contains(err.Error(), "trace tr-1 is already 2 hops deep (max_hops 2)") {
		t.Fatalf("max_hops: %v", err)
	}
	h.mustCall("frontend", wire.MethodReply, map[string]any{"task_id": q1, "summary": "page_size 20 by default."})
	h.stop("frontend", 0)
	h.advance(3 * time.Second)
	if p := h.pastes("frontend"); len(p) != 2 || !strings.Contains(p[1], "task "+q2+"]") {
		t.Fatalf("typed into frontend: %q", p)
	}
	h.mustCall("frontend", wire.MethodReply, map[string]any{"task_id": q2, "summary": "Yes, include total."})
	h.stop("frontend", 0)

	// backend ends its turn; the two answers are typed in, one per turn.
	h.stop("backend", 0)
	h.advance(3 * time.Second)
	h.stop("backend", 0)
	h.advance(3 * time.Second)
	p := h.pastes("backend")
	if len(p) != 2 || !strings.HasPrefix(p[0], "[a2a reply · from frontend · task "+q1+"] page_size 20") || !strings.HasPrefix(p[1], "[a2a reply · from frontend · task "+q2+"] Yes, include total.") {
		t.Fatalf("typed into backend: %q", p)
	}
	h.work("backend", "Running go test")
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Paginated GET /users (page_size 20, with total).",
		"artifacts": map[string]any{"commit": "a1ed283", "files": []string{"main.go", "openapi.yaml"}, "breaking": "GET /users returns {users, page, page_size, total}"}})
	beRes := be.result(t)
	if beRes["status"] != wire.TaskCompleted || beRes["artifacts"].(map[string]any)["breaking"] == nil {
		t.Fatalf("lead's backend call = %v", beRes)
	}
	h.stop("backend", 0)

	// lead has both results as tool results: it summarises, and nothing
	// was ever typed into its pane.
	h.work("lead", "Reading /projects/backend/openapi.yaml")
	h.stop("lead", 0)
	h.advance(5 * time.Second)
	if p := h.pastes("lead"); len(p) != 0 {
		t.Errorf("typed into lead: %q", p)
	}
	for _, tk := range h.b.Tasks() {
		if tk.Status != wire.TaskCompleted {
			t.Errorf("%s is %s", tk.TaskID, tk.Status)
		}
	}
	es, _ := h.aud.Query(context.Background(), audit.Filter{Kind: "guardrail"})
	var limits []string
	for _, e := range es {
		limits = append(limits, e.Detail["limit"].(string)+" "+e.Agent)
	}
	if !slices.Equal(limits, []string{"max_tasks_per_trace backend", "max_hops frontend"}) {
		t.Errorf("guardrail audit = %v", limits)
	}
	var returned []string
	for _, e := range eventsOf(log.all(), progress.OpTasks, progress.StepTaskReturned) {
		if e.Agent == "lead" {
			returned = append(returned, e.Detail[progress.DetailTask].(string)+" "+e.Detail["via"].(string))
		}
	}
	slices.Sort(returned)
	if !slices.Equal(returned, []string{"t-1 tool_result", "t-2 tool_result"}) {
		t.Errorf("returned to lead: %v", returned)
	}
}
