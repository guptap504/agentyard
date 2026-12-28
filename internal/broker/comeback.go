package broker

// Agents come back by themselves: one that ran when the computer went down,
// or when the Rex server it ran on died, is started again and continues its
// conversation, as soon as a daemon runs. One you stopped, or that
// idle_timeout stopped, stays stopped: so does one that ended by itself
// well before.
//
// What tells a computer (or Rex server) that went down from a window you
// closed while the daemon was away is the Rex server's instance: a new one
// means that everything in the old one ended with it.

import (
	"time"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
)

// startsAtOnce is how many agents may be starting when another comes back by
// itself: all of them at once is more than a small machine has memory for.
// A start you ask for doesn't wait.
const startsAtOnce = 2

// endedWith is how shortly before the daemon an agent's harness may have
// ended to count as ended with the computer: one that shuts down in order
// ends the programs in any order.
const endedWith = 15 * time.Second

// comeBack has a started again, continuing its conversation, once it's its
// turn (waitsTurn). Callers hold mu.
func (a *agent) comeBack() {
	a.relaunch, a.op, a.waiting = true, progress.OpRecover, true
}

// ranUnder is the instance of the daemon's Rex server that a runs under, or
// ran under until just now ("": it's stopped). Callers hold mu.
func (b *Broker) ranUnder(a *agent) string {
	if a.block.ID != "" || a.ended && b.clk.Now().Sub(a.endedAt) < endedWith {
		return b.instance
	}
	return ""
}

// waitsTurn reports whether a, about to start with d (nil: nothing), comes
// back by itself while enough others are starting: the next tick looks
// again. Callers hold mu.
func (b *Broker) waitsTurn(a *agent, d *delivery, now time.Time) bool {
	byItself := a.relaunch && (a.op == progress.OpRecover || a.op == "") || d != nil && d.redeliver
	if !byItself || a.worker != nil { // workers have their own limit
		return false
	}
	n := 0
	for _, x := range b.agents {
		// One that waits for you, at a question or a sign-in, holds up nobody.
		if x != a && (x.spawning || x.taken || x.block.ID != "" && !x.asks && !x.atSignIn && x.m.State(now) == state.Starting) {
			n++
		}
	}
	return n >= startsAtOnce
}
