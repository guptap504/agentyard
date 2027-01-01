package broker

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/schedule"
	"github.com/guptap504/agentyard/internal/wire"
)

// Scheduled tasks (internal/schedule): at its time, each is a task from the
// user, delivered as any is. One that was due while the computer slept or
// agentyard was down is sent once, when it's back. One whose last run is still
// under way is skipped. After schedule.GiveUp failures in a row it's paused.

// Schedules are this machine's, for the daemon.
func (b *Broker) Schedules() *schedule.Store { return b.schedules }

// SaveSchedule adds or changes one (schedule.Store.Put), for an agent of this
// machine.
func (b *Broker) SaveSchedule(x schedule.Schedule) (schedule.Schedule, error) {
	if b.canSchedule(x.Agent) != nil {
		b.reload() // a subagent just made for it may not be known yet
	}
	if err := b.canSchedule(x.Agent); err != nil {
		return x, err
	}
	x, err := b.schedules.Put(x)
	if err == nil {
		b.scheduleChanged(x.Agent)
	}
	return x, err
}

func (b *Broker) canSchedule(agent string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch a := b.agents[agent]; {
	case agent == "":
		return errors.New("say which agent does it")
	case strings.Contains(agent, "@"):
		return fmt.Errorf("%s runs on another machine, which keeps its scheduled tasks: the user can make one there in agentyard's Scheduled page", agent)
	case a == nil || a.removed || a.worker != nil || config.FirstOf(agent) != agent:
		return fmt.Errorf("there's no agent %q on this machine", agent)
	}
	return nil
}

// PauseSchedule pauses one, or has it run again.
func (b *Broker) PauseSchedule(id string, on bool) (schedule.Schedule, error) {
	x, err := b.schedules.Pause(id, on)
	if err == nil {
		b.scheduleChanged(x.Agent)
	}
	return x, err
}

// DeleteSchedule deletes one. A run under way goes on.
func (b *Broker) DeleteSchedule(id string) (schedule.Schedule, error) {
	x, err := b.schedules.Delete(id)
	if err == nil {
		b.scheduleChanged(x.Agent)
	}
	return x, err
}

// RunSchedule runs one now, beside its times, also a paused one.
func (b *Broker) RunSchedule(id string) (task string, err error) {
	b.followRuns()
	x, err := b.schedules.Get(id)
	if err != nil {
		return "", err
	}
	if r := x.Open(); r != nil {
		return "", fmt.Errorf("its last run, %s, is still under way", r.Task)
	}
	return b.runSchedule(x)
}

// scheduleChanged tells the apps to read the list again.
func (b *Broker) scheduleChanged(agent string) {
	b.note(agent, progress.OpSchedule, progress.StepSchedule, "a scheduled task changed", nil)
}

// scheduleTick sends what's due. Called without the lock, by tick alone.
func (b *Broker) scheduleTick() {
	now := b.clk.Now().Round(0) // with no monotonic clock, which stands still in sleep
	if !b.schedules.Busy(now) {
		return
	}
	b.followRuns()
	all, err := b.schedules.List()
	if err != nil {
		return // the page says so
	}
	for _, x := range all {
		if x.Paused || x.Next.After(now) {
			continue
		}
		open := x.Open()
		// Its next time is noted first: agentyard may end before this run is,
		// and one too few is better than one again and again.
		x, err := b.schedules.Change(x.ID, func(x *schedule.Schedule) {
			x.Next = x.When.Next(now)
			if open != nil {
				x.Add(schedule.Run{At: now, How: schedule.Skipped, Note: open.Task + " was still under way"})
			}
		})
		if errors.Is(err, schedule.ErrNone) {
			continue // deleted meanwhile
		}
		if err != nil {
			b.log("scheduled task "+x.ID, err)
		}
		if open != nil {
			b.scheduleChanged(x.Agent)
			continue
		}
		_, _ = b.runSchedule(x) // a failure is in its runs
	}
}

// runSchedule sends x's message, and notes the run.
func (b *Broker) runSchedule(x schedule.Schedule) (task string, err error) {
	run := schedule.Run{At: b.clk.Now().Round(0), How: schedule.Running}
	t, err := b.sendUser(x.Agent, x.Message+"\n\n(agentyard: this is the scheduled task “"+x.Name+"”, "+x.When.String()+". The user may not be there: do what you can without them, and say in your reply what they should know.)", "schedule")
	if err != nil {
		run.How, run.Note = schedule.Failed, err.Error()
	} else {
		run.Task = t.TaskID
	}
	off := false
	y, serr := b.schedules.Change(x.ID, func(x *schedule.Schedule) {
		x.Add(run)
		off = run.How == schedule.Failed && failed(x)
	})
	if serr != nil {
		b.log("scheduled task "+x.ID, serr)
	}
	if off {
		b.gaveUp(y)
	}
	b.scheduleChanged(x.Agent)
	return run.Task, err
}

// failed counts a failed run, and pauses what fails again and again: true if
// it just did.
func failed(x *schedule.Schedule) bool {
	if x.Failed++; x.Failed < schedule.GiveUp || x.Paused {
		return false
	}
	x.Paused, x.Why = true, fmt.Sprintf("it failed %d times in a row", x.Failed)
	return true
}

// gaveUp tells the user of one that was just paused.
func (b *Broker) gaveUp(x schedule.Schedule) {
	why := ""
	if len(x.Runs) > 0 && x.Runs[0].Note != "" {
		why = ", the last time with: " + x.Runs[0].Note
	}
	b.note(x.Agent, progress.OpSchedule, progress.StepScheduleOff, fmt.Sprintf("“%s” %s%s", x.Name, strings.TrimPrefix(x.Why, "it "), why), map[string]any{"id": x.ID})
}

// followRuns notes how the runs under way ended.
func (b *Broker) followRuns() {
	all, _ := b.schedules.List()
	for _, x := range all {
		r := x.Open()
		if r == nil {
			continue
		}
		b.mu.Lock()
		t := b.tasks[r.Task]
		how, note := schedule.Ended, ""
		if t != nil {
			switch t.Status {
			case wire.TaskCompleted:
				how = schedule.Done
			case wire.TaskFailed:
				how, note = schedule.Failed, t.Error
			case wire.TaskCanceled:
			default:
				how = schedule.Running
			}
		}
		b.mu.Unlock()
		if how == schedule.Running {
			continue
		}
		off := false
		x, err := b.schedules.Change(x.ID, func(x *schedule.Schedule) {
			if r := x.Open(); r != nil {
				r.How, r.Note = how, oneLine(clean(note), 300)
			}
			switch how {
			case schedule.Done:
				x.Failed = 0
			case schedule.Failed:
				off = failed(x)
			}
		})
		if off {
			b.gaveUp(x)
		}
		if err != nil {
			b.log("scheduled task "+x.ID, err)
		}
		b.scheduleChanged(x.Agent)
	}
}

func (b *Broker) log(what string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.audit(audit.Entry{Kind: "schedule_failed", Detail: map[string]any{"what": what, "error": err.Error()}})
}

// scheduleCall is agentyard_schedule, _schedules or _unschedule by caller,
// which has been let in. ask holds one for the user's approval.
func (b *Broker) scheduleCall(_ context.Context, caller, method string, decode func(any) error, ask func(what, why, reason string) (any, error), held *Task) (any, error) {
	switch method {
	case wire.MethodSchedules:
		all, err := b.schedules.List()
		if err != nil {
			return nil, toolErr("%v", err)
		}
		out := []wire.Scheduled{}
		for _, x := range all {
			if b.mayManage(caller, x.Agent) == nil {
				out = append(out, wire.ScheduledOf(x))
			}
		}
		return out, nil

	case wire.MethodSchedule:
		var p wire.ScheduleParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		p.Agent = or(p.Agent, caller)
		if err := b.mayManage(caller, p.Agent); err != nil {
			return nil, err
		}
		if err := b.canSchedule(p.Agent); err != nil {
			return nil, toolErr("%v", err)
		}
		x, err := p.Schedule()
		if err == nil {
			x.By = caller
			x, err = x.Check()
		}
		if err != nil {
			return nil, toolErr("%v", err)
		}
		if r, err := ask(fmt.Sprintf("the scheduled task “%s” for %s, %s:\n\n%s", x.Name, x.Agent, x.When, x.Message), "work that goes on by itself, and uses your plan or your money each time", p.Reason); r != nil || err != nil {
			return r, err
		}
		x, err = b.SaveSchedule(x)
		did := fmt.Sprintf("scheduled “%s” (%s) for %s, %s, first at %s", x.Name, x.ID, x.Agent, x.When, x.Next.Format("Mon 2 Jan 15:04 MST"))
		return b.adminDone(caller, "schedule", x.Agent, p.Reason, did, err, held)

	case wire.MethodUnschedule:
		var p wire.UnscheduleParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		x, err := b.schedules.Get(p.ID)
		if err != nil || b.mayManage(caller, x.Agent) != nil {
			return nil, toolErr("no scheduled task %q of yours: agentyard_schedules lists them", p.ID)
		}
		if x.By != caller {
			if r, err := ask(fmt.Sprintf("deleting the scheduled task “%s” of %s, %s", x.Name, x.Agent, x.When), "one you made, not "+caller, p.Reason); r != nil || err != nil {
				return r, err
			}
		}
		_, err = b.DeleteSchedule(p.ID)
		return b.adminDone(caller, "unschedule", x.Agent, p.Reason, fmt.Sprintf("deleted the scheduled task “%s” (%s) of %s", x.Name, x.ID, x.Agent), err, held)
	}
	return nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + method}
}

// isSchedule reports whether method is one of the three.
func isSchedule(method string) bool {
	return method == wire.MethodSchedule || method == wire.MethodSchedules || method == wire.MethodUnschedule
}
