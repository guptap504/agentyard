package broker

import (
	"fmt"
	"slices"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// A subagent with instances (config.Subagent.Instances) works on several
// tasks at once. Each instance is an agent here as any subagent: web/report is
// the first, then web/report#2 and so on. Tasks are sent to the first, and
// wait in its queue until an instance is free (shareOut), which then has the
// task as its own (Task.To). Each task begins a new conversation: an instance
// that runs with an older one has its harness started again for it (renew).

// shares reports whether a is the first instance of several. Callers hold mu.
func (b *Broker) shares(a *agent) bool {
	p := a.policy()
	return a.worker == nil && !a.removed && p != nil && p.Instances > 1
}

// oneOfSeveral reports whether a is one of several instances. Callers hold mu.
func (b *Broker) oneOfSeveral(a *agent) bool {
	return b.shares(a) || a.worker == nil && config.FirstOf(a.addr) != a.addr
}

// instances are a and its further instances, in order. Callers hold mu.
func (b *Broker) instances(a *agent) []*agent {
	out := []*agent{a}
	for _, o := range b.crew(a) {
		if config.FirstOf(o.addr) == a.addr {
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(x, y *agent) int { return config.Instance(x.addr) - config.Instance(y.addr) })
	return out
}

// shared: it waits in the first instance's queue for one that's free.
func (d *delivery) shared() bool {
	return d.kind == kindTask && d.task != nil && !d.own && d.task.Status != wire.TaskAwaitingApproval
}

const (
	renewWhy      = "renew"      // the stop reason of an instance that begins a new conversation
	instancesHeld = "instances|" // begins delivery.heldWhy
)

// shareOut gives the tasks that wait at a to the instances that are free.
// Callers hold mu.
func (b *Broker) shareOut(a *agent, now time.Time) {
	for i := 0; i < len(a.queue); i++ {
		d := a.queue[i]
		if !d.shared() || b.pausedFor(d) {
			continue
		}
		if obsolete(d) {
			d.own = true // dropped there
			continue
		}
		c := b.freeInstance(a, d, now)
		if c == nil && d.forced {
			c = a // typed in between, as you ask
		}
		if c != nil && c.block.ID == "" && b.waitsForRoom(c, d, now) {
			return
		}
		if c == nil {
			n := a.policy().Instances
			why := fmt.Sprintf("its %d instances are at work: it starts when one of them is done", n)
			if key := instancesHeld + why; d.heldWhy != key {
				d.heldWhy, d.heldSince, d.heldShown = key, now, true
				b.taskEvent(a.addr, d.task, progress.StepTaskQueued, progress.Info, fmt.Sprintf("%s from %s queued: %s", d.task.ID, d.task.From, why),
					map[string]any{"reason": "instances", "instances": n, "position": a.position(d)}, 0)
			}
			return // those behind it wait too
		}
		d.own, d.heldWhy, d.heldShown, c.roomSince = true, "", false, time.Time{}
		if c == a {
			continue
		}
		a.queue = slices.Delete(a.queue, i, i+1)
		i--
		d.task.To, d.task.Updated = c.addr, now
		c.queue = append(c.queue, d)
		b.audit(audit.Entry{Kind: "instance_given", Agent: c.addr, Task: d.task.ID, Trace: d.task.Trace})
		b.kick(c)
	}
	// Its own first: what's shared doesn't hold those up.
	slices.SortStableFunc(a.queue, func(x, y *delivery) int {
		switch sx, sy := x.shared(), y.shared(); {
		case sx == sy:
			return 0
		case sx:
			return 1
		}
		return -1
	})
}

// freeInstance is the instance of a that takes d, or nil while all have work.
// One that runs and is done goes before one that's stopped, which would take
// more memory; but one you've been at keeps its conversation as long as
// another will do, and goes only once you're away. Callers hold mu.
func (b *Broker) freeInstance(a *agent, d *delivery, now time.Time) *agent {
	var stopped, seen *agent
	for _, c := range b.instances(a) {
		if c.removed || c.renew || c.spawning || c.taken || c.waiting || c.relaunch || b.hasOwnWork(c) {
			continue
		}
		if c.block.ID == "" {
			if stopped == nil && !c.exiting && b.mayStart(c, now) {
				stopped = c
			}
			continue
		}
		if c.ready != nil || !c.m.StableIdle(now) || b.unsentIn(c, now) {
			continue
		}
		switch {
		case !c.touched || !c.used:
			return c
		case seen == nil && (d.forced || now.Sub(later(c.lastHuman, c.lastKey)) >= b.cfg.Options.DeferQuiet):
			seen = c
		}
	}
	if stopped == nil {
		return seen
	}
	return stopped
}

// hasOwnWork is hasWork of an instance alone: not what waits at the first for
// any of them. Callers hold mu.
func (b *Broker) hasOwnWork(c *agent) bool {
	if c.inflight != nil || c.current != "" || b.checking(c) || slices.ContainsFunc(c.queue, func(d *delivery) bool { return !d.shared() && !obsolete(d) }) {
		return true
	}
	for _, t := range b.tasks {
		if t.open() && (t.From == c.addr || t.To == c.addr && !slices.ContainsFunc(c.queue, func(d *delivery) bool { return d.task == t })) {
			return true
		}
	}
	return false
}

// renews reports whether a has to begin a new conversation for d, and has it
// do so. Callers hold mu.
func (b *Broker) renews(a *agent, d *delivery, now time.Time) bool {
	if d == nil || d.kind != kindTask || d.here || d.redeliver || a.block.ID == "" || !a.used || !b.oneOfSeveral(a) {
		return false
	}
	if d.forced && !a.m.StableIdle(now) {
		return false // you want it in at once, and it's in the middle of something
	}
	a.renew = true
	b.clk.AfterFunc(0, func() {
		err := b.restart(a.addr, renewWhy, func(a *agent) bool { return a.renew && a.block.ID != "" && a.inflight == nil })
		b.mu.Lock()
		if a.block.ID != "" {
			a.renew, d.here = false, true // it has the conversation it had
		}
		if err != nil {
			b.audit(audit.Entry{Kind: "renew_failed", Agent: a.addr, Task: d.taskID(), Detail: map[string]any{"error": err.Error()}})
		}
		b.mu.Unlock()
		b.kick(a)
	})
	return true
}

// keepShared are the tasks that wait at a for any of its instances, which go
// on without this one: how it stopped says so. Callers hold mu.
func (b *Broker) keepShared(a *agent, how string) []*delivery {
	if !b.shares(a) || !a.alone && (how == "user" || how == "down" || how == "removed" || how == "session_closed" || how == "vanished") {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(a.queue), func(d *delivery) bool { return !d.shared() })
}

// giveBack has the tasks that a hasn't begun wait at the first instance again:
// a was taken out of mesh.yaml. Callers hold mu.
func (b *Broker) giveBack(a *agent) {
	first := b.agents[config.FirstOf(a.addr)]
	if first == nil || first == a || first.removed {
		return
	}
	a.queue = slices.DeleteFunc(a.queue, func(d *delivery) bool {
		if d.kind != kindTask || !d.task.open() || d.task.Status != wire.TaskSubmitted {
			return false
		}
		d.own, d.here, d.task.To = false, false, first.addr
		first.queue = append(first.queue, d)
		return true
	})
	b.kick(first)
}

// awaits is how many of its subagents (or for a subagent, of the others it's
// with) have a task of a's that's still open, each instance at work counting,
// and not how many tasks: several may wait at one. Callers hold mu.
func (b *Broker) awaits(a *agent) int {
	on := map[string]bool{}
	for _, t := range b.tasks {
		if t.From == a.addr && t.open() && config.MainOf(t.To) == config.MainOf(a.addr) {
			on[t.To] = true
		}
	}
	return len(on)
}

// upInstances are the further instances of the subagent a that run or have
// work. Callers hold mu.
func (b *Broker) upInstances(a *agent) []*agent {
	if config.SubOf(a.addr) == "" || config.FirstOf(a.addr) != a.addr {
		return nil
	}
	return slices.DeleteFunc(b.instances(a)[1:], func(o *agent) bool {
		return b.stoppedNow(o, b.clk.Now()) && !o.relaunch && len(o.queue) == 0
	})
}
