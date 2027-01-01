package control

import (
	"context"
	"fmt"

	"github.com/guptap504/agentyard/internal/schedule"
)

// MethodSchedules is the tasks agents are given again and again, for a UI:
// SchedulesParams → SchedulesAnswer (a Scheduler daemon only). An id and an
// agent on a linked host end in @host.
const MethodSchedules = "schedules"

// Schedules actions.
const (
	SchedulesList   = "list"   // every one, linked hosts' too: Schedules, and Missing hosts
	SchedulesSave   = "save"   // Schedule, a new one with no ID: One
	SchedulesPause  = "pause"  // One
	SchedulesResume = "resume" // One
	SchedulesDelete = "delete"
	SchedulesRun    = "run" // now: Task
)

// SchedulesParams is one schedules call.
type SchedulesParams struct {
	Action   string             `json:"action"`
	ID       string             `json:"id,omitempty"`
	Schedule *schedule.Schedule `json:"schedule,omitempty"`
}

// SchedulesAnswer is its answer.
type SchedulesAnswer struct {
	Schedules []schedule.Schedule `json:"schedules,omitempty"`
	// Missing are the hosts whose tasks couldn't be read, and why; "" is this
	// one.
	Missing map[string]string  `json:"missing,omitempty"`
	One     *schedule.Schedule `json:"one,omitempty"`
	Task    string             `json:"task,omitempty"`
}

// Scheduler is a daemon that keeps them.
type Scheduler interface {
	Schedules(ctx context.Context, p SchedulesParams) (SchedulesAnswer, error)
}

func handleSchedules(ctx context.Context, d Daemon, decode func(any) error) (any, error) {
	s, ok := d.(Scheduler)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", MethodSchedules)
	}
	var p SchedulesParams
	if err := decode(&p); err != nil {
		return nil, err
	}
	return s.Schedules(ctx, p)
}

// Schedules runs a schedules call.
func (c *Client) Schedules(ctx context.Context, p SchedulesParams) (SchedulesAnswer, error) {
	var r SchedulesAnswer
	err := c.call(ctx, MethodSchedules, p, &r)
	return r, err
}
