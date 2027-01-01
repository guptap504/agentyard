package wire

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/schedule"
)

// The tools for scheduled tasks: what an agent is given again and again. An
// agent may have them for itself and its subagents, an orchestrator for its
// projects too. A new one waits for the user's approval.
const (
	MethodSchedule   = "agentyard_schedule"
	MethodSchedules  = "agentyard_schedules"
	MethodUnschedule = "agentyard_unschedule"
)

// ScheduleParams is agentyard_schedule.
type ScheduleParams struct {
	Agent    string   `json:"agent,omitempty"`
	Name     string   `json:"name"`
	Message  string   `json:"message"`
	At       string   `json:"at,omitempty"`
	Days     []string `json:"days,omitempty"`
	MonthDay int      `json:"month_day,omitempty"`
	Every    int      `json:"every_minutes,omitempty"`
	Zone     string   `json:"zone,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

// Schedule is what it asks for.
func (p ScheduleParams) Schedule() (schedule.Schedule, error) {
	x := schedule.Schedule{Agent: p.Agent, Name: p.Name, Message: p.Message, When: schedule.When{Every: p.Every, At: p.At, MonthDay: p.MonthDay, Zone: p.Zone}}
	for _, name := range p.Days {
		d, ok := weekday(name)
		if !ok {
			return x, fmt.Errorf("%q isn't a day of the week: write monday, tuesday and so on", name)
		}
		x.When.Days = append(x.When.Days, d)
	}
	return x, nil
}

func weekday(name string) (time.Weekday, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for d := time.Sunday; d <= time.Saturday; d++ {
		if full := strings.ToLower(d.String()); name == full || name == full[:3] {
			return d, true
		}
	}
	return 0, false
}

// UnscheduleParams is agentyard_unschedule.
type UnscheduleParams struct {
	ID     string `json:"id"`
	Reason string `json:"reason,omitempty"`
}

// Scheduled is one in agentyard_schedules's list.
type Scheduled struct {
	ID      string   `json:"id"`
	Agent   string   `json:"agent"`
	Name    string   `json:"name"`
	Message string   `json:"message"`
	When    string   `json:"when"`
	By      string   `json:"by"` // who asked for it
	Next    string   `json:"next,omitempty"`
	Paused  bool     `json:"paused,omitempty"`
	Why     string   `json:"why,omitempty"`  // it's paused, when it wasn't the user
	Runs    []string `json:"runs,omitempty"` // the newest first
}

// ScheduledOf is x as the tools give it.
func ScheduledOf(x schedule.Schedule) Scheduled {
	out := Scheduled{ID: x.ID, Agent: x.Agent, Name: x.Name, Message: x.Message, When: x.When.String(), By: cmp.Or(x.By, "the user"), Paused: x.Paused, Why: x.Why}
	if !x.Paused {
		out.Next = x.Next.Format(time.RFC3339)
	}
	for _, r := range x.Runs {
		out.Runs = append(out.Runs, strings.TrimSpace(r.At.Format(time.RFC3339)+" "+r.How+" "+r.Task+" "+r.Note))
	}
	return out
}

// What the tools are told to be.
const (
	ScheduleAbout = "Have an agent given a task again and again: every day at a time, on some days of the week, on a day of the month, or every so many minutes. " +
		"Each time it gets message as a task from the user and replies to it once. A run is skipped while the last one is under way, one that was due while the computer slept is made once it's awake, and after 3 failures in a row it's paused. "
	SchedulesAbout  = "The scheduled tasks: what each asks, of whom, when, its next run and how the last ones went. "
	UnscheduleAbout = "Delete a scheduled task. A run that's under way goes on. "
)

// ScheduleArgs are agentyard_schedule's arguments; whose says which agents.
func ScheduleArgs(whose string) map[string]any {
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	num := func(d string) map[string]any { return map[string]any{"type": "integer", "description": d} }
	return map[string]any{
		"agent":   str("Who does it: " + whose + " For a job of its own, a subagent: it remembers the earlier runs, and keeps them out of the main conversation."),
		"name":    str("What it's called, in a few words: Nightly tests."),
		"message": str("What to do each time, complete in itself: the agent may remember little of when this was agreed."),
		"at":      str("The time of day, 24-hour: 09:00. Not with every_minutes."),
		"days": map[string]any{"type": "array", "description": "With at: only on these days of the week. Default: every day.",
			"items": map[string]any{"type": "string", "enum": []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}}},
		"month_day":     num("With at: only on this day of the month, 1 to 31 (the last one in a shorter month)."),
		"every_minutes": num(fmt.Sprintf("Instead of at: every so many minutes, %d or more.", schedule.MinEvery)),
		"zone":          str("The time zone at is in, as Europe/Berlin. Default: the machine's own."),
	}
}
