package broker

import (
	"fmt"
	"slices"
	"time"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// remindWithin is how old a task may be that an agent is reminded of: what was
// left for longer isn't worth a turn now.
const remindWithin = 24 * time.Hour

// remind reminds an agent, once a task, that ended its turn and left one
// without a reply: nobody can see what it wrote in its window, and the sender
// would wait for good. Not one that waits for others, nor one that a person was
// last at, who sees it. It's typed as any message, once the agent has been idle
// for a while, and not if it replies until then. Callers hold mu.
func (b *Broker) remind(a *agent, l registry.Live, now time.Time) bool {
	if l.State != state.Idle || !a.over || a.byHand || a.spawning || a.inflight != nil || a.removed || a.worker != nil && a.worker.reply != nil {
		return false
	}
	t := b.owes(a, now)
	if t == nil || b.expects(a) {
		return false
	}
	t.reminded = true
	// Ahead of its other messages: with the next task it would be on that one.
	b.enqueue(a, b.reminderDelivery(t), true)
	return true
}

// owes is the task that a was given and is to be reminded of: the one it's on,
// else the oldest. Callers hold mu.
func (b *Broker) owes(a *agent, now time.Time) *Task {
	var out *Task
	for _, t := range b.tasks {
		if t.To != a.addr || t.Status != wire.TaskWorking || t.reminded || now.Sub(t.Updated) > remindWithin {
			continue
		}
		if t.ID == a.current {
			return t
		}
		if out == nil || t.Created.Before(out.Created) {
			out = t
		}
	}
	return out
}

// unremind drops a reminder that isn't typed yet: a person is at the agent.
// Callers hold mu.
func (b *Broker) unremind(a *agent) {
	a.queue = slices.DeleteFunc(a.queue, func(d *delivery) bool {
		if d.kind == kindRemind {
			d.task.reminded = false
		}
		return d.kind == kindRemind
	})
}

// expects says that something else will start a turn of a: an answer to what it
// sent, or one that's there already. Callers hold mu.
func (b *Broker) expects(a *agent) bool {
	for _, t := range b.tasks {
		if t.From == a.addr && t.open() {
			return true
		}
	}
	return slices.ContainsFunc(a.queue, func(d *delivery) bool { return d.kind == kindReply && !obsolete(d) })
}

// reminderDelivery asks an agent for the reply to a task.
func (b *Broker) reminderDelivery(t *Task) *delivery {
	return b.newDelivery(kindRemind, "agentyard", t, fmt.Sprintf("Your turn ended, and task %s from %s has no reply yet. They can't see what you write here. If it's done, call a2a_reply now with task_id %q and the whole answer as its summary. If you can't go on, or need something from them first, reply with that. If it isn't done, go on, and reply at the end.", t.ID, t.From, t.ID))
}
