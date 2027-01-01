package daemon

// The tasks agents are given again and again, for the app
// (control.MethodSchedules). Each machine keeps and sends its own agents'
// (internal/schedule), so they run with this one off; a linked host's are read
// and changed over the link, and named with @host here.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/schedule"
)

var _ control.Scheduler = (*Daemon)(nil)

// Schedules lists, makes, changes, runs and deletes them.
func (d *Daemon) Schedules(ctx context.Context, p control.SchedulesParams) (control.SchedulesAnswer, error) {
	if p.Action == control.SchedulesList {
		return d.allSchedules(ctx), nil
	}
	id, host, far := strings.Cut(p.ID, "@")
	if p.Schedule != nil {
		x := *p.Schedule
		agent, on, _ := strings.Cut(x.Agent, "@")
		switch own, at, _ := strings.Cut(x.ID, "@"); {
		case x.ID != "" && at != on:
			return control.SchedulesAnswer{}, errors.New("a scheduled task stays on its machine: delete it, and make it again for an agent there")
		case on != "":
			host, far = on, true
			x.ID, x.Agent = own, agent
		}
		p.Schedule = &x
	}
	if !far {
		return d.ownSchedules(p)
	}
	p.ID = id
	var a control.SchedulesAnswer
	if err := farSchedule(host, d.control(ctx, host, control.MethodSchedules, p, &a)); err != nil {
		return a, err
	}
	if a.Task != "" {
		a.Task += "@" + host
	}
	if a.One != nil {
		x := onHost(*a.One, host)
		a.One = &x
	}
	return a, nil
}

func (d *Daemon) ownSchedules(p control.SchedulesParams) (a control.SchedulesAnswer, err error) {
	var x schedule.Schedule
	switch p.Action {
	case control.SchedulesList:
		a.Schedules, err = d.Broker.Schedules().List()
		return a, err
	case control.SchedulesSave:
		if p.Schedule == nil {
			return a, errors.New("no scheduled task was given")
		}
		in := *p.Schedule
		in.By = "" // the user's own
		x, err = d.Broker.SaveSchedule(in)
	case control.SchedulesPause, control.SchedulesResume:
		x, err = d.Broker.PauseSchedule(p.ID, p.Action == control.SchedulesPause)
	case control.SchedulesDelete:
		_, err = d.Broker.DeleteSchedule(p.ID)
		return a, err
	case control.SchedulesRun:
		a.Task, err = d.Broker.RunSchedule(p.ID)
		return a, err
	default:
		return a, fmt.Errorf("unknown schedules action %q", p.Action)
	}
	if err == nil {
		a.One = &x
	}
	return a, err
}

// allSchedules is every machine's, this one's and the linked hosts'.
func (d *Daemon) allSchedules(ctx context.Context) control.SchedulesAnswer {
	out := control.SchedulesAnswer{Missing: map[string]string{}}
	var err error
	if out.Schedules, err = d.Broker.Schedules().List(); err != nil {
		out.Missing[""] = err.Error()
	}
	ctx, cancel := context.WithTimeout(ctx, farResults)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, l := range d.Links() {
		if !l.Dials {
			continue // it's not ours to ask
		}
		if !l.Up {
			mu.Lock()
			out.Missing[l.Host] = "it isn't connected. Its tasks run all the same"
			mu.Unlock()
			continue
		}
		wg.Go(func() {
			var a control.SchedulesAnswer
			err := farSchedule(l.Host, d.control(ctx, l.Host, control.MethodSchedules, control.SchedulesParams{Action: control.SchedulesList}, &a))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				out.Missing[l.Host] = err.Error()
				return
			}
			for _, x := range a.Schedules {
				if !strings.Contains(x.ID+x.Agent, "@") {
					out.Schedules = append(out.Schedules, onHost(x, l.Host))
				}
			}
		})
	}
	wg.Wait()
	schedule.Sort(out.Schedules)
	return out
}

func onHost(x schedule.Schedule, host string) schedule.Schedule {
	x.ID, x.Agent = x.ID+"@"+host, x.Agent+"@"+host
	if x.By != "" {
		x.By += "@" + host
	}
	for i := range x.Runs {
		if x.Runs[i].Task != "" {
			x.Runs[i].Task += "@" + host
		}
	}
	return x
}

func farSchedule(host string, err error) error {
	if err != nil && (strings.Contains(err.Error(), "unknown control method") || strings.Contains(err.Error(), "unknown method")) {
		return fmt.Errorf("%s's agentyard is older than this one and has no scheduled tasks: update it in Machines", host)
	}
	return err
}

// schedulesFromLink is the dialing host's app asking for our agents'.
func (d *Daemon) schedulesFromLink(raw json.RawMessage) (any, error) {
	var p control.SchedulesParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if strings.Contains(p.ID, "@") || p.Schedule != nil && strings.Contains(p.Schedule.ID+p.Schedule.Agent, "@") {
		return nil, errors.New("a scheduled task from another host names one of this one")
	}
	return d.ownSchedules(p)
}
