package core

// The tasks agents are given again and again, which each agent's machine keeps
// and sends, through the daemon.

import (
	"os"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/schedule"
)

// Schedule is one.
type Schedule = schedule.Schedule

// Schedules are every machine's, the next to run first, and why those of a
// machine are missing, by its name ("" this one). A change comes as a Progress
// with op progress.OpSchedule.
func (c *Core) Schedules() ([]Schedule, map[string]string, error) {
	a, err := c.b.Schedules(c.ctx, control.SchedulesParams{Action: control.SchedulesList})
	return a.Schedules, a.Missing, err
}

// SaveSchedule makes one, or with an ID changes it, and returns it as it's
// kept.
func (c *Core) SaveSchedule(x Schedule) (Schedule, error) {
	a, err := c.b.Schedules(c.ctx, control.SchedulesParams{Action: control.SchedulesSave, ID: x.ID, Schedule: &x})
	if err != nil || a.One == nil {
		return x, err
	}
	return *a.One, nil
}

// PauseSchedule stops one from running, or has it run again.
func (c *Core) PauseSchedule(id string, on bool) error {
	act := control.SchedulesResume
	if on {
		act = control.SchedulesPause
	}
	_, err := c.b.Schedules(c.ctx, control.SchedulesParams{Action: act, ID: id})
	return err
}

// DeleteSchedule deletes one.
func (c *Core) DeleteSchedule(id string) error {
	_, err := c.b.Schedules(c.ctx, control.SchedulesParams{Action: control.SchedulesDelete, ID: id})
	return err
}

// RunSchedule runs one now, and returns its task's id.
func (c *Core) RunSchedule(id string) (string, error) {
	defer c.forceRefresh()
	a, err := c.b.Schedules(c.ctx, control.SchedulesParams{Action: control.SchedulesRun, ID: id})
	return a.Task, err
}

// Zone is this computer's time zone by its IANA name, "" if it doesn't say
// (Windows).
func Zone() string {
	name := strings.TrimPrefix(os.Getenv("TZ"), ":")
	if name == "" {
		to, _ := os.Readlink("/etc/localtime")
		_, name, _ = strings.Cut(to, "zoneinfo/")
	}
	if _, err := time.LoadLocation(name); err != nil || name == "Local" {
		return ""
	}
	return name
}
