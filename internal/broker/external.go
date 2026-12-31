package broker

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/wire"
)

// Tasks from outside the mesh: an A2A HTTP client (package a2a, PLAN.md
// §4.3) is the principal http:<client>. Its ACL is a2a.clients.<client>.peers
// in mesh.yaml, enforced here as an agent's peers are. A task it sends is
// an ordinary task: the target's inbound policy, approval_required, pause,
// kill and checkpoints all apply. Each send starts a trace (hop 1), unless
// it names one of the client's own traces, where max_tasks_per_trace
// applies. Nothing is ever typed back to it: it reads results over HTTP.

// ExternalError is a refusal of an outside caller's request. Code says
// what kind: forbidden, invalid, not_found or not_cancelable.
type ExternalError struct {
	Code string
	Msg  string
}

func (e *ExternalError) Error() string { return e.Msg }

// ExternalCode is the refusal's kind (package a2a maps it to an A2A error).
func (e *ExternalError) ExternalCode() string { return e.Code }

func extErr(code, format string, args ...any) error {
	return &ExternalError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// externalClient is the configured client behind a principal. Callers
// hold mu (or don't need it: the mesh is an atomic pointer).
func (b *Broker) externalClient(principal string) (*config.A2AClient, error) {
	c := b.mesh().A2AClientOf(principal)
	if c == nil {
		return nil, extErr("forbidden", "%s isn't an a2a client in %s (a2a.clients)", principal, b.mesh().File)
	}
	return c, nil
}

// ExternalCards are the cards principal may discover: its peers only, as
// a2a_list_peers filters an agent's (§4.1), with live state.
func (b *Broker) ExternalCards(principal string) []registry.Card {
	c, err := b.externalClient(principal)
	if err != nil {
		return []registry.Card{}
	}
	live, _ := b.Live(context.Background())
	b.mu.Lock()
	cards := registry.Build(b.allSpecs(), live, b.mesh().Home)
	b.mu.Unlock()
	out := []registry.Card{}
	for _, card := range cards {
		if slices.Contains(c.Peers, config.MainOf(card.Address)) {
			out = append(out, card)
		}
	}
	return out
}

// SendExternal creates a task from principal to peer. contextTrace, if it
// names a trace principal started, adds the task to it; otherwise the task
// starts a trace. It returns at once: the caller watches the task with
// ExternalTask.
func (b *Broker) SendExternal(principal, peer, message, contextTrace string) (wire.Task, error) {
	c, err := b.externalClient(principal)
	if err != nil {
		return wire.Task{}, err
	}
	if !slices.Contains(c.Peers, config.MainOf(peer)) {
		b.audit(audit.Entry{Kind: "guardrail", Agent: principal, Detail: map[string]any{"limit": "peers", "to": peer, "via": "a2a"}})
		return wire.Task{}, extErr("forbidden", "%s may not message %q: its peers are %s (a2a.clients.%s.peers in %s)", principal, peer, listOr(c.Peers, "none"), c.Name, b.mesh().File)
	}
	if strings.TrimSpace(message) == "" {
		return wire.Task{}, extErr("invalid", "the message has no text: say what you need %s to do", peer)
	}
	b.mu.Lock()
	target := b.agents[peer]
	switch {
	case target == nil:
		b.mu.Unlock()
		return wire.Task{}, extErr("invalid", "%s runs on another host; the A2A endpoint reaches this host's agents only", peer)
	case target.removed:
		b.mu.Unlock()
		return wire.Task{}, extErr("invalid", "%s was removed from the mesh and takes no new tasks", peer)
	}
	trace := ""
	if contextTrace != "" && b.externalTrace(principal, contextTrace) {
		g := b.mesh().Guardrails
		if g.MaxTasksPerTrace > 0 && b.traces[contextTrace] >= g.MaxTasksPerTrace {
			b.mu.Unlock()
			b.audit(audit.Entry{Kind: "guardrail", Agent: principal, Trace: contextTrace, Detail: map[string]any{"limit": "max_tasks_per_trace", "to": peer, "via": "a2a"}})
			return wire.Task{}, extErr("forbidden", "refused: context %s already has %d tasks (max_tasks_per_trace %d); start a new context", contextTrace, b.traces[contextTrace], g.MaxTasksPerTrace)
		}
		trace = contextTrace
	}
	if trace == "" {
		b.nTrace++
		trace = fmt.Sprintf("tr-%d", b.nTrace)
	}
	b.nTask++
	now := b.clk.Now()
	t := &Task{
		ID: fmt.Sprintf("t-%d", b.nTask), From: principal, To: peer, Message: message,
		Trace: trace, Hop: 1, Status: wire.TaskSubmitted, Created: now, Updated: now,
		done: make(chan struct{}),
	}
	if target.policy().Approval {
		t.Status = wire.TaskAwaitingApproval
	}
	b.tasks[t.ID] = t
	b.traces[trace]++
	b.audit(audit.Entry{Kind: "task_created", Agent: principal, Task: t.ID, Trace: trace, Detail: map[string]any{
		"to": peer, "hop": 1, "wait": false, "via": "a2a", "bytes": len(message),
	}})
	b.taskEvent(peer, t, progress.StepTaskCreated, progress.Start, fmt.Sprintf("%s from %s (A2A): %s", t.ID, principal, preview(message)),
		map[string]any{"hop": 1, "wait": false, "via": "a2a", "preview": oneLine(clean(message), 80), "bytes": len(message)}, 0)
	if t.Status == wire.TaskAwaitingApproval {
		b.taskEvent(peer, t, progress.StepTaskApproval, progress.Info, fmt.Sprintf("%s from %s waits for your approval: %s is approval_required (agentyard approve %s, or agentyard deny %s)", t.ID, principal, peer, t.ID, t.ID), map[string]any{"reason": "approval_required"}, 0)
	}
	b.enqueue(target, b.taskDelivery(t, target.policy().Land), false)
	v := b.externalView(t)
	b.persistLocked()
	b.mu.Unlock()
	b.kick(target)
	b.publish()
	return v, nil
}

// externalTrace reports whether principal started a task in trace.
// Callers hold mu.
func (b *Broker) externalTrace(principal, trace string) bool {
	for _, t := range b.tasks {
		if t.From == principal && t.Trace == trace {
			return true
		}
	}
	return false
}

// externalView is a task as its outside sender sees it. Callers hold mu.
func (b *Broker) externalView(t *Task) wire.Task {
	v := t.view()
	if t.open() {
		v.PeerState = b.peerState(t)
		v.Held = b.heldKind(t)
		if v.Held == "approval" {
			v.PeerState = "waiting for the host user's approval in agentyard (" + t.To + " is approval_required)"
		}
	}
	return v
}

// ExternalTask is a task principal sent, and a channel closed once it's
// finished. Reading a finished one counts as the reply reaching its
// sender (audited once).
func (b *Broker) ExternalTask(principal, id string) (wire.Task, <-chan struct{}, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tasks[id]
	if t == nil || t.From != principal {
		return wire.Task{}, nil, extErr("not_found", "no task %q sent by %s", id, principal)
	}
	if !t.open() && !t.seen {
		t.seen, t.read, t.ReplyVia = true, true, "a2a"
		b.audit(audit.Entry{Kind: "reply_returned", Agent: principal, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"via": "a2a", "status": t.Status}})
		b.taskEvent(principal, t, progress.StepTaskReturned, progress.OK, fmt.Sprintf("%s to %s: the %s reached %s over A2A", t.ID, t.To, t.Status, principal), map[string]any{"via": "a2a", "status": t.Status}, 0)
	}
	return b.externalView(t), t.done, nil
}

// ExternalTasks is every task principal sent, newest first.
func (b *Broker) ExternalTasks(principal string) []wire.Task {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []wire.Task{}
	for _, t := range slices.Backward(b.sortedTasks()) {
		if t.From == principal {
			out = append(out, b.externalView(t))
		}
	}
	return out
}

// CancelExternal cancels a task principal sent (a2a_cancel_task for an
// outside caller): its target is told if it's on it.
func (b *Broker) CancelExternal(principal, id string) (wire.Task, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tasks[id]
	if t == nil || t.From != principal {
		return wire.Task{}, extErr("not_found", "no task %q sent by %s", id, principal)
	}
	if !t.open() {
		return b.externalView(t), extErr("not_cancelable", "task %s is already %s", t.ID, t.Status)
	}
	b.cancelLocked(t, "cancelled by "+principal+" over A2A")
	b.persistLocked()
	return b.externalView(t), nil
}

// AuditEntry records e in the audit trail (the A2A endpoint's refusals).
func (b *Broker) AuditEntry(e audit.Entry) { b.audit(e) }
