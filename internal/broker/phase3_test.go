package broker

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// Phase 3: orchestrators, reads, idle_timeout, ask/accept/defer,
// approvals, pause/resume/kill and the spawn recreate guard.

// createOf is the smolvm create argv the broker ran for a VM.
func (h *harness) createOf(vm string) []string {
	for _, c := range slices.Backward(h.vm.Creates()) {
		if flagValue(c, "--name") == vm {
			return c
		}
	}
	h.t.Fatalf("no create for %s in %v", vm, h.vm.Calls())
	return nil
}

func mountsOf(argv []string) []string {
	var out []string
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "-v" {
			out = append(out, argv[i+1])
		}
	}
	return out
}

func (h *harness) briefOf(addr string) string {
	h.t.Helper()
	raw, _ := json.Marshal(map[string]any{"source": "startup"})
	res, err := h.b.Hook(addr, wire.HookParams{Event: "SessionStart", Input: raw}, h.clk.Now())
	if err != nil {
		h.t.Fatal(err)
	}
	return res.Stdout
}

func (h *harness) live(addr string) map[string]any {
	l, _ := h.b.Live(context.Background())
	raw, _ := json.Marshal(l[addr])
	var m map[string]any
	json.Unmarshal(raw, &m)
	return m
}

func (h *harness) taskView(id string) wire.Task {
	h.t.Helper()
	for _, t := range h.b.Tasks() {
		if t.TaskID == id {
			return t
		}
	}
	h.t.Fatalf("no task %s", id)
	return wire.Task{}
}

func eventsOf(evs []progress.Event, op progress.Op, step string) []progress.Event {
	var out []progress.Event
	for _, e := range evs {
		if e.Op == op && (step == "" || e.Step == step) {
			out = append(out, e)
		}
	}
	return out
}

func (l *eventLog) all() []progress.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.ev)
}

// --- orchestrators (decision 4: a VM with read-only project mounts) ---

const twoLeads = `
version: 1
projects:
  frontend: { path: $ROOT/frontend, description: "Go CLI that lists users." }
  backend:  { path: $ROOT/backend, description: "Go stdlib HTTP API." }
  infra:    { path: $ROOT/infra }
orchestrator:
  lead:    { coordinates: [frontend, backend] }
  planner: { coordinates: [infra] }
peers:
  frontend: [backend]
`

// An orchestrator's VM shares none of the projects it coordinates (it
// asks their agents, so it can coordinate any number: a microVM shares at
// most 11 folders), has no /workspace, and works in its home. Every
// orchestrator gets one window in the shared Rex session mesh.
func TestOrchestratorSpawn(t *testing.T) {
	h := newHarness(t, withMesh(twoLeads))
	h.up("lead")
	argv := h.createOf("lead-agent")
	for _, m := range mountsOf(argv) {
		if strings.Contains(m, h.root) || strings.Contains(m, ":/workspace") || strings.Contains(m, "/projects") {
			t.Errorf("lead mounts %s", m)
		}
	}
	if flagValue(argv, "-w") != "/home/agent" {
		t.Errorf("workdir = %q", flagValue(argv, "-w"))
	}
	h.up("planner")
	var rexArgv [][]string
	for _, l := range h.rex.Launches() {
		rexArgv = append(rexArgv, l.Argv[:6])
	}
	if !slices.EqualFunc(rexArgv, [][]string{{"rex", "new", "mesh", "--window", "lead", "--json"}, {"rex", "window", "new", "-s", "mesh", "planner"}}, slices.Equal) {
		t.Errorf("rex launches = %q", rexArgv)
	}
	if slices.ContainsFunc(mountsOf(h.createOf("planner-agent")), func(m string) bool { return strings.Contains(m, h.root) }) {
		t.Errorf("planner's mounts = %v", mountsOf(h.createOf("planner-agent")))
	}
	if k := h.b.Kinds(); k["lead"] != "orchestrator" || k["planner"] != "orchestrator" || k["backend"] != "project" {
		t.Errorf("kinds = %v", k)
	}

	brief := h.briefOf("lead")
	for _, want := range []string{"you are `lead`, an orchestrator", "no copy of the projects you coordinate", "ask its agent with a2a_send_task",
		"`frontend`: Go CLI that lists users.;", "`backend`: Go stdlib HTTP API.", "send them in parallel", "summarise them for the user", "a2a_send_task"} {
		if !strings.Contains(brief, want) {
			t.Errorf("lead's brief lacks %q:\n%s", want, brief)
		}
	}
	if strings.Contains(brief, "infra") {
		t.Errorf("lead's brief names a project it doesn't coordinate:\n%s", brief)
	}

	// A command that asks for a password is the user's to answer, in a tab.
	for addr, sandboxed := range map[string]bool{"lead": true, "frontend": true} {
		if b := h.briefOf(addr); !strings.Contains(b, "sudo or another password") || strings.Contains(b, "Your tabs are in your sandbox too") != sandboxed {
			t.Errorf("%s's brief on commands that need the user:\n%s", addr, b)
		}
	}

	// It can send to every project it coordinates, and only those.
	for _, p := range []string{"frontend", "backend"} {
		if res := h.mustCall("lead", wire.MethodSendTask, map[string]any{"peer": p, "message": "look", "wait": false}); res["status"] != wire.TaskSubmitted {
			t.Errorf("lead → %s: %v", p, res)
		}
	}
	if _, err := h.call("lead", wire.MethodSendTask, map[string]any{"peer": "infra", "message": "x", "wait": false}); err == nil || !strings.Contains(err.Error(), "Your peers: frontend, backend") {
		t.Errorf("lead → infra: %v", err)
	}
	// A plain tab in the shared mesh session belongs to no one VM: it's
	// left alone.
	if replacesTabs(h.b.agents["lead"].spec) {
		t.Error("an orchestrator's session replaces plain tabs")
	}
}

// A scratch agent has no folder either, and manages none: its brief says so,
// it has the agents' tools and not the orchestrators', and its peers.
func TestScratchSpawn(t *testing.T) {
	h := newHarness(t, withMesh(twoLeads+"scratch:\n  notes: { description: \"Odd jobs.\" }\n"))
	h.up("notes")
	argv := h.createOf("notes-agent")
	for _, m := range mountsOf(argv) {
		if strings.Contains(m, h.root) || strings.Contains(m, ":/workspace") {
			t.Errorf("notes mounts %s", m)
		}
	}
	if flagValue(argv, "-w") != "/home/agent" {
		t.Errorf("workdir = %q", flagValue(argv, "-w"))
	}
	if l := h.rex.Launches(); len(l) != 1 || !slices.Equal(l[0].Argv[:6], []string{"rex", "new", "mesh", "--window", "notes", "--json"}) {
		t.Errorf("rex launches = %q", l)
	}
	if k := h.b.Kinds(); k["notes"] != "scratch" {
		t.Errorf("kinds = %v", k)
	}
	if replacesTabs(h.b.agents["notes"].spec) {
		t.Error("its session, which others share, replaces plain tabs")
	}
	brief := h.briefOf("notes")
	for _, want := range []string{"you are `notes`, a scratch agent", "You have no project", "You have no peers", "You may have subagents", "are tasks for you", "a2a_reply(task_id", "a2a_get_task"} {
		if !strings.Contains(brief, want) {
			t.Errorf("its brief lacks %q:\n%s", want, brief)
		}
	}
	for _, no := range []string{"/workspace", "You also manage agentyard", "agentyard_add_agent"} {
		if strings.Contains(brief, no) {
			t.Errorf("its brief has %q:\n%s", no, brief)
		}
	}
	if _, err := h.call("notes", wire.MethodStatus, nil); err == nil || !strings.Contains(err.Error(), "only for orchestrators") {
		t.Errorf("it uses an orchestrator's tool: %v", err)
	}
}

// --- reads: read-only peeks at /peers/<name> ---

const readsMesh = `
version: 1
projects:
  frontend: { path: $ROOT/frontend, reads: [backend, infra] }
  backend:  { path: $ROOT/backend, description: "Go stdlib HTTP API." }
  infra:    { path: $ROOT/infra, reads: [backend] }
peers:
  frontend: [backend]
`

// reads mounts each folder read-only at /peers/<name>, and the brief says
// so, for peers and non-peers alike, even for an agent with no peers.
func TestReadsPeek(t *testing.T) {
	h := newHarness(t, withMesh(readsMesh))
	h.up("frontend")
	got := mountsOf(h.createOf("frontend-agent"))
	for _, want := range []string{filepath.Join(h.root, "backend") + ":/peers/backend:ro", filepath.Join(h.root, "infra") + ":/peers/infra:ro", filepath.Join(h.root, "frontend") + ":/workspace"} {
		if !slices.Contains(got, want) {
			t.Errorf("frontend's mounts lack %s: %v", want, got)
		}
	}
	brief := h.briefOf("frontend")
	for _, want := range []string{"`backend`: Go stdlib HTTP API. (its repo is mounted read-only at /peers/backend: read, build and run it there)",
		"Read-only copies of other projects are mounted for you: `infra` at /peers/infra"} {
		if !strings.Contains(brief, want) {
			t.Errorf("frontend's brief lacks %q:\n%s", want, brief)
		}
	}
	brief = h.briefOf("infra")
	if !strings.Contains(brief, "`backend` at /peers/backend") || !strings.Contains(brief, "You have no peers") {
		t.Errorf("infra's brief (reads, no peers):\n%s", brief)
	}
}

// --- idle_timeout ---

const idleMesh = `
version: 1
defaults:
  idle_timeout: 30m
projects:
  frontend: { path: $ROOT/frontend }
  backend:  { path: $ROOT/backend }
  infra:    { path: $ROOT/infra, lifecycle: resident }
peers:
  frontend: [backend, infra]
`

// startedForTask has frontend (started by up) send backend a task, which
// starts backend for it, and lets it reply. backend is then idle with
// nothing open: an idle_timeout candidate.
func startedForTask(h *harness, to string) {
	h.t.Helper()
	h.up("frontend")
	id := sendNoWait(h, "frontend", to, "add an endpoint")
	h.advance(2 * time.Second)
	if st := h.state(to); st != state.Working {
		h.t.Fatalf("%s = %s", to, st)
	}
	h.mustCall(to, wire.MethodReply, map[string]any{"task_id": id, "summary": "done"})
	h.stop(to, 0)
	h.advance(3 * time.Second) // the reply is typed into frontend
	h.stop("frontend", 0)
	h.advance(3 * time.Second)
}

func TestIdleTimeout(t *testing.T) {
	t.Run("stops an agent started for a message after 30 min idle", func(t *testing.T) {
		var log eventLog
		h := newHarness(t, withMesh(idleMesh), withEvents(&log))
		startedForTask(h, "backend")
		h.advance(29 * time.Minute)
		if st := h.state("backend"); st != state.Idle {
			t.Fatalf("backend after 29 min = %s", st)
		}
		h.advance(time.Minute)
		if st := h.state("backend"); st != state.Stopped {
			t.Fatalf("backend after 30 min idle = %s", st)
		}
		if st := h.state("frontend"); st != state.Idle {
			t.Errorf("frontend (started by up) = %s: idle_timeout applies only to agents started for a message", st)
		}
		if !slices.Contains(h.vm.Calls(), "stop backend-agent") {
			t.Errorf("backend's VM wasn't stopped: %v", h.vm.Calls())
		}
		stops := eventsOf(log.all(), progress.OpStop, progress.StepStopped)
		if len(stops) != 1 || stops[0].Agent != "backend" || !strings.HasPrefix(stops[0].Msg, "stopped after 30 min idle (idle_timeout): stopped its VM backend-agent") ||
			stops[0].Detail["by"] != "idle_timeout" || stops[0].Detail["idle_timeout_s"] != 1800 {
			t.Fatalf("stop events = %+v", stops)
		}
		t.Logf("idle stop event: %s", stops[0].Msg)
		es, _ := h.aud.Query(context.Background(), audit.Filter{Agent: "backend", Kind: "idle_stopped"})
		if len(es) != 1 || es[0].Detail["idle_timeout_s"] != 1800.0 {
			t.Errorf("audit = %+v", es)
		}
		// The next task starts it again, as for any stopped agent.
		sendNoWait(h, "frontend", "backend", "one more")
		h.advance(2 * time.Second)
		if st := h.state("backend"); st != state.Working {
			t.Errorf("backend after a new task = %s", st)
		}
	})

	t.Run("focusing it exempts it until it stops", func(t *testing.T) {
		var log eventLog
		h := newHarness(t, withMesh(idleMesh), withEvents(&log))
		startedForTask(h, "backend")
		be := h.claude("backend")
		h.rex.Attach(be.session, true, be.block)
		h.advance(2 * time.Second)
		h.rex.Attach(be.session, false, "")
		h.advance(45 * time.Minute)
		if st := h.state("backend"); st != state.Idle {
			t.Fatalf("a focused agent was idle-stopped: %s", st)
		}
		idle := eventsOf(log.all(), progress.OpState, progress.StepIdle)
		if len(idle) != 1 || !strings.Contains(idle[0].Msg, "you focused it, so idle_timeout (30 min) no longer stops it") {
			t.Errorf("idle events = %+v", idle)
		}
	})

	t.Run("typing into it exempts it", func(t *testing.T) {
		h := newHarness(t, withMesh(idleMesh), withStore())
		startedForTask(h, "backend")
		h.human("backend", "what did you just change?")
		h.stop("backend", 0)
		h.advance(45 * time.Minute)
		if st := h.state("backend"); st != state.Idle {
			t.Fatalf("an agent someone typed into was idle-stopped: %s", st)
		}
		// The touch is persisted: after a daemon restart it still holds.
		h.restartBroker()
		h.stop("backend", 0)
		h.advance(45 * time.Minute)
		if st := h.state("backend"); st != state.Idle {
			t.Fatalf("after a daemon restart the touch was forgotten: %s", st)
		}
	})

	t.Run("resident agents are never idle-stopped", func(t *testing.T) {
		h := newHarness(t, withMesh(idleMesh))
		startedForTask(h, "infra")
		h.advance(2 * time.Hour)
		if st := h.state("infra"); st != state.Idle {
			t.Fatalf("a resident agent was idle-stopped: %s", st)
		}
	})

	t.Run("an open task keeps it up", func(t *testing.T) {
		h := newHarness(t, withMesh(idleMesh))
		h.up("frontend")
		sendNoWait(h, "frontend", "backend", "a long one")
		h.advance(2 * time.Second)
		h.stop("backend", 0) // its turn ends, but it hasn't replied
		h.advance(5 * time.Second)
		h.stop("backend", 0) // and not when it was reminded
		h.advance(2 * time.Hour)
		if st := h.state("backend"); st != state.Idle {
			t.Fatalf("an agent with an open task was idle-stopped: %s", st)
		}
	})

	t.Run("off by default", func(t *testing.T) {
		h := newHarness(t)
		h.up("frontend")
		id := sendNoWait(h, "frontend", "backend", "x")
		h.advance(2 * time.Second)
		h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": id, "summary": "done"})
		h.stop("backend", 0)
		h.advance(3 * time.Hour)
		if st := h.state("backend"); st != state.Idle {
			t.Fatalf("idle_timeout off, yet backend = %s", st)
		}
	})
}

// --- inbound: ask, accept, defer, queue ---

const askMesh = `
version: 1
projects:
  frontend: { path: $ROOT/frontend }
  backend:  { path: $ROOT/backend, inbound: ask }
  infra:    { path: $ROOT/infra, inbound: queue }
peers:
  frontend: [backend, infra]
`

// inbound: ask with you at the pane: the task waits with a badge, the
// sender is told why, accept hands it over, and defer puts it off until
// nobody has been at the pane for a minute.
func TestAskAcceptDefer(t *testing.T) {
	var log eventLog
	h := newHarness(t, withMesh(askMesh), withEvents(&log))
	h.up("frontend")
	be := h.up("backend")
	h.rex.Attach(be.session, true, be.block) // you're looking at backend, box empty
	h.advance(2 * time.Second)

	call := h.callAsync("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": "rename the users table"})
	call.waitStarted(t)
	h.advance(5 * time.Second)
	if p := h.pastes("backend"); len(p) != 0 {
		t.Fatalf("typed while you're at an ask pane: %q", p)
	}
	if in := h.live("backend")["inbox"].(map[string]any); in["awaiting_accept"] != 1.0 {
		t.Errorf("inbox = %v", in)
	}
	if !h.badged("backend", "blocked", "frontend → t-1 waiting: rename the users table · agentyard accept t-1") {
		t.Errorf("badges = %q", h.badges("backend"))
	}
	if tk := h.taskView("t-1"); tk.Held != "accept" || !strings.Contains(tk.PeerState, "idle, but the user is at its pane: waiting for them to hand it over (agentyard accept t-1, or agentyard defer t-1)") {
		t.Errorf("status task = %+v", tk)
	}
	h.advance(30 * time.Second)
	msgs := call.messages()
	if !strings.HasPrefix(msgs[len(msgs)-1], "backend: idle, but the user is at its pane: waiting for them to hand it over (agentyard accept t-1, or agentyard defer t-1) · task t-1") {
		t.Errorf("sender's progress = %q", msgs)
	}
	t.Logf("sender sees: %s", msgs[len(msgs)-1])
	held := eventsOf(log.all(), progress.OpTasks, progress.StepTaskHeld)
	if len(held) == 0 || !strings.Contains(held[0].Msg, "you're at the pane: ask asks first (agentyard accept)") {
		t.Errorf("held events = %s", dump(held))
	}

	// defer: no more asking; still at the pane, so it waits.
	if err := h.b.Defer("t-1"); err != nil {
		t.Fatal(err)
	}
	h.advance(2 * time.Minute)
	if p := h.pastes("backend"); len(p) != 0 {
		t.Fatalf("a deferred task was typed while you're at the pane: %q", p)
	}
	if tk := h.taskView("t-1"); tk.Held != "deferred" || !strings.HasPrefix(tk.PeerState, "deferred by the user") {
		t.Errorf("deferred task = %+v", tk)
	}
	if in := h.live("backend")["inbox"].(map[string]any); in["awaiting_accept"] != 0.0 || in["queued"] != 1.0 {
		t.Errorf("inbox after defer = %v", in)
	}
	// You leave the pane: a minute later it goes in by itself.
	h.rex.Attach(be.session, false, "")
	h.advance(30 * time.Second)
	if p := h.pastes("backend"); len(p) != 0 {
		t.Fatalf("typed before you'd been away a minute: %q", p)
	}
	h.advance(40 * time.Second)
	if p := h.pastes("backend"); len(p) != 1 || !strings.HasPrefix(p[0], "[a2a · from frontend · task t-1]") {
		t.Fatalf("after you left: %q", p)
	}
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "renamed"})
	if res := call.result(t); res["status"] != wire.TaskCompleted {
		t.Errorf("result = %v", res)
	}
	h.stop("backend", 0)
	h.advance(3 * time.Second)

	// accept: typed in even with you at the pane (the guards still apply).
	h.rex.Attach(be.session, true, be.block)
	h.advance(2 * time.Second)
	id := sendNoWait(h, "frontend", "backend", "and the index")
	h.advance(5 * time.Second)
	if p := h.pastes("backend"); len(p) != 1 {
		t.Fatalf("typed before accept: %q", p)
	}
	if err := h.b.Accept(id); err != nil {
		t.Fatal(err)
	}
	h.advance(2 * time.Second)
	if p := h.pastes("backend"); len(p) != 2 || !strings.Contains(p[1], "task "+id+"]") {
		t.Fatalf("after accept: %q", p)
	}
	if err := h.b.Defer(id); err == nil || !strings.Contains(err.Error(), "was delivered already") {
		t.Errorf("defer of a delivered task: %v", err)
	}
	if err := h.b.Accept("t-99"); err == nil || !strings.Contains(err.Error(), "no task t-99") {
		t.Errorf("accept of an unknown task: %v", err)
	}
}

// inbound: queue holds while you're at the pane, and sends once you're
// not.
func TestInboundQueue(t *testing.T) {
	h := newHarness(t, withMesh(askMesh))
	h.up("frontend")
	in := h.up("infra")
	h.rex.Attach(in.session, true, in.block)
	h.advance(2 * time.Second)
	sendNoWait(h, "frontend", "infra", "plan")
	h.advance(10 * time.Second)
	if p := h.pastes("infra"); len(p) != 0 {
		t.Fatalf("queue typed while you're at the pane: %q", p)
	}
	if tk := h.taskView("t-1"); tk.Held != "accept" || !strings.Contains(tk.PeerState, "inbound policy is queue") {
		t.Errorf("task = %+v", tk)
	}
	h.rex.Attach(in.session, false, "")
	h.advance(2 * time.Second)
	if p := h.pastes("infra"); len(p) != 1 {
		t.Fatalf("after you left: %q", p)
	}
}

// --- approvals ---

// approval_required: the sender's progress says it waits for you, status
// lists it as held for approval, and events report op task, step
// task.approval: waiting, approved, denied.
func TestApprovalFlow(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("backend")
	call := h.callAsync("backend", wire.MethodSendTask, map[string]any{"peer": "infra", "message": "plan the db"})
	call.waitStarted(t)
	if msgs := call.messages(); len(msgs) != 1 || msgs[0] != "task t-1 sent to infra: waiting for your approval in agentyard (agentyard approve t-1)" {
		t.Fatalf("first progress = %q", msgs)
	}
	h.advance(30 * time.Second)
	if msgs := call.messages(); msgs[len(msgs)-1] != "infra: waiting for your approval in agentyard (agentyard approve t-1) · task t-1 · 30s" {
		t.Errorf("progress = %q", msgs)
	}
	if tk := h.taskView("t-1"); tk.Held != "approval" || tk.Status != wire.TaskAwaitingApproval {
		t.Errorf("status task = %+v", tk)
	}
	if st := h.state("infra"); st != state.Stopped {
		t.Fatalf("infra started before approval: %s", st)
	}
	if err := h.b.Accept("t-1"); err == nil || !strings.Contains(err.Error(), "waiting for approval, not for accept") {
		t.Errorf("accept of an approval: %v", err)
	}
	if err := h.b.Approve("t-1"); err != nil {
		t.Fatal(err)
	}
	h.advance(2 * time.Second)
	if st := h.state("infra"); st != state.Working {
		t.Fatalf("infra after approve = %s", st)
	}
	h.mustCall("infra", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "planned"})
	if res := call.result(t); res["status"] != wire.TaskCompleted {
		t.Errorf("result = %v", res)
	}
	res := h.mustCall("backend", wire.MethodSendTask, map[string]any{"peer": "infra", "message": "drop the db", "wait": false})
	if !strings.Contains(res["note"].(string), "waits for the user's approval in agentyard (agentyard approve t-2)") {
		t.Errorf("wait=false note = %v", res["note"])
	}
	if err := h.b.Deny("t-2"); err != nil {
		t.Fatal(err)
	}
	ap := eventsOf(log.all(), progress.OpTasks, progress.StepTaskApproval)
	if got := steps(ap); !slices.Equal(got, []string{"task.approval info", "task.approval ok", "task.approval info", "task.approval fail"}) {
		t.Fatalf("approval events:\n%s", dump(ap))
	}
	if !strings.Contains(ap[0].Msg, "t-1 from backend waits for your approval: infra is approval_required (agentyard approve t-1, or agentyard deny t-1)") || ap[0].Agent != "infra" {
		t.Errorf("waiting event = %+v", ap[0])
	}
	t.Logf("approval events:\n%s", dump(ap))
}

// --- pause, resume, kill ---

func TestPauseResume(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log), withStore())
	h.up("frontend")
	if _, err := h.b.Pause(""); err != nil {
		t.Fatal(err)
	}
	// Nothing is started for a message while paused…
	res := h.mustCall("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": "one", "wait": false})
	if !strings.HasPrefix(res["note"].(string), "Sent, but agentyard delivery is paused by the user: it's queued until they resume.") {
		t.Errorf("note = %v", res["note"])
	}
	h.advance(10 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Fatalf("backend started while paused: %s", st)
	}
	if tk := h.taskView("t-1"); tk.Held != "paused" || tk.PeerState != pausedWhy {
		t.Errorf("task = %+v", tk)
	}
	held := eventsOf(log.all(), progress.OpTasks, progress.StepTaskHeld)
	if len(held) != 1 || held[0].Msg != "t-1 from frontend held: paused by you (agentyard resume)" {
		t.Errorf("held events:\n%s", dump(held))
	}
	t.Logf("paused task event: %s", held[0].Msg)
	// …and it survives a daemon restart.
	h.restartBroker()
	if all, _ := h.b.PauseState(); !all {
		t.Fatal("the pause was forgotten across a restart")
	}
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Fatalf("backend started while paused: %s", st)
	}
	if _, err := h.b.Resume("tr-1"); err == nil || !strings.Contains(err.Error(), "everything is paused, not just tr-1") {
		t.Errorf("resume of one trace under a full pause: %v", err)
	}
	if ids, err := h.b.Resume(""); err != nil || !slices.Equal(ids, []string{"t-1"}) {
		t.Fatalf("resume = %v, %v", ids, err)
	}
	h.advance(2 * time.Second)
	if st := h.state("backend"); st != state.Working {
		t.Fatalf("backend after resume = %s", st)
	}
	if _, err := h.b.Resume(""); err == nil || err.Error() != "delivery isn't paused" {
		t.Errorf("resume twice: %v", err)
	}

	// One trace: its messages wait, others go.
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "done"})
	h.stop("backend", 0)
	if _, err := h.b.Pause("tr-1"); err != nil {
		t.Fatal(err)
	}
	h.advance(5 * time.Second)
	if p := h.pastes("frontend"); len(p) != 0 {
		t.Fatalf("tr-1's reply was typed while tr-1 is paused: %q", p)
	}
	sendNoWait(h, "frontend", "backend", "two") // tr-2
	h.advance(3 * time.Second)
	if p := h.pastes("backend"); len(p) != 1 || !strings.Contains(p[0], "task t-2]") {
		t.Fatalf("tr-2 was held by tr-1's pause: %q", p)
	}
	if _, err := h.b.Pause("tr-9"); err == nil || !strings.Contains(err.Error(), "no trace tr-9") {
		t.Errorf("pause of an unknown trace: %v", err)
	}
	if all, traces := h.b.PauseState(); all || !slices.Equal(traces, []string{"tr-1"}) {
		t.Errorf("pause state = %v %v", all, traces)
	}
	if _, err := h.b.Resume("tr-1"); err != nil {
		t.Fatal(err)
	}
	h.stop("frontend", 0)
	h.advance(3 * time.Second)
	if p := h.pastes("frontend"); len(p) != 1 || !strings.Contains(p[0], "[a2a reply · from backend · task t-1]") {
		t.Fatalf("after resume tr-1: %q", p)
	}
}

func TestKill(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("frontend")
	h.up("backend")
	call := h.callAsync("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": "a big refactor"})
	call.waitStarted(t)
	h.advance(2 * time.Second)
	if st := h.state("backend"); st != state.Working {
		t.Fatalf("backend = %s", st)
	}
	killed, err := h.b.Kill("tr-1")
	if err != nil || !slices.Equal(killed, []string{"t-1"}) {
		t.Fatalf("kill = %v, %v", killed, err)
	}
	// The waiting call returns at once, cancelled.
	res := call.result(t)
	if res["status"] != wire.TaskCanceled || res["error"] != "killed by you (agentyard kill)" {
		t.Fatalf("waiting call = %v", res)
	}
	// backend keeps running; nothing is typed into it, and it can't start
	// the work again under a new trace while its turn lasts.
	if st := h.state("backend"); st != state.Working {
		t.Errorf("backend after kill = %s", st)
	}
	if _, err := h.call("backend", wire.MethodSendTask, map[string]any{"peer": "frontend", "message": "help", "wait": false}); err == nil || !strings.Contains(err.Error(), "the user stopped trace tr-1 (agentyard kill)") {
		t.Errorf("send after kill: %v", err)
	}
	if _, err := h.call("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "x"}); err == nil || !strings.Contains(err.Error(), "already canceled") {
		t.Errorf("reply after kill: %v", err)
	}
	h.stop("backend", 0)
	h.advance(5 * time.Second)
	if p := h.pastes("backend"); len(p) != 1 {
		t.Errorf("typed into backend after the kill: %q", p[1:])
	}
	if p := h.pastes("frontend"); len(p) != 0 {
		t.Errorf("typed into frontend after the kill: %q", p)
	}
	// Its turn is over: it may send again.
	sendNoWait(h, "backend", "frontend", "a new question")
	cancelled := eventsOf(log.all(), progress.OpTasks, progress.StepTaskCancelled)
	if len(cancelled) != 1 || !strings.Contains(cancelled[0].Msg, "t-1 from frontend: killed by you (agentyard kill); backend keeps running, and nothing more is typed for this task") {
		t.Errorf("events:\n%s", dump(cancelled))
	}
	t.Logf("kill event: %s", cancelled[0].Msg)
	// Kill everything: the new task goes too.
	if killed, err := h.b.Kill(""); err != nil || !slices.Equal(killed, []string{"t-2"}) {
		t.Errorf("kill all = %v, %v", killed, err)
	}
	if _, err := h.b.Kill("tr-7"); err == nil {
		t.Error("kill of an unknown trace")
	}
	es, _ := h.aud.Query(context.Background(), audit.Filter{Kind: "killed"})
	if len(es) != 2 {
		t.Errorf("killed audit = %+v", es)
	}
}

// --- D2: spawn never deletes a VM that isn't this home's ---

func TestRecreateGuard(t *testing.T) {
	cases := []struct {
		name string
		m    driver.Machine
		want string
	}{
		{"another home's label", driver.Machine{Labels: map[string]string{spec.LabelAgent: "backend", spec.LabelTemplate: "0ld", spec.LabelHome: "0ther0home00"}},
			"a VM named backend-agent belongs to another agentyard home (agentyard.home=0ther0home00): agentyard clean there, or rename this project in mesh.yaml"},
		{"another home's /state", driver.Machine{Labels: map[string]string{spec.LabelAgent: "backend", spec.LabelTemplate: "0ld"}, Mounts: []driver.Mount{{Host: "/Users/someone/.agentyard/state/backend", Guest: "/state"}}},
			"a VM named backend-agent belongs to another agentyard home (its /state is /Users/someone/.agentyard/state/backend)"},
		{"no agentyard labels", driver.Machine{},
			"a VM named backend-agent exists, and agentyard didn't make it (it has no agentyard labels): delete it yourself if it isn't needed (smolvm machine delete --name backend-agent), or rename this project in mesh.yaml"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var log eventLog
			h := newHarness(t, withEvents(&log))
			h.up("frontend")
			c.m.Name = "backend-agent"
			h.vm.Put(c.m)
			sendNoWait(h, "frontend", "backend", "do it")
			h.advance(5 * time.Second)
			if slices.Contains(h.vm.Calls(), "delete backend-agent") {
				t.Fatal("deleted a VM that isn't this home's")
			}
			l := h.live("backend")
			if l["state"] != "error" || !strings.Contains(l["start_error"].(string), c.want) {
				t.Fatalf("backend = %v", l)
			}
			// Deterministic: not retried by itself…
			n := len(h.vm.Calls())
			h.advance(10 * time.Minute)
			if len(h.vm.Calls()) != n {
				t.Errorf("retried: %v", h.vm.Calls()[n:])
			}
			q := eventsOf(log.all(), progress.OpTasks, progress.StepTaskQueued)
			if len(q) == 0 || !strings.Contains(q[0].Msg, "backend can't start: a VM named backend-agent") || strings.Contains(dump(q), "it starts it") {
				t.Errorf("the sender isn't told: %s", dump(q))
			}
			// …until that VM is gone.
			h.vm.Delete(context.Background(), "backend-agent")
			h.advance(20 * time.Second)
			if st := h.state("backend"); st != state.Working {
				t.Errorf("after the VM went: %s (%v)", st, h.vm.Calls()[n:])
			}
		})
	}
	t.Run("this home's legacy VM is recreated", func(t *testing.T) {
		h := newHarness(t)
		h.up("frontend")
		h.vm.Put(driver.Machine{Name: "backend-agent", Labels: map[string]string{spec.LabelAgent: "backend", spec.LabelTemplate: "0ld"},
			Mounts: []driver.Mount{{Host: filepath.Join(h.dir, "state", "backend"), Guest: "/state"}}})
		sendNoWait(h, "frontend", "backend", "do it")
		h.advance(2 * time.Second)
		if got := h.vm.Calls()[2:5]; !slices.Equal(got, []string{"delete backend-agent", "create backend-agent", "start backend-agent"}) {
			t.Errorf("calls = %v", got)
		}
		if got := h.hn.Renders(); got[len(got)-1] != "backend (created)" {
			t.Errorf("renders = %v", got)
		}
	})
	t.Run("this home's labelled VM is recreated", func(t *testing.T) {
		h := newHarness(t)
		h.up("frontend")
		h.vm.Put(driver.Machine{Name: "backend-agent", Labels: map[string]string{spec.LabelAgent: "backend", spec.LabelTemplate: "0ld", spec.LabelHome: spec.HomeID(h.dir)}})
		sendNoWait(h, "frontend", "backend", "do it")
		h.advance(2 * time.Second)
		if !slices.Contains(h.vm.Calls(), "delete backend-agent") || h.state("backend") != state.Working {
			t.Errorf("calls = %v, state %s", h.vm.Calls(), h.state("backend"))
		}
	})
}
