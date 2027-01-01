package broker

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// Emergency stops (PLAN §4 "Policy & guardrails", §8 CLI): agentyard pause
// and resume hold or release delivery, for every agent or one trace; kill
// cancels a trace's open tasks (or every open task). Neither stops an
// agent: they only decide what agentyard types and starts.

// pausedWhy is the hold reason while delivery is paused, as senders and
// agentyard events see it.
const pausedWhy = "paused by you (agentyard resume)"

// killedWhy is what a killed task fails with.
const killedWhy = "killed by you (agentyard kill)"

// pausedFor reports whether agentyard pause holds a delivery. Callers hold
// mu.
func (b *Broker) pausedFor(d *delivery) bool {
	return b.pausedAll || (d.trace() != "" && b.pausedTraces[d.trace()])
}

// pausedTrace reports whether a trace's deliveries are held. Callers hold
// mu.
func (b *Broker) pausedTrace(trace string) bool {
	return b.pausedAll || (trace != "" && b.pausedTraces[trace])
}

// PauseState is what agentyard pause holds now: everything, and/or these
// traces.
func (b *Broker) PauseState() (all bool, traces []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pausedAll, b.pausedList()
}

func (b *Broker) pausedList() []string {
	out := []string{}
	for tr := range b.pausedTraces {
		out = append(out, tr)
	}
	sort.Slice(out, func(i, j int) bool { return traceNum(out[i]) < traceNum(out[j]) })
	return out
}

func traceNum(id string) int {
	var n int
	fmt.Sscanf(id, "tr-%d", &n)
	return n
}

// openIn lists the open tasks in a trace ("": every trace). Callers hold
// mu.
func (b *Broker) openIn(trace string) []*Task {
	var out []*Task
	for _, t := range b.sortedTasks() {
		if t.open() && (trace == "" || t.Trace == trace) {
			out = append(out, t)
		}
	}
	return out
}

func (b *Broker) checkTrace(trace string) error {
	if trace != "" && b.traces[trace] == 0 {
		return fmt.Errorf("no trace %s (agentyard status lists the active traces)", trace)
	}
	return nil
}

// Pause holds delivery: nothing more is typed into an agent or started for
// a message, in one trace or ("") everywhere. New tasks are still taken
// and queue; their senders see "paused by you". Tasks being worked on go
// on. It returns the open tasks it holds.
func (b *Broker) Pause(trace string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.checkTrace(trace); err != nil {
		return nil, err
	}
	if trace == "" {
		b.pausedAll = true
	} else {
		b.pausedTraces[trace] = true
	}
	ids := taskIDs(b.openIn(trace))
	b.audit(audit.Entry{Kind: "paused", Trace: trace, Detail: map[string]any{"open": ids, "all": trace == ""}})
	b.persistLocked()
	b.kickAll()
	return ids, nil
}

// Resume releases what Pause held: one trace, or ("") everything. It
// returns the open tasks that may move again.
func (b *Broker) Resume(trace string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case trace == "" && !b.pausedAll && len(b.pausedTraces) == 0:
		return nil, fmt.Errorf("delivery isn't paused")
	case trace == "":
		b.pausedAll = false
		clear(b.pausedTraces)
	case !b.pausedTraces[trace] && b.pausedAll:
		return nil, fmt.Errorf("everything is paused, not just %s: agentyard resume (with no trace) resumes it all", trace)
	case !b.pausedTraces[trace]:
		return nil, fmt.Errorf("trace %s isn't paused", trace)
	default:
		delete(b.pausedTraces, trace)
	}
	var ids []string
	for _, t := range b.openIn(trace) {
		if !b.pausedTrace(t.Trace) {
			ids = append(ids, t.ID)
		}
	}
	b.audit(audit.Entry{Kind: "resumed", Trace: trace, Detail: map[string]any{"open": ids, "all": trace == ""}})
	b.persistLocked()
	b.kickAll()
	return orNil(ids), nil
}

// Kill cancels every open task in a trace, or ("") every open task. Their
// waiting a2a_send_task calls return at once as cancelled, nothing more is
// typed for them (no cancel notice into the target, no reply into the
// sender: a2a_check_inbox and a2a_get_task still show them), and the
// agents involved can't send new tasks until their turn ends. The agents
// keep running. It returns the cancelled tasks.
//
// A trace that crossed to another host is killed there too (remote.go).
func (b *Broker) Kill(trace string) ([]string, error) { return b.killFrom(trace, "") }

// killFrom is Kill, for a kill that came from host from ("" for this
// host's user): it isn't sent back there.
func (b *Broker) killFrom(trace, from string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.checkTrace(trace); err != nil {
		if from != "" {
			return nil, nil // nothing of that trace here
		}
		return nil, err
	}
	var crossed []*Task
	why := killedWhy
	if from != "" {
		why = "killed on " + from + " (agentyard kill there)"
	}
	now := b.clk.Now()
	in := func(t *Task) bool { return t != nil && (trace == "" || t.Trace == trace) }
	var killed []string
	for _, t := range b.sortedTasks() {
		if !in(t) {
			continue
		}
		if !t.open() {
			if replyPending(t) {
				t.seen = true // never typed now; a2a_check_inbox still has it
			}
			continue
		}
		delivered := t.Status == wire.TaskWorking
		t.Status, t.Error, t.Updated = wire.TaskCanceled, why, now
		t.seen = true // nothing is typed about it
		t.closeWaiters()
		for _, addr := range []string{t.From, t.To} {
			if a := b.agents[addr]; a != nil {
				if a.current == t.ID {
					a.current = ""
				}
				a.killed = t.Trace
			}
		}
		killed = append(killed, t.ID)
		crossed = append(crossed, t)
		b.audit(audit.Entry{Kind: "task_canceled", Agent: t.From, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"delivered": delivered, "why": why, "killed": true}})
		b.taskEvent(t.To, t, progress.StepTaskCancelled, progress.Info, fmt.Sprintf("%s from %s: %s; %s keeps running, and nothing more is typed for this task", t.ID, t.From, why, t.To)+stopTurnHint(b.agents[t.To], now),
			map[string]any{"delivered": delivered, "killed": true}, 0)
	}
	// What was waiting to be typed for those traces goes.
	for _, a := range b.agents {
		a.queue = slices.DeleteFunc(a.queue, func(d *delivery) bool { return in(d.task) })
	}
	b.audit(audit.Entry{Kind: "killed", Trace: trace, Detail: map[string]any{"tasks": orNil(killed), "all": trace == "", "from_host": from}})
	b.remoteKillLocked(crossed, from)
	b.persistLocked()
	b.kickAll()
	return orNil(killed), nil
}

// killRefusal is the tool error for an agent whose trace was killed, or
// "" when it may send. Callers hold mu.
func killRefusal(a *agent) string {
	if a == nil || a.killed == "" {
		return ""
	}
	return fmt.Sprintf("refused: the user stopped trace %s (agentyard kill), so don't send more tasks for that work. Finish your turn, say what you had done, and wait for them.", a.killed)
}

// holdNote is what a waiting sender's progress says about a task agentyard
// is holding, or "" when it isn't held. Callers hold mu.
func (b *Broker) holdNote(t *Task) string {
	if t.Status == wire.TaskAwaitingApproval {
		return "waiting for your approval in agentyard (agentyard approve " + t.ID + ")"
	}
	if note := b.dispatchNote(t); note != "" {
		return note // an ephemeral project's task waiting for a worker
	}
	a := b.agents[t.To]
	if a == nil || t.Status != wire.TaskSubmitted {
		return ""
	}
	for _, d := range a.queue {
		if d.task != t || d.kind != kindTask {
			continue
		}
		switch {
		case d.forced:
			return b.forcedNote(a)
		case b.pausedFor(d):
			return pausedWhy
		case d.deferred:
			return "deferred by the user: typed in once it's idle and nobody is at its pane (agentyard accept " + t.ID + " hands it over now)"
		case d.asked:
			return "idle, but the user is at its pane: waiting for them to hand it over (agentyard accept " + t.ID + ", or agentyard defer " + t.ID + ")"
		case strings.HasPrefix(d.heldWhy, roomHeld):
			return "queued: " + strings.TrimPrefix(d.heldWhy, roomHeld)
		case strings.HasPrefix(d.heldWhy, instancesHeld):
			return "queued: " + strings.TrimPrefix(d.heldWhy, instancesHeld)
		case strings.HasPrefix(d.heldWhy, "held|inbound queue"):
			return "its inbound policy is queue and the user is at its pane: waiting for them to hand it over (agentyard accept " + t.ID + ")"
		}
	}
	return ""
}

// heldKind is the Held field of a task in agentyard status: approval,
// accept, deferred or paused ("" when agentyard isn't holding it). Callers
// hold mu.
func (b *Broker) heldKind(t *Task) string {
	if t.Status == wire.TaskAwaitingApproval {
		return "approval"
	}
	if b.dispatchNote(t) != "" {
		return "workers" // queued for an ephemeral project's worker
	}
	a := b.agents[t.To]
	if a == nil || t.Status != wire.TaskSubmitted {
		return ""
	}
	for _, d := range a.queue {
		if d.task != t || d.kind != kindTask {
			continue
		}
		switch {
		case d.forced:
			return ""
		case b.pausedFor(d):
			return "paused"
		case d.deferred:
			return "deferred"
		case d.asked, strings.HasPrefix(d.heldWhy, "held|inbound queue"):
			return "accept"
		}
	}
	return ""
}

// kickAll runs every agent's pump soon. Callers hold mu.
func (b *Broker) kickAll() {
	for _, a := range b.agents {
		b.kick(a)
	}
}

func taskIDs(ts []*Task) []string {
	out := []string{}
	for _, t := range ts {
		out = append(out, t.ID)
	}
	return out
}

func orNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Kinds is every agent's kind, project or orchestrator (agentyard status).
// Lifecycles is each agent's lifecycle (status shows an ephemeral
// project as ready, not stopped).
func (b *Broker) Lifecycles() map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]string{}
	for _, s := range b.specs {
		out[s.Address()] = s.Lifecycle
	}
	return out
}

func (b *Broker) Kinds() map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]string{}
	for _, s := range b.specs {
		out[s.Address()] = string(s.Kind)
	}
	for _, w := range b.workers("") {
		out[w.addr] = "worker" // spec.KindWorker
	}
	return out
}
