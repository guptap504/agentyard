package broker

import (
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// Progress events about delegations (op task) and agent state (op state),
// for `agentyard events` and the daemon log: what happened to each task,
// from a2a_send_task to the reply reaching its sender.

// taskEvent emits one task event under agent (the target, or the sender
// for task.returned). Callers hold mu.
func (b *Broker) taskEvent(agent string, t *Task, step string, st progress.Status, msg string, detail map[string]any, elapsed time.Duration) {
	d := map[string]any{progress.DetailTask: t.ID, "from": t.From, "to": t.To, "trace": t.Trace}
	maps.Copy(d, detail)
	b.sink().Emit(progress.Event{Time: b.clk.Now(), Agent: agent, Op: progress.OpTasks, Step: step, Status: st, Msg: msg, Detail: d, Elapsed: elapsed})
}

// preview is a message's first line or so, quoted, for task.created.
func preview(msg string) string {
	return "“" + oneLine(clean(msg), 80) + "”"
}

// holdKind sorts a delivery's hold reasons into what's worth telling a
// person: the inbound policy or an approval (held), the target being busy
// or down (queued), or a guard that clears in a moment ("": nothing to
// say unless it lasts).
func holdKind(act action, why string, st state.State) string {
	switch {
	case act == actAsk, strings.HasPrefix(why, "inbound queue"):
		return "held"
	case strings.HasPrefix(why, "awaiting agentyard approve"), why == pausedWhy, strings.HasPrefix(why, "deferred by you"):
		return "held"
	}
	switch st {
	case state.Working, state.Waiting, state.Blocked, state.Error, state.Unknown, state.Building, state.Starting, state.Stopped:
		return "queued"
	}
	return ""
}

// holdLasts is how long a guard hold (unsent input in the box, no input
// box) must last before it's worth an event.
const holdLasts = 5 * time.Second

// noteHold reports why a task delivery waits, once per reason, so a
// stream shows "held: you're at the pane…" or "queued: backend is
// working" without repeating it every poll. Callers hold mu.
func (b *Broker) noteHold(a *agent, d *delivery, act action, why string, st state.State, now time.Time) {
	if d.kind != kindTask || d.task == nil {
		return
	}
	kind := holdKind(act, why, st)
	key := kind + "|" + why
	if kind == "queued" {
		key = kind + "|" + string(st) // one event per state, whatever the guard says
	}
	if key != d.heldWhy {
		d.heldWhy, d.heldSince, d.heldShown = key, now, false
	}
	if d.heldShown || (kind == "" && now.Sub(d.heldSince) < holdLasts) {
		return
	}
	d.heldShown = true
	t := d.task
	switch kind {
	case "held":
		b.taskEvent(a.addr, t, progress.StepTaskHeld, progress.Info, fmt.Sprintf("%s from %s held: %s", t.ID, t.From, why), map[string]any{"reason": why, "policy": policyFor(a, d)}, 0)
	case "queued":
		msg := fmt.Sprintf("%s from %s queued: %s is %s", t.ID, t.From, a.addr, st)
		switch st {
		case state.Working:
			msg += "; it's typed in at its next stable idle"
		case state.Waiting:
			msg += " on background tasks; it's typed in once they're done"
		case state.Blocked:
			msg += " (a dialog or prompt is up); it's typed in once that's answered"
		case state.Error:
			if a.harnessErr != "" {
				msg += " (" + a.harnessErr + ")"
			}
			msg += "; it's typed in a minute after that, or once a prompt of yours goes through in its window (agentyard open " + a.addr + ")"
		case state.Stopped:
			if f := a.startBlocked(); f != nil {
				msg += "; it can't start: " + f.short
			} else {
				msg += "; it starts it"
			}
		}
		b.taskEvent(a.addr, t, progress.StepTaskQueued, progress.Info, msg, map[string]any{"reason": why, progress.DetailState: string(st), "position": a.position(d)}, 0)
	default:
		b.taskEvent(a.addr, t, progress.StepTaskHeld, progress.Info, fmt.Sprintf("%s from %s held: %s", t.ID, t.From, why), map[string]any{"reason": why}, 0)
	}
}

// position is d's place in the agent's queue, from 1 (0: not queued).
func (a *agent) position(d *delivery) int {
	for i, q := range a.queue {
		if q == d {
			return i + 1
		}
	}
	return 0
}

// noteDelivered reports a confirmed delivery: a task reaching its target,
// or a reply reaching its sender. Callers hold mu.
func (b *Broker) noteDelivered(a *agent, d *delivery, now time.Time) {
	t := d.task
	if t == nil {
		return
	}
	lat := now.Sub(d.queued)
	how := "typed into its pane"
	if d.launch {
		how = "the first prompt of its start"
	}
	detail := map[string]any{"via": map[bool]string{true: "first_prompt", false: "typed"}[d.launch], "attempts": d.attempts, "latency_ms": lat.Milliseconds()}
	switch d.kind {
	case kindTask:
		b.taskEvent(a.addr, t, progress.StepTaskDelivered, progress.OK, fmt.Sprintf("%s from %s: delivered in %s (%s)", t.ID, t.From, progress.Short(lat), how), detail, lat)
	case kindReply:
		what := "reply"
		if t.Status != wire.TaskCompleted {
			what = string(t.Status) + " notice"
		}
		b.taskEvent(a.addr, t, progress.StepTaskReturned, progress.OK, fmt.Sprintf("%s to %s: its %s was %s", t.ID, t.To, what, how), detail, lat)
	}
}

// replyMsg is task.replied's message: "t-1 from frontend: replied in 30s
// (commit a1ed283; BREAKING; deviations)".
func replyMsg(t *Task, took time.Duration) string {
	msg := fmt.Sprintf("%s from %s: replied in %s", t.ID, t.From, progress.Short(took))
	var notes []string
	if a := t.Artifact; a != nil {
		if a.Commit != "" {
			notes = append(notes, "commit "+shortSHA(a.Commit))
		}
		if a.Branch != "" {
			notes = append(notes, "branch "+a.Branch)
		}
		if a.Breaking != "" {
			notes = append(notes, "BREAKING")
		}
		if a.Deviations != "" {
			notes = append(notes, "deviations")
		}
	}
	if len(notes) > 0 {
		msg += " (" + strings.Join(notes, "; ") + ")"
	}
	return msg
}

func shortSHA(s string) string {
	if len(s) > 7 && strings.Trim(s, "0123456789abcdef") == "" {
		return s[:7]
	}
	return s
}

// stateEvent reports an agent's state change (op state). The changes a
// start or a stop reports itself are left out: a start's steps up to
// ready, building and starting, and stopped (op stop and the recovery
// notes say how). Callers hold mu.
func (b *Broker) stateEvent(a *agent, old, l registry.Live, starting bool, now time.Time) {
	task := ""
	if l.Task != nil {
		task = *l.Task
	}
	// The target working on a task: once per task.
	if l.State == state.Working && task != "" && a.workingOn != task {
		a.workingOn = task
		if t := b.tasks[task]; t != nil {
			b.taskEvent(a.addr, t, progress.StepTaskWorking, progress.Info, fmt.Sprintf("%s from %s: %s is working on it", t.ID, t.From, a.addr), nil, 0)
			a.reported = string(l.State) + "|" + string(l.StateReason)
			return
		}
	}
	if l.State == old.State && l.StateReason == old.StateReason {
		return
	}
	if l.State == state.Working && task == "" && a.inflight != nil && a.inflight.kind == kindTask {
		return // the typed task's turn: task.working says so once it's confirmed
	}
	key := string(l.State) + "|" + string(l.StateReason)
	if starting || key == a.reported {
		a.reported = key
		return
	}
	switch l.State {
	case state.Starting, state.Building, state.Stopped:
		a.reported = key
		return
	}
	a.reported = key
	msg := string(l.State)
	switch l.State {
	case state.Working:
		if task != "" {
			msg += " on " + task
		}
	case state.Idle:
		if n := l.Inbox.Total(); n > 0 {
			msg += fmt.Sprintf(" (%d waiting in its inbox)", n)
		}
	case state.Blocked:
		if l.StateReason != "" {
			msg += " (" + string(l.StateReason) + ")"
		} else if k := a.m.OSCKind(); k != "" {
			msg += " (" + k + ")"
		}
		msg += ": it's waiting for you in its pane (agentyard open " + a.addr + ")"
	case state.Waiting:
		msg += " on background tasks"
	case state.Unknown, state.Error:
		if l.StateReason != "" {
			msg += " (" + string(l.StateReason) + ")"
		} else if a.harnessErr != "" {
			msg += ": " + a.harnessErr
		}
	}
	detail := map[string]any{progress.DetailState: string(l.State)}
	if l.StateReason != "" {
		detail["reason"] = string(l.StateReason)
	}
	if task != "" {
		detail[progress.DetailTask] = task
	}
	b.sink().Emit(progress.Event{Time: now, Agent: a.addr, Op: progress.OpState, Step: progress.StepState, Status: progress.Info, Msg: msg, Detail: detail})
}
