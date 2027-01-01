package broker

import (
	"fmt"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// UserSender is who a task sent from the app or CLI comes from. No agent
// can have this name (agent names are [a-z0-9-]), so the reply is kept for
// the user to read, never typed into a session.
const UserSender = "the user"

// SendFromUser gives agent a task from the user: delivered as a peer's
// task is (when its inbound policy lets it in), with a reply the user
// reads in Messages. It returns at once.
func (b *Broker) SendFromUser(to, message string) (wire.Task, error) {
	return b.sendUser(to, message, "user")
}

// sendUser is SendFromUser; via is how the user sent it, for the history.
func (b *Broker) sendUser(to, message, via string) (wire.Task, error) {
	if strings.TrimSpace(message) == "" {
		return wire.Task{}, fmt.Errorf("the message is empty: say what %s should do", to)
	}
	b.mu.Lock()
	target := b.agents[to]
	switch {
	case target == nil:
		b.mu.Unlock()
		return wire.Task{}, fmt.Errorf("no agent %q on this host", to)
	case target.removed:
		b.mu.Unlock()
		return wire.Task{}, fmt.Errorf("%s was removed from the mesh and takes no new tasks", to)
	}
	t := b.newTaskVia(UserSender, to, message, via)
	b.enqueue(target, b.taskDelivery(t, target.policy().Land), false)
	v := b.listView(t)
	b.persistLocked()
	b.mu.Unlock()
	b.kick(target)
	b.publish()
	return v, nil
}

// newTask makes a task from no agent: the user, or agentyard's own check. It
// needs no approval: the user is who would give it. Callers hold mu.
func (b *Broker) newTask(from, to, message string) *Task {
	return b.newTaskVia(from, to, message, "user")
}

func (b *Broker) newTaskVia(from, to, message, via string) *Task {
	b.nTrace++
	trace := fmt.Sprintf("tr-%d", b.nTrace)
	b.nTask++
	now := b.clk.Now()
	t := &Task{
		ID: fmt.Sprintf("t-%d", b.nTask), From: from, To: to, Message: message,
		Trace: trace, Hop: 1, Status: wire.TaskSubmitted, Created: now, Updated: now,
		done: make(chan struct{}),
	}
	b.tasks[t.ID] = t
	b.traces[trace]++
	who := "you"
	if via == "schedule" {
		who = "your schedule"
	}
	if from == CheckSender {
		via, who = "check", from
	}
	b.audit(audit.Entry{Kind: "task_created", Agent: from, Task: t.ID, Trace: trace, Detail: map[string]any{
		"to": to, "hop": 1, "wait": false, "via": via, "bytes": len(message),
	}})
	b.taskEvent(to, t, progress.StepTaskCreated, progress.Start, fmt.Sprintf("%s from %s: %s", t.ID, who, preview(message)),
		map[string]any{"hop": 1, "wait": false, "via": via, "preview": oneLine(clean(message), 80), "bytes": len(message)}, 0)
	return t
}

// TaskDetail is one task in full: its whole message and reply, and when
// it was sent and last changed.
func (b *Broker) TaskDetail(id string) (wire.Task, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tasks[id]
	if t == nil {
		return wire.Task{}, fmt.Errorf("no task %q (it may have been removed)", id)
	}
	v := b.listView(t)
	v.Message = t.Message
	return v, nil
}

// Forget removes finished tasks from the list: ids, or with none every
// finished task. A task still open stays, and so does one whose reply is
// on its way to the agent that asked: forgetting it would lose the reply.
// It returns the ids removed, and for the ids asked for that stay, why.
func (b *Broker) Forget(ids []string) (removed, kept []string) {
	b.mu.Lock()
	var out []string
	var skipped []string
	consider := ids
	if len(consider) == 0 {
		for id := range b.tasks {
			consider = append(consider, id)
		}
	}
	for _, id := range consider {
		t := b.tasks[id]
		if t == nil {
			continue
		}
		if t.open() {
			if len(ids) > 0 {
				skipped = append(skipped, id+" is still "+strings.ReplaceAll(t.Status, "_", " "))
			}
			continue
		}
		if b.replyPending(t) {
			skipped = append(skipped, fmt.Sprintf("%s's reply hasn't reached %s yet", id, t.From))
			continue
		}
		delete(b.tasks, id)
		delete(b.savedTasks, id)
		delete(b.saved, keyTask+id)
		if b.cfg.Store != nil {
			b.cfg.Store.Put(keyTask+id, nil) // or the next daemon has it again
		}
		out = append(out, id)
	}
	if len(out) > 0 {
		b.persistLocked()
	}
	b.mu.Unlock()
	if len(out) > 0 {
		b.publish()
	}
	return out, skipped
}

// replyPending reports whether t's reply is still due to an agent here:
// queued or being typed, or never seen nor read. Callers hold mu.
func (b *Broker) replyPending(t *Task) bool {
	a := b.agents[t.From]
	if a == nil {
		return false // the user, an outside client, or another host
	}
	if a.inflight != nil && a.inflight.task == t {
		return true
	}
	for _, d := range a.queue {
		if d.task == t {
			return true
		}
	}
	return !t.seen && !t.read
}

// listView is a task as the task list shows it: with its times. Callers
// hold mu.
func (b *Broker) listView(t *Task) wire.Task {
	v := t.view()
	v.Created, v.Updated = stamp(t.Created), stamp(t.Updated)
	if t.open() {
		v.PeerState = b.peerState(t)
		v.Held = b.heldKind(t)
	}
	v.Queued = b.queuedKind(t)
	return v
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
