package broker

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/schedule"
	"github.com/guptap504/agentyard/internal/wire"
)

func (h *harness) schedule(agent, msg string, w schedule.When) string {
	h.t.Helper()
	x, err := h.b.SaveSchedule(schedule.Schedule{Agent: agent, Message: msg, When: w})
	if err != nil {
		h.t.Fatal(err)
	}
	return x.ID
}

func (h *harness) scheduled(id string) schedule.Schedule {
	h.t.Helper()
	x, err := h.b.Schedules().Get(id)
	if err != nil {
		h.t.Fatal(err)
	}
	return x
}

// how is how its runs went, the newest first.
func how(x schedule.Schedule) string {
	var out []string
	for _, r := range x.Runs {
		out = append(out, r.How)
	}
	return strings.Join(out, " ")
}

// Each run is a task from the user to the same conversation; one is skipped
// while the last is under way.
func TestScheduleRuns(t *testing.T) {
	h := newHarness(t, withStore(), withMesh(subMesh))
	id := h.schedule("backend/review", "Look at the open changes.", schedule.When{Every: 30})
	h.advance(29 * time.Minute)
	if x := h.scheduled(id); len(x.Runs) != 0 {
		t.Fatalf("it ran early: %+v", x.Runs)
	}
	h.advance(time.Minute + 5*time.Second)
	c := h.claude("backend/review")
	if len(c.prompts) != 1 || !strings.Contains(c.prompts[0], "Look at the open changes.") || !strings.Contains(c.prompts[0], "every 30 minutes") || !strings.Contains(c.prompts[0], UserSender) {
		t.Fatalf("told %q", c.prompts)
	}
	first := h.scheduled(id)
	if how(first) != "running" {
		t.Fatalf("%+v", first)
	}
	if _, err := h.b.RunSchedule(id); err == nil {
		t.Error("it ran twice at once")
	}
	h.advance(61 * time.Minute)
	if x := h.scheduled(id); how(x) != "skipped running" || len(c.prompts) != 1 {
		t.Errorf("%q, told %d times", how(x), len(c.prompts))
	}
	h.replied("backend/review", first.Runs[0].Task)
	h.stop("backend/review", 0)
	h.advance(2 * time.Second)
	if x := h.scheduled(id); how(x) != "skipped done" {
		t.Errorf("%q", how(x))
	}
	h.advance(30 * time.Minute)
	x := h.scheduled(id)
	if how(x) != "running skipped done" {
		t.Errorf("%q", how(x))
	}
	if v := h.taskView(x.Runs[0].Task); v.From != UserSender || v.To != "backend/review" {
		t.Errorf("%+v", v)
	}
}

// What was due while nothing ran is sent once, whatever the number of times.
func TestScheduleMissed(t *testing.T) {
	h := newHarness(t, withStore(), withMesh(subMesh))
	id := h.schedule("backend", "Do it.", schedule.When{At: "09:00", Zone: "UTC"})
	paused := h.schedule("infra", "Not this.", schedule.When{Every: 5})
	if _, err := h.b.PauseSchedule(paused, true); err != nil {
		t.Fatal(err)
	}
	// Three days off: the clock alone goes on.
	h.b.Close()
	h.clk.Advance(72 * time.Hour)
	h.restartBroker()
	h.advance(5 * time.Second)
	x := h.scheduled(id)
	if how(x) != "running" {
		t.Fatalf("%q", how(x))
	}
	if d := x.Next.Sub(h.clk.Now()); d <= 0 || d > 24*time.Hour {
		t.Errorf("next in %s", d)
	}
	if x := h.scheduled(paused); len(x.Runs) != 0 {
		t.Errorf("a paused one ran: %+v", x.Runs)
	}
	// The run is still known to the next daemon.
	h.restartBroker()
	h.advance(5 * time.Second)
	h.replied("backend", x.Runs[0].Task)
	h.advance(2 * time.Second)
	if x := h.scheduled(id); how(x) != "done" {
		t.Errorf("%q", how(x))
	}
}

func TestScheduleGivesUp(t *testing.T) {
	h := newHarness(t, withStore(), withMesh(subMesh))
	id := h.schedule("backend", "Do it.", schedule.When{Every: 10})
	fail := func() {
		h.advance(10*time.Minute + time.Second)
		x := h.scheduled(id)
		r := x.Open()
		if r == nil {
			t.Fatalf("nothing runs: %+v", x)
		}
		h.b.mu.Lock()
		h.b.failTask(h.b.tasks[r.Task], "it broke")
		h.b.mu.Unlock()
		h.advance(2 * time.Second)
	}
	fail()
	fail()
	if x := h.scheduled(id); x.Paused || x.Failed != 2 || x.Runs[0].Note != "it broke" {
		t.Fatalf("%+v", x)
	}
	fail()
	x := h.scheduled(id)
	if !x.Paused || !strings.Contains(x.Why, "3 times") {
		t.Fatalf("%+v", x)
	}
	h.advance(time.Hour)
	if n := len(h.scheduled(id).Runs); n != 3 {
		t.Errorf("it went on: %d runs", n)
	}
	if x, err := h.b.PauseSchedule(id, false); err != nil || x.Failed != 0 || x.Why != "" {
		t.Errorf("%+v, %v", x, err)
	}
	// Cancelled by the user isn't a failure.
	h.advance(10*time.Minute + time.Second)
	last := h.scheduled(id)
	if _, err := h.b.cancelTask(UserSender, last.Open().Task); err != nil {
		t.Fatal(err)
	}
	h.advance(2 * time.Second)
	if x := h.scheduled(id); x.Failed != 0 || x.Runs[0].How != schedule.Ended {
		t.Errorf("%+v", x)
	}
}

func TestScheduleForNobody(t *testing.T) {
	h := newHarness(t, withStore(), withMesh(subMesh))
	for _, agent := range []string{"", "nobody", "backend/none", "backend@box", "backend/review#2", "../x"} {
		if x, err := h.b.SaveSchedule(schedule.Schedule{Agent: agent, Message: "x", When: schedule.When{Every: 5}}); err == nil {
			t.Errorf("%q has one: %+v", agent, x)
		}
	}
	// One that's gone by then: it's told, and paused in the end.
	if err := os.WriteFile(filepath.Join(h.dir, schedule.File), []byte(`{"last":4,"schedules":[{"id":"s-4","agent":"gone","name":"x","message":"x","when":{"every_minutes":5},"next":"2020-01-01T00:00:00Z"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.restartBroker()
	h.advance(20 * time.Minute)
	if x := h.scheduled("s-4"); !x.Paused || how(x) != "failed failed failed" || !strings.Contains(x.Runs[0].Note, "gone") {
		t.Errorf("%+v", x)
	}
}

// An agent may ask for one, for itself and its subagents; the user approves.
func TestAgentSchedules(t *testing.T) {
	h := newHarness(t, withStore(), withMesh(subMesh))
	h.up("backend")
	h.up("frontend")
	h.up("backend/review")
	ask := wire.ScheduleParams{Agent: "backend/review", Name: "Reviews", Message: "Look at the open changes.", At: "09:00", Days: []string{"monday", "Fri"}, Zone: "UTC", Reason: "the user asked"}
	held := h.mustCall("backend", wire.MethodSchedule, ask)
	if all, _ := h.b.Schedules().List(); len(all) != 0 || held["status"] != wire.TaskAwaitingApproval {
		t.Fatalf("not held: %v, %+v", held, all)
	}
	id := held["task_id"].(string)
	if v, _ := h.b.TaskDetail(id); !strings.Contains(v.Message, "every Monday and Friday at 09:00") || !strings.Contains(v.Message, "Look at the open changes.") || !strings.Contains(v.Message, "backend/review") {
		t.Errorf("the user is asked: %s", v.Message)
	}
	h.approveAndWait(id)
	all, _ := h.b.Schedules().List()
	if len(all) != 1 || all[0].By != "backend" || all[0].Agent != "backend/review" {
		t.Fatalf("%+v", all)
	}

	for name, c := range map[string]struct {
		who, method string
		p           any
	}{
		"another agent's":   {"frontend", wire.MethodSchedule, wire.ScheduleParams{Agent: "backend", Name: "x", Message: "x", Every: 5}},
		"a subagent's":      {"backend/review", wire.MethodSchedule, wire.ScheduleParams{Name: "x", Message: "x", Every: 5}},
		"too often":         {"backend", wire.MethodSchedule, wire.ScheduleParams{Name: "x", Message: "x", Every: 1}},
		"no time":           {"backend", wire.MethodSchedule, wire.ScheduleParams{Name: "x", Message: "x"}},
		"no such day":       {"backend", wire.MethodSchedule, wire.ScheduleParams{Name: "x", Message: "x", At: "09:00", Days: []string{"someday"}}},
		"deletes another's": {"frontend", wire.MethodUnschedule, wire.UnscheduleParams{ID: all[0].ID}},
	} {
		if raw, err := h.call(c.who, c.method, c.p); err == nil {
			t.Errorf("%s: %s", name, raw)
		}
	}
	if raw, err := h.call("frontend", wire.MethodSchedules, struct{}{}); err != nil || string(raw) != "[]" {
		t.Errorf("another agent sees %s, %v", raw, err)
	}
	var mine []wire.Scheduled
	raw, err := h.call("backend", wire.MethodSchedules, struct{}{})
	if err != nil || json.Unmarshal(raw, &mine) != nil || len(mine) != 1 || mine[0].Next == "" {
		t.Errorf("%s, %v", raw, err)
	}

	// Its own it deletes at once; the user's only if they agree.
	users := h.schedule("backend", "The user's.", schedule.When{Every: 60})
	h.mustCall("backend", wire.MethodUnschedule, wire.UnscheduleParams{ID: all[0].ID, Reason: "done"})
	held = h.mustCall("backend", wire.MethodUnschedule, wire.UnscheduleParams{ID: users, Reason: "done"})
	if all, _ = h.b.Schedules().List(); len(all) != 1 || all[0].ID != users || held["status"] != wire.TaskAwaitingApproval {
		t.Errorf("%+v, %v", all, held)
	}
}
