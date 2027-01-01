package scheduled_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/schedule"
)

func open(t *testing.T, opts ...uitest.Options) *uitest.Rig {
	t.Helper()
	r := uitest.New(t, opts...)
	r.Show(app.Scheduled)
	r.Settle()
	return r
}

// asked is the last of the daemon's calls that begins with what.
func asked(r *uitest.Rig, what string) string {
	out := ""
	for _, c := range r.Daemon.Calls() {
		if strings.HasPrefix(c, what) {
			out = c
		}
	}
	return out
}

// pick chooses in a drop-down.
func pick(r *uitest.Rig, label, option string) {
	r.T.Helper()
	r.Click(label)
	for _, x := range r.AccessAll() { // the list's, not an agent of that name in the sidebar
		if x.Name == option && x.Role == ui.RoleListItem {
			r.ClickAt(x.Bounds.Center())
			r.Settle()
			return
		}
	}
	var all []string
	for _, x := range r.AccessAll() {
		all = append(all, fmt.Sprint(x.Role, " ", x.Name))
	}
	r.T.Fatalf("no %q in %q: %v", option, label, strings.Join(all, " | "))
}

func TestList(t *testing.T) {
	r := open(t)
	r.Has("Nightly tests", "Every weekday at 02:00", "Watch the disks", "infra@devbox", "Every hour", "Under way", "Broken links", "Paused", "it failed 3 times in a row", "Done")
	r.Shots("scheduled")
	r.Click("Run Nightly tests now")
	r.Settle()
	if c := asked(r, "Schedule run"); !strings.Contains(c, "s-1") {
		t.Errorf("%q", r.Daemon.Calls())
	}
	r.Click("Resume Broken links")
	r.Settle()
	r.Hasnt("it failed 3 times in a row")

	// What's wrong with one is on Home, and what's next.
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Schedules[2].Paused, m.Schedules[2].Why = true, "it failed 3 times in a row"
	})
	r.App.View.Set(app.View{Kind: app.Messages})
	r.Settle()
	r.Show(app.Scheduled)
	r.Settle()
	r.Show(app.Home)
	r.Settle()
	r.Has("“Broken links” of docs is paused", "Next up", "Watch the disks")
	r.Shots("scheduled-home")
}

func TestEmptyAndMissing(t *testing.T) {
	r := open(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Schedules, m.NoSchedules = nil, map[string]string{"devbox": "it isn't connected. Its tasks run all the same"}
		})
	}})
	r.Has("Nothing is scheduled", "Those of devbox aren't here: it isn't connected. Its tasks run all the same.")
	r.Shots("scheduled-empty")
}

func TestListFails(t *testing.T) {
	r := open(t, uitest.Options{Before: func(r *uitest.Rig) { r.Daemon.Fail("Schedules", errors.New("no such file")) }})
	r.Has("The scheduled tasks couldn't be read: no such file")
	r.Hasnt("Nothing is scheduled")
}

// A new one, in a subagent of its own unless the user says no.
func TestNew(t *testing.T) {
	r := open(t)
	r.Click("Schedule a task…")
	r.Settle()
	r.Has("In a subagent of its own")
	r.Shots("scheduled-new")
	r.Fill("What to do", "Look through the new issues.")
	r.Fill("Name", "New issues!")
	pick(r, "Who does it", "web")
	r.Click("Some days")
	r.Settle()
	r.Click("Tue")
	r.Fill("Time", "25:00")
	r.Settle()
	r.Has("isn't a time of day")
	if !r.Off("Schedule it") {
		t.Error("it can be made with no such time")
	}
	r.Fill("Time", "8:30")
	r.Settle()
	r.Has("Every Monday, Wednesday, Thursday and Friday at 08:30")
	r.Shots("scheduled-days")
	// The subagent is made, and the rest fails: a second try makes no other.
	r.Daemon.Fail("Schedule save", errors.New("the disk is full"))
	r.Click("Schedule it")
	r.Settle()
	r.Has("the disk is full")
	r.Daemon.Fail("Schedule save", nil)
	r.Click("Schedule it")
	r.Settle()
	subs := 0
	for _, c := range r.Daemon.Calls() {
		if strings.HasPrefix(c, "SaveSubagent") {
			subs++
		}
	}
	if c := asked(r, "Schedule save"); subs != 1 || !strings.Contains(c, "web/new-issues ") || !strings.Contains(c, "Look through the new issues.") {
		t.Errorf("%d subagents, %q\n%q", subs, c, r.Daemon.Calls())
	}
	r.Has("New issues!")
}

func TestMonthlyAndOften(t *testing.T) {
	r := open(t)
	for _, c := range []struct {
		how  string
		fill func()
		want string
	}{
		{"Monthly", func() { r.Fill("Day of the month", "31") }, "on day 31 of every month at 09:00"},
		{"Every few hours", func() { pick(r, "Every", "6 hours") }, "every 6 hours"},
		{"Every day", func() {}, "every day at 09:00"},
	} {
		r.Click("Schedule a task…")
		r.Settle()
		r.Fill("What to do", "Do it.")
		pick(r, "Who does it", "web")
		r.Click("In a subagent of its own")
		r.Click(c.how)
		r.Settle()
		c.fill()
		r.Settle()
		r.Click("Schedule it")
		r.Settle()
		if got := asked(r, "Schedule save"); !strings.Contains(got, "web "+c.want+": Do it.") {
			t.Errorf("%s: %q", c.how, got)
		}
	}
}

func TestChange(t *testing.T) {
	r := open(t)
	r.Click("Change Nightly tests")
	r.Settle()
	r.Has("Last runs", "web was stopped", "Save")
	r.Hasnt("In a subagent of its own")
	r.Shots("scheduled-change")
	r.Fill("What to do", "Run the quick tests.")
	r.Click("Save")
	r.Settle()
	if c := asked(r, "Schedule save"); !strings.Contains(c, "s-1 web every weekday at 02:00: Run the quick tests.") {
		t.Errorf("%q", c)
	}
	// One that's changed isn't lost by Escape.
	r.Sys.Answer = func(q native.Question) int { return q.Cancel }
	r.Click("Change Nightly tests")
	r.Settle()
	r.Fill("What to do", "Something else.")
	r.Key(0, ui.KeyEscape)
	r.Settle()
	if q := r.Sys.Asked(); len(q) != 1 || q[0].Message != "Discard what you changed?" || !r.HasText("Last runs") {
		t.Errorf("asked %v; %s", q, strings.Join(r.Texts(), " | "))
	}
}

func TestDeleteAndPause(t *testing.T) {
	r := open(t)
	menu := func(item string) {
		t.Helper()
		r.Click("More for Nightly tests")
		r.Settle()
		if err := r.ChooseMenuItem(item); err != nil {
			t.Fatal(err, r.MenuPaths())
		}
		r.Settle()
	}
	menu("Pause")
	if c := asked(r, "Schedule pause"); !strings.Contains(c, "s-1") {
		t.Errorf("%q", c)
	}
	r.Sys.Answer = func(native.Question) int { return 0 }
	menu("Delete…")
	if q := r.Sys.Asked(); len(q) != 1 || q[0].Message != "Delete “Nightly tests”?" {
		t.Errorf("asked %v", q)
	}
	r.Until("it goes", func() bool { return !r.HasText("Nightly tests") })
}

// A message being written becomes one.
func TestRepeatAMessage(t *testing.T) {
	r := uitest.New(t)
	r.Show(app.Messages)
	r.Settle()
	r.Fill("New message", "Water the plants.")
	r.Click("Repeat…")
	r.Settle()
	r.Has("Schedule a task", "Water the plants.")
}

// The words for a time to come hold at the edges, whatever the day.
func TestHostileOnes(t *testing.T) {
	long := strings.Repeat("very long name ", 40)
	r := open(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Schedules = nil
			for i := range 120 {
				m.Schedules = append(m.Schedules, schedule.Schedule{ID: "s-" + string(rune('a'+i%26)) + strings.Repeat("x", i), Agent: "gone/" + long, Name: long, Message: "\x1b[31m\u202e" + long,
					When: schedule.When{Every: 5}, Next: time.Now().Add(time.Duration(i-3) * time.Hour), Runs: []schedule.Run{{How: "no such word", Note: "\x00"}}})
			}
		})
	}})
	r.HasText(kit.Plural(1, "x"))
	r.Shots("scheduled-hostile")
	r.Show(app.Home)
	r.Settle()
}
