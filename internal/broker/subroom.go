package broker

import (
	"fmt"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
)

// max_running_subagents: how many subagents of an agent run at once because
// of messages. Each is a coding agent, with a few hundred MB. A message for
// one more waits until one of them is done; one that has nothing to do is
// stopped for it, as its next message brings it back. What you start
// yourself, and a message you send now, doesn't wait.

const (
	// roomStopWhy is the stop reason ("by") of one that made room.
	roomStopWhy = "room"
	// roomAfter is how long it has had nothing to do by then: its sender may
	// have more for it.
	roomAfter = 10 * time.Second

	roomHeld = "room|" // begins delivery.heldWhy
)

// waitsForRoom reports whether a, about to start for d, has to wait, and
// holds d if so. Callers hold mu.
func (b *Broker) waitsForRoom(a *agent, d *delivery, now time.Time) bool {
	most := a.policy().SubsUp
	if !isSub(a) || d.forced || most <= 0 {
		return false
	}
	up, ahead := 0, 0
	var free *agent
	for _, o := range b.crew(a) {
		if !isSub(o) {
			continue
		}
		if o.block.ID == "" && !o.spawning && !o.taken {
			if o.inLine() && (a.roomSince.IsZero() || o.roomSince.Before(a.roomSince)) {
				ahead++
			}
			continue
		}
		if b.stuck(o, now) {
			continue
		}
		up++
		if o.block.ID != "" && !o.spawning && o.ready == nil && !b.busy(o, now) && !o.idleSince.IsZero() && now.Sub(o.idleSince) >= roomAfter &&
			(free == nil || o.idleSince.Before(free.idleSince)) {
			free = o
		}
	}
	if up+ahead < most {
		return false
	}
	if a.roomSince.IsZero() {
		a.roomSince = now
	}
	if free != nil && ahead == 0 {
		addr, block := free.addr, free.block.ID
		b.clk.AfterFunc(0, func() { b.makeRoom(addr, block, a.addr) })
	}
	why := fmt.Sprintf("%d subagents run at once (max_running_subagents): it starts when one of them is done", most)
	if most == 1 {
		why = "1 subagent runs at a time (max_running_subagents): it starts when that's done"
	}
	if key := roomHeld + why; d.heldWhy != key {
		d.heldWhy, d.heldSince, d.heldShown = key, now, true
		if d.kind == kindTask && d.task != nil {
			b.taskEvent(a.addr, d.task, progress.StepTaskQueued, progress.Info, fmt.Sprintf("%s from %s queued: %s", d.task.ID, d.task.From, why),
				map[string]any{"reason": "subagents", "max_running_subagents": most, progress.DetailState: string(state.Stopped), "position": a.position(d)}, 0)
		}
	}
	return true
}

// inLine: it waits for room. Callers hold mu.
func (a *agent) inLine() bool {
	return !a.roomSince.IsZero() && len(a.queue) > 0 && strings.HasPrefix(a.queue[0].heldWhy, roomHeld)
}

// stuck: a running subagent that isn't counted, as it may go on only once
// another has run, or you've been there. Callers hold mu.
func (b *Broker) stuck(o *agent, now time.Time) bool {
	if o.spawning || o.taken {
		return false
	}
	switch o.m.State(now) {
	case state.Blocked:
		return true
	case state.Error:
		if !b.hasWork(o) {
			return true
		}
	}
	if o.asks || o.atSignIn {
		return true
	}
	for _, t := range b.tasks { // it may wait for the answer
		if t.open() && t.From == o.addr {
			return true
		}
	}
	return false
}

// makeRoom stops the subagent at addr for the one at next, if it still has
// nothing to do.
func (b *Broker) makeRoom(addr, block, next string) {
	err := b.stopIf(addr, roomStopWhy, func(o *agent) bool {
		now := b.clk.Now()
		if o.block.ID != block || o.spawning || b.busy(o, now) || o.idleSince.IsZero() || now.Sub(o.idleSince) < roomAfter {
			return false
		}
		b.audit(audit.Entry{Kind: "room_made", Agent: o.addr, Detail: map[string]any{"for": next, "idle_s": int(now.Sub(o.idleSince).Seconds())}})
		return true
	})
	if err != nil {
		b.mu.Lock()
		b.audit(audit.Entry{Kind: "idle_stop_failed", Agent: addr, Detail: map[string]any{"error": err.Error()}})
		b.mu.Unlock()
	}
	b.mu.Lock()
	a := b.agents[next]
	b.mu.Unlock()
	if a != nil {
		b.kick(a)
	}
}
