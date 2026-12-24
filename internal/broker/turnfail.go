package broker

import (
	"time"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

// turnFailedAfter is how long an agent must stay in error before its task
// fails: a harness that tries again by itself is working by then.
const turnFailedAfter = 3 * time.Second

// turnFailed fails the task an agent is on once its turn has ended in
// error (its service refused it: a quota, a rate limit, a login; or the
// harness gave up): nothing goes on with it by itself, so its sender
// would wait for a reply that never comes. The reason is the harness's
// own word. It reports whether it did. Callers hold mu.
func (b *Broker) turnFailed(a *agent, l registry.Live, now time.Time) bool {
	t := b.tasks[a.current]
	if l.State != state.Error || l.StateReason != state.ReasonNone || t == nil || !t.open() {
		a.errSince = time.Time{}
		return false
	}
	if a.errSince.IsZero() {
		a.errSince = now
	}
	if now.Sub(a.errSince) < turnFailedAfter {
		return false
	}
	a.errSince = time.Time{}
	why := a.harnessErr
	if why == "" {
		why = "its window says why (agentyard open " + a.addr + ")"
	}
	b.failTask(t, a.addr+"'s turn failed: "+why)
	return true
}
