package broker

import (
	"fmt"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
)

// idle_timeout (PLAN §2 "Agent lifecycle"): off by default. When set, it
// stops an agent that has had nothing to do for that long, but only one
// agentyard started for a message (not by up, open or restart) that nobody
// has focused or typed into since. A touch lasts until the agent stops;
// resident agents are never idle-stopped.
//
// A subagent's is its main agent's subagent_idle_timeout, on by default, and
// it's stopped however it was started, since its next message brings it back
// with its conversation: not while its window is on screen, or has text you
// haven't sent.

// lookEvery is how often an idle_timeout candidate's focus is sampled.
const lookEvery = time.Second

// idleStopWhy is the stop reason ("by") of an idle stop.
const idleStopWhy = "idle_timeout"

// touch records that a person is at the agent's pane (focused it, or typed
// into it). It lasts until the agent is stopped. Callers hold mu.
func (b *Broker) touch(a *agent, how string) {
	now := b.clk.Now()
	a.lastHuman = now
	if a.touched {
		return
	}
	a.touched = true
	b.audit(audit.Entry{Kind: "touched", Agent: a.addr, Detail: map[string]any{"how": how}})
	if a.forMessage && a.policy().IdleTimeout > 0 && !isSub(a) {
		b.sink().Emit(progress.Event{Time: now, Agent: a.addr, Op: progress.OpState, Step: progress.StepIdle, Status: progress.Info,
			Msg:    fmt.Sprintf("you %s it, so idle_timeout (%s) no longer stops it; it runs until you stop it", touchWords[how], idleText(time.Duration(a.policy().IdleTimeout))),
			Detail: map[string]any{"how": how, "touched": true}})
	}
	b.persistLocked()
}

var touchWords = map[string]string{"focused": "focused", "typed": "typed into", "open": "opened"}

// Keys records that you typed in addr's own window, as the app or agentyard
// attach reports it (control.MethodKeys): you're active at its pane for
// Options.TypingQuiet, and keys with no Enter after them (ended false) are
// text left in its input box, which delivery won't type into. Keys typed
// while it's blocked answer its dialog, so they leave no text.
func (b *Broker) Keys(addr string, ended bool) {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil || a.block.ID == "" {
		b.mu.Unlock()
		return
	}
	now := b.clk.Now()
	a.lastKey = now
	blocked := a.m.State(now) == state.Blocked
	a.unsent = !ended && !blocked
	if blocked {
		a.m.Apply(state.Answered{At: now})
	}
	b.touch(a, "typed")
	b.mu.Unlock()
	b.kick(a)
}

// Touch is touch for the daemon: agentyard open on a running agent.
func (b *Broker) Touch(addr, how string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if a := b.agents[addr]; a != nil && a.block.ID != "" {
		b.touch(a, how)
	}
}

// idleCandidate reports whether idle_timeout applies to the agent now, and
// the timeout. Callers hold mu.
func (b *Broker) idleCandidate(a *agent) (time.Duration, bool) {
	p := a.policy()
	timeout := time.Duration(p.IdleTimeout)
	ok := timeout > 0 && a.block.ID != "" && !a.spawning && a.ready == nil &&
		(isSub(a) || a.forMessage && !a.touched && p.Lifecycle != "resident")
	return timeout, ok
}

func isSub(a *agent) bool { return a.worker == nil && config.SubOf(a.addr) != "" }

// busy reports whether the agent has anything to do: it isn't idle, or
// something waits to be typed into it, or a task it has or sent is open.
// Callers hold mu.
func (b *Broker) busy(a *agent, now time.Time) bool {
	return a.m.State(now) != state.Idle || b.hasWork(a) || isSub(a) && b.unsentIn(a, now)
}

// hasWork reports whether something waits to be typed into the agent, or a
// task it has or sent is open. Callers hold mu.
func (b *Broker) hasWork(a *agent) bool {
	if len(a.queue) > 0 || a.inflight != nil || a.current != "" || b.checking(a) {
		return true
	}
	for _, t := range b.tasks {
		if t.open() && (t.To == a.addr || t.From == a.addr) {
			return true
		}
	}
	return false
}

// idleCheck is one tick of idle_timeout for an agent: it samples whether
// a person has the agent focused, and stops the agent once it has been
// idle, with no open tasks, for the timeout. It also lifts a kill once
// the agent's turn has ended. Called without the lock.
func (b *Broker) idleCheck(a *agent) {
	b.mu.Lock()
	now := b.clk.Now()
	if a.killed != "" && a.m.StableIdle(now) {
		a.killed = "" // the killed turn is over
	}
	timeout, ok := b.idleCandidate(a)
	if isSub(a) && a.block.ID != "" && !a.spawning && a.ready == nil {
		ok = true // with no timeout too: it may be stopped for another (subroom.go)
	}
	if !ok {
		a.idleSince = time.Time{}
		b.mu.Unlock()
		return
	}
	busy := b.busy(a, now)
	if busy || a.idleSince.IsZero() {
		a.idleSince = now
	}
	due := !busy && timeout > 0 && now.Sub(a.idleSince) >= timeout
	if !due && now.Sub(a.lookedAt) < lookEvery {
		b.mu.Unlock()
		return
	}
	a.lookedAt = now
	blk, rex := a.block, b.rexOf(a)
	b.mu.Unlock()

	v, err := rex.View(b.ctx, blk.SessionID)

	b.mu.Lock()
	if a.block.ID != blk.ID {
		b.mu.Unlock()
		return
	}
	if err == nil && v.Watched(blk.ID) {
		b.touch(a, "focused")
		if isSub(a) {
			a.idleSince = b.clk.Now() // from when you leave it
		}
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()
	if due {
		b.clk.AfterFunc(0, func() { b.idleStop(a.addr, blk.ID) })
	}
}

// idleStop stops an agent for idle_timeout, if it's still the same
// untouched, idle agent with nothing to do.
func (b *Broker) idleStop(addr, block string) {
	err := b.stopIf(addr, idleStopWhy, func(a *agent) bool {
		timeout, ok := b.idleCandidate(a)
		now := b.clk.Now()
		if !ok || a.block.ID != block || b.busy(a, now) || a.idleSince.IsZero() || now.Sub(a.idleSince) < timeout {
			return false
		}
		a.idleFor = timeout
		b.audit(audit.Entry{Kind: "idle_stopped", Agent: a.addr, Detail: map[string]any{"idle_s": int(now.Sub(a.idleSince).Seconds()), "idle_timeout_s": int(timeout.Seconds())}})
		return true
	})
	if err != nil {
		b.mu.Lock()
		b.audit(audit.Entry{Kind: "idle_stop_failed", Agent: addr, Detail: map[string]any{"error": err.Error()}})
		b.mu.Unlock()
	}
}

// idleText is a timeout for people: "30 min", "90 s", "1h30m".
func idleText(d time.Duration) string {
	switch {
	case d >= time.Minute && d%time.Minute == 0 && d < 10*time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < time.Minute && d%time.Second == 0:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	}
	return d.String()
}
