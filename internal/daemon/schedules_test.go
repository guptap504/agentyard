package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/schedule"
	"github.com/guptap504/agentyard/internal/wire"
)

// A scheduled task of y is kept and run by B, and made, changed, run and
// deleted from A, where it's listed with x's.
func testSchedulesOverTheLink(t *testing.T, ctx context.Context, a, b *Daemon) {
	evs, stop := a.SubscribeEvents([]string{"y@b"})
	defer stop()
	do := func(p control.SchedulesParams) control.SchedulesAnswer {
		t.Helper()
		r, err := a.Schedules(ctx, p)
		if err != nil {
			t.Fatalf("%+v: %v", p, err)
		}
		return r
	}
	daily := schedule.When{At: "03:00", Zone: "Asia/Tokyo"}
	r := do(control.SchedulesParams{Action: control.SchedulesSave, Schedule: &schedule.Schedule{Agent: "y@b", Message: "Look at the GPUs", When: daily}})
	if r.One == nil || r.One.Agent != "y@b" || !strings.HasSuffix(r.One.ID, "@b") || r.One.When.Zone != "Asia/Tokyo" {
		t.Fatalf("made %+v", r.One)
	}
	far := *r.One
	waitUntil(t, "A hears of it", 10*time.Second, func() bool {
		select {
		case e := <-evs:
			return e.Op == progress.OpSchedule
		default:
			return false
		}
	})
	do(control.SchedulesParams{Action: control.SchedulesSave, Schedule: &schedule.Schedule{Agent: "x", Message: "Look here", When: schedule.When{Every: 60}}})
	list := func(d *Daemon) string {
		t.Helper()
		l, err := d.Schedules(ctx, control.SchedulesParams{Action: control.SchedulesList})
		if err != nil || len(l.Missing) > 0 {
			t.Fatalf("%v, missing %v", err, l.Missing)
		}
		var out []string
		for _, x := range l.Schedules {
			out = append(out, x.Agent+": "+x.Message)
		}
		return strings.Join(out, "; ")
	}
	if got := list(a); !strings.Contains(got, "x: Look here") || !strings.Contains(got, "y@b: Look at the GPUs") {
		t.Errorf("on A: %s", got)
	}
	if got := list(b); got != "y: Look at the GPUs" {
		t.Errorf("B, which keeps it, has %s", got)
	}

	far.Message = "Look at the GPUs again"
	do(control.SchedulesParams{Action: control.SchedulesSave, Schedule: &far})
	if x := do(control.SchedulesParams{Action: control.SchedulesPause, ID: far.ID}).One; x == nil || !x.Paused {
		t.Errorf("paused %+v", x)
	}
	if x := do(control.SchedulesParams{Action: control.SchedulesResume, ID: far.ID}).One; x == nil || x.Paused {
		t.Errorf("resumed %+v", x)
	}
	task := do(control.SchedulesParams{Action: control.SchedulesRun, ID: far.ID}).Task
	if !strings.HasPrefix(task, "t-") || !strings.HasSuffix(task, "@b") {
		t.Errorf("ran as %q", task)
	}
	if raw, err := b.Broker.Call(ctx, "y", wire.MethodCheckInbox, nil, nil); err != nil {
		t.Error(err)
	} else if got, _ := json.Marshal(raw); !strings.Contains(string(got), "Look at the GPUs again") {
		t.Errorf("y's inbox: %s", got)
	}

	// It can't move to another machine, nor be one of a machine beyond.
	moved := far
	moved.Agent = "x"
	for _, p := range []control.SchedulesParams{{Action: control.SchedulesSave, Schedule: &moved}, {Action: control.SchedulesRun, ID: "s-1@nowhere"}, {Action: control.SchedulesDelete, ID: "s-1@b@b"},
		{Action: control.SchedulesSave, Schedule: &schedule.Schedule{Agent: "nobody@b", Message: "m", When: daily}}, {Action: "boil"}, {Action: control.SchedulesSave}} {
		if r, err := a.Schedules(ctx, p); err == nil {
			t.Errorf("%+v gave %+v", p, r)
		}
	}
	do(control.SchedulesParams{Action: control.SchedulesDelete, ID: far.ID})
	if got := list(a); got != "x: Look here" {
		t.Errorf("after deleting y's: %s", got)
	}
}
