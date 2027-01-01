package broker

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// teamMesh has backend with a subagent of n instances, and its settings.
func teamMesh(n int, settings string) string {
	return fmt.Sprintf(`
version: 1
projects:
  frontend: { path: $ROOT/frontend }
  backend:
    path: $ROOT/backend
    %s
    subagents: { report: { description: Writes reports, instances: %d }, other: {} }
peers:
  frontend: [backend]
`, settings, n)
}

func (h *harness) cards(agent string) (out []string) {
	h.t.Helper()
	live, err := h.b.Live(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	for _, c := range registry.Build(h.b.allSpecs(), live, "") {
		if c.Parent != agent {
			continue
		}
		s := c.Name + " " + string(c.State)
		if c.InstanceOf != "" {
			s += " of " + c.InstanceOf
		}
		if c.Instances > 0 {
			s += fmt.Sprintf(" %d/%d", c.InstancesWorking, c.Instances)
		}
		out = append(out, s)
	}
	return out
}

func (h *harness) wantCards(want ...string) {
	h.t.Helper()
	if got := h.cards("backend"); !slices.Equal(got, want) {
		h.t.Fatalf("%q, want %q", got, want)
	}
}

func (h *harness) send3(from string) []string {
	h.t.Helper()
	var ids []string
	for i := range 3 {
		ids = append(ids, sendNoWait(h, from, "backend/report", fmt.Sprintf("report %d", i+1)))
		h.advance(time.Second)
	}
	h.advance(3 * time.Second)
	return ids
}

// A subagent with two instances is on two tasks at once, each in its own
// conversation, and the third waits for one of them, which begins anew.
func TestInstances(t *testing.T) {
	var log eventLog
	h := newHarness(t, withMesh(teamMesh(2, "")), withEvents(&log))
	h.up("backend")
	h.wantCards("other stopped", "report stopped 0/2")
	ids := h.send3("backend")
	h.wantCards("other stopped", "report working 2/2", "report#2 working of backend/report")
	for i, addr := range []string{"backend/report", "backend/report#2"} {
		if got := h.claude(addr).prompts; len(got) != 1 || !strings.Contains(got[0], fmt.Sprintf("report %d", i+1)) {
			t.Errorf("%s has %q", addr, got)
		}
	}
	if got := fmt.Sprint(h.mustCall("backend", wire.MethodGetTask, wire.TaskIDParams{TaskID: ids[2]})); !strings.Contains(got, "its 2 instances are at work: it starts when one of them is done") {
		t.Errorf("the third says %v", got)
	}

	// The sender hears of the subagent, never of which of its instances.
	h.mustCall("backend/report#2", wire.MethodReply, map[string]any{"task_id": ids[1], "summary": "second done"})
	h.advance(2 * time.Second)
	if got := h.pastes("backend"); len(got) != 1 || !strings.Contains(got[0], "[a2a reply · from backend/report · task "+ids[1]+"] second done") || strings.Contains(got[0], "#2") {
		t.Errorf("the reply: %q", got)
	}
	was := h.claude("backend/report#2").block
	h.stop("backend/report#2", 0)
	h.advance(6 * time.Second)
	h.wantCards("other stopped", "report working 2/2", "report#2 working of backend/report")
	c := h.claude("backend/report#2")
	if c.block == was || c.block == "" {
		t.Errorf("the third has the second's conversation: window %s", c.block)
	}
	if ls := h.rex.Launches(); slices.Contains(ls[len(ls)-1].Argv, "--continue") {
		t.Errorf("it continues: %q", ls[len(ls)-1].Argv)
	}
	if h.vmCalls("stop") != 0 {
		t.Error("its VM was stopped")
	}
	if n := len(slices.DeleteFunc(eventsOf(log.all(), progress.OpTasks, progress.StepTaskQueued), func(e progress.Event) bool { return e.Detail["reason"] != "instances" })); n != 1 {
		t.Errorf("the senders hear of it %d times", n)
	}

	// All done, they stop as any subagent that has nothing to do.
	for addr, id := range map[string]string{"backend/report": ids[0], "backend/report#2": ids[2]} {
		h.mustCall(addr, wire.MethodReply, map[string]any{"task_id": id, "summary": "done"})
		h.stop(addr, 0)
	}
	h.advance(time.Second)
	h.wantCards("other stopped", "report idle 0/2", "report#2 idle of backend/report")
	h.advance(6 * time.Minute)
	h.wantCards("other stopped", "report stopped 0/2")
}

// Peers see one agent, whoever they are, and one that writes to an instance
// writes to the subagent.
func TestInstancesAreOnePeer(t *testing.T) {
	h := newHarness(t, withMesh(teamMesh(3, "")))
	h.up("frontend")
	h.send3("frontend")
	for _, who := range []string{"frontend", "backend", "backend/report#2", "backend/other"} {
		got := fmt.Sprint(h.b.listPeers(who))
		if strings.Contains(got, "#") || strings.Contains(got, "backend/report ") == strings.HasPrefix(who, "backend/report") {
			t.Errorf("%s sees %s", who, got)
		}
	}
	for _, c := range h.b.listPeers("frontend") {
		if c.Address == "backend/report" && (c.Instances != 3 || c.InstancesWorking != 3) {
			t.Errorf("%+v", c)
		}
	}
	if _, err := h.call("backend/report#2", wire.MethodSendTask, map[string]any{"peer": "backend/report", "message": "x", "wait": false}); err == nil {
		t.Error("it sent itself a task")
	}
	id := sendNoWait(h, "frontend", "backend/report#3", "more")
	if v := h.taskView(id); v.To != "backend/report" || v.Instance != 0 {
		t.Errorf("%+v", v)
	}
	_, peers, _ := strings.Cut(h.briefOf("backend/report#3"), "Peers: ")
	if !strings.Contains(peers, "backend/other") || strings.Contains(peers, "backend/report") {
		t.Errorf("its peers: %s", peers)
	}
	if b := h.briefOf("backend"); !strings.Contains(b, "`backend/report`: Writes reports (works on 3 tasks at once, each in a new conversation") || strings.Contains(b, "report#") {
		t.Errorf("its agent's brief: %s", b)
	}
}

// Stopping the subagent stops all its instances and what waits with them;
// stopping one of them only that one, and what waits goes to the others.
func TestStopInstances(t *testing.T) {
	h := newHarness(t, withMesh(teamMesh(2, "")))
	h.up("frontend")
	ids := h.send3("frontend")
	if err := h.b.Stop("backend/report#1"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	if a, c := h.taskView(ids[0]), h.taskView(ids[2]); a.Status != wire.TaskFailed || c.Status == wire.TaskFailed {
		t.Fatalf("%s %s", a.Status, c.Status)
	}
	h.advance(3 * time.Second)
	if c := h.taskView(ids[2]); c.Status != wire.TaskWorking {
		t.Fatalf("the one that waited is %s", c.Status)
	}
	more := sendNoWait(h, "frontend", "backend/report", "one more")
	h.advance(2 * time.Second)
	if err := h.b.Stop("backend/report"); err != nil {
		t.Fatal(err)
	}
	h.advance(5 * time.Second)
	h.wantCards("other stopped", "report stopped 0/2")
	for _, id := range []string{ids[1], ids[2], more} {
		if v := h.taskView(id); v.Status != wire.TaskFailed {
			t.Errorf("%s is %s", id, v.Status)
		}
	}
}

// What they work on, and what waits, outlives the daemon.
func TestInstancesOverARestart(t *testing.T) {
	h := newHarness(t, withMesh(teamMesh(2, "")), withStore())
	h.up("frontend")
	ids := h.send3("frontend")
	h.restartBroker()
	h.advance(5 * time.Second)
	if v := h.taskView(ids[1]); v.Status != wire.TaskWorking || v.Instance != 2 {
		t.Fatalf("%+v", v)
	}
	if v := h.taskView(ids[2]); v.Status != wire.TaskSubmitted {
		t.Fatalf("%+v", v)
	}
	h.mustCall("backend/report#2", wire.MethodReply, map[string]any{"task_id": ids[1], "summary": "done"})
	h.stop("backend/report#2", 0)
	h.advance(6 * time.Second)
	if v := h.taskView(ids[2]); v.Status != wire.TaskWorking || v.Instance != 2 {
		t.Errorf("%+v", v)
	}
}

// Fewer: what an instance has it ends, and what waits goes to the others.
// More: what waits starts.
func TestInstancesChange(t *testing.T) {
	h := newHarness(t, withMesh(teamMesh(1, "")))
	h.up("frontend")
	ids := h.send3("frontend")
	h.wantCards("other stopped", "report working")
	h.b.SetMesh(parseMesh(t, h.root, teamMesh(3, "")))
	h.advance(5 * time.Second)
	h.wantCards("other stopped", "report working 3/3", "report#2 working of backend/report", "report#3 working of backend/report")
	h.b.SetMesh(parseMesh(t, h.root, teamMesh(1, "")))
	h.advance(5 * time.Second)
	if v := h.taskView(ids[2]); v.Status != wire.TaskWorking {
		t.Fatalf("%+v", v)
	}
	h.mustCall("backend/report#3", wire.MethodReply, map[string]any{"task_id": ids[2], "summary": "done"})
	h.stop("backend/report#3", 0)
	h.advance(6 * time.Minute)
	if h.b.agents["backend/report#3"] != nil {
		t.Errorf("it's still there: %s", h.state("backend/report#3"))
	}
	if h.b.agents["backend/report#2"] == nil {
		t.Error("one at work went")
	}
}

// One you're at isn't taken for the next task while another will do.
func TestInstanceYouAreAt(t *testing.T) {
	h := newHarness(t, withMesh(teamMesh(2, "subagent_idle_timeout: off")))
	h.up("frontend")
	h.up("backend/report")
	h.human("backend/report", "hello")
	h.stop("backend/report", 0)
	a := h.claude("backend/report")
	h.rex.AttachTerminal(a.session, a.block)
	h.advance(5 * time.Second)
	id := sendNoWait(h, "frontend", "backend/report", "work")
	h.advance(4 * time.Second)
	if v := h.taskView(id); v.Instance != 2 || v.Status != wire.TaskWorking {
		t.Fatalf("%+v", v)
	}
	// The other is at work: it waits until you're away, or you send it now.
	id = sendNoWait(h, "frontend", "backend/report", "more")
	h.advance(10 * time.Second)
	if v := h.taskView(id); v.Status != wire.TaskSubmitted {
		t.Fatalf("%+v", v)
	}
	h.rex.AttachTerminal(a.session)
	h.advance(5 * time.Minute)
	if v := h.taskView(id); v.Status != wire.TaskWorking || v.Instance != 0 {
		t.Errorf("%+v", v)
	}
}

// Send now types into one that's at work when all are.
func TestInstancesSendNow(t *testing.T) {
	h := newHarness(t, withMesh(teamMesh(2, "")))
	h.up("frontend")
	ids := h.send3("frontend")
	if _, err := h.b.SendNow(ids[2]); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	if got := h.pastes("backend/report"); len(got) != 1 || !strings.Contains(got[0], "report 3") {
		t.Errorf("%q", got)
	}
}

// The limits count each instance.
func TestInstancesAndRoom(t *testing.T) {
	h := newHarness(t, withMesh(teamMesh(3, "max_running_subagents: 2")))
	h.up("frontend")
	ids := h.send3("frontend")
	h.wantCards("other stopped", "report working 2/3", "report#2 working of backend/report")
	h.mustCall("backend/report", wire.MethodReply, map[string]any{"task_id": ids[0], "summary": "done"})
	h.stop("backend/report", 0)
	h.advance(5 * time.Second)
	h.wantCards("other stopped", "report working 2/3", "report#2 working of backend/report")
	if v := h.taskView(ids[2]); v.Status != wire.TaskWorking {
		t.Errorf("%+v", v)
	}
}

// An agent whose turn is over while its subagents work for it waits for them,
// and isn't idle; a message still goes in as if it were.
func TestWaitsForSubagents(t *testing.T) {
	h := newHarness(t, withMesh(teamMesh(3, "")))
	h.up("backend")
	h.human("backend", "three reports")
	ids := h.send3("backend")
	live := func() registry.Live {
		l, _ := h.b.Live(t.Context())
		return l["backend"]
	}
	if l := live(); l.State != state.Working || l.Awaits != 0 {
		t.Fatalf("in its turn: %+v", l)
	}
	h.stop("backend", 0)
	h.advance(3 * time.Second)
	if l := live(); l.State != state.Waiting || l.StateReason != state.ReasonSubagents || l.Awaits != 3 {
		t.Fatalf("%+v", l)
	}
	h.mustCall("backend/report#3", wire.MethodReply, map[string]any{"task_id": ids[2], "summary": "done"})
	h.advance(3 * time.Second)
	if l := live(); l.State != state.Working { // the reply went in
		t.Fatalf("%+v", l)
	}
	h.stop("backend", 0)
	h.advance(3 * time.Second)
	if l := live(); l.State != state.Waiting || l.Awaits != 2 {
		t.Errorf("%+v", l)
	}
	// More messages to one that's at work already are no more subagents.
	h.stop("backend", 0)
	h.advance(3 * time.Second)
	sendNoWait(h, "backend", "backend/report", "and this")
	sendNoWait(h, "backend", "backend/other", "one")
	sendNoWait(h, "backend", "backend/other", "two")
	h.advance(3 * time.Second)
	if l := live(); l.State != state.Waiting || l.Awaits != 3 {
		t.Errorf("with more messages: %+v", l)
	}
	// What another agent is on for it isn't its subagents'.
	h.up("frontend")
	sendNoWait(h, "frontend", "backend", "x")
	h.advance(3 * time.Second)
	if l := live(); l.State != state.Working {
		t.Errorf("%+v", l)
	}
}
