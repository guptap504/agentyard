package broker

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
)

// Room for a subagent that a message starts. Each is a coding agent, with a
// few hundred MB: while this computer is short of memory, or as many run as
// max_running_subagents lets (no limit unless it's set), a message for one
// more waits until one of them is done. One that has nothing to do is stopped
// for it, as its next message brings it back. What you start yourself, and a
// message you send now, doesn't wait.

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
	if !isSub(a) || d.forced {
		return false
	}
	most := a.policy().SubsUp
	r := b.roomAmong(b.crew(a), a, now)
	why, detail := "", map[string]any{"reason": "subagents", "max_running_subagents": most}
	switch {
	case most > 0 && r.up+r.ahead >= most && most == 1:
		why = "1 subagent runs at a time (max_running_subagents): it starts when that's done"
	case most > 0 && r.up+r.ahead >= most:
		why = fmt.Sprintf("%d subagents run at once (max_running_subagents): it starts when one of them is done", most)
	default:
		// Of every agent's here. With none to wait for it starts anyway: what
		// has the memory may never give it back. Once there's some again they
		// start one after the other, as each takes a while to have its share.
		r = b.roomAmong(b.agentList(), a, now)
		waited := strings.HasPrefix(d.heldWhy, roomHeld+lowMemory)
		if r.up == 0 || !b.lowMemory() && !(waited && (r.ahead > 0 || r.starting > 0)) {
			return false
		}
		why, detail = lowMemory+": it starts when there's room, or another subagent is done", map[string]any{"reason": "memory"}
	}
	if a.roomSince.IsZero() {
		a.roomSince = now
	}
	if r.free != nil && r.ahead == 0 {
		addr, block := r.free.addr, r.free.block.ID
		b.clk.AfterFunc(0, func() { b.makeRoom(addr, block, a.addr) })
	}
	if key := roomHeld + why; d.heldWhy != key {
		d.heldWhy, d.heldSince, d.heldShown = key, now, true
		if d.kind == kindTask && d.task != nil {
			detail[progress.DetailState], detail["position"] = string(state.Stopped), b.agents[d.task.To].position(d)
			b.taskEvent(a.addr, d.task, progress.StepTaskQueued, progress.Info, fmt.Sprintf("%s from %s queued: %s", d.task.ID, d.task.From, why), detail, 0)
		}
	}
	return true
}

// lowMemory begins why a subagent waits for memory.
const lowMemory = "this computer is short of memory"

func (b *Broker) lowMemory() bool { return b.cfg.LowMemory != nil && b.cfg.LowMemory() }

// room is how the subagents stand that a start of one more has to do with:
// how many run, how many of those are still starting, how many waited before
// it, and one that may be stopped for it.
type room struct {
	up, starting, ahead int
	free                *agent
}

// roomAmong is the room that a has among as. Callers hold mu.
func (b *Broker) roomAmong(as []*agent, a *agent, now time.Time) (r room) {
	for _, o := range as {
		if o == a || !isSub(o) {
			continue
		}
		if o.block.ID == "" && !o.spawning && !o.taken {
			if b.inLine(o) && (a.roomSince.IsZero() || o.roomSince.Before(a.roomSince)) {
				r.ahead++
			}
			continue
		}
		if b.stuck(o, now) {
			continue
		}
		r.up++
		if o.spawning || o.taken || o.ready != nil {
			r.starting++
		} else if !b.busy(o, now) && !o.renew && !o.idleSince.IsZero() && now.Sub(o.idleSince) >= roomAfter && (r.free == nil || o.idleSince.Before(r.free.idleSince)) {
			r.free = o
		}
	}
	return r
}

// inLine: it waits for room. Callers hold mu.
func (b *Broker) inLine(a *agent) bool {
	if a.roomSince.IsZero() {
		return false
	}
	q := a.queue
	if f := b.agents[config.FirstOf(a.addr)]; len(q) == 0 && f != nil { // its task waits there
		q = f.queue
	}
	return slices.ContainsFunc(q, func(d *delivery) bool { return strings.HasPrefix(d.heldWhy, roomHeld) })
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
	a, first := b.agents[next], b.agents[config.FirstOf(next)]
	b.mu.Unlock()
	for _, o := range []*agent{a, first} {
		if o != nil {
			b.kick(o)
		}
	}
}
