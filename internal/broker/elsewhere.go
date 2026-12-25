package broker

// Agents on another Rex server (PLAN §5 "agentyard's own Rex server"):
// agentyard runs its agents on a Rex server of its own, but an older
// agentyard ran them on your default server, and some may still run there
// when the daemon that has its own server starts. Those are never stopped,
// closed or started a second time: the broker follows each one on the
// server it runs on, as it did before (tasks, tabs, stop, restart,
// status), and records that server with it. Its next start, whatever
// starts it, is on the daemon's own server. The same goes for a block
// recorded on any server other than the daemon's (say $AGENTYARD_REX_SERVER
// changed between two daemons).
//
// Recovery on that server:
//   - its session removed: a stop, as on the daemon's server;
//   - the server restarted (a new instance): the block is a plain shell
//     now; it's closed and the harness relaunched to continue its
//     conversation, on the daemon's server;
//   - the server stopped answering: once its process is gone (the harness
//     went with it), the harness is relaunched the same way. A server that
//     runs without answering is waited for: the harness may still run.

import (
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
)

// Servers says where recorded blocks are.
type Servers struct {
	// Own is the address of Config.Rex, recorded with each block started
	// on it.
	Own string
	// Named says somebody named Own (-S, $AGENTYARD_REX_SERVER), so that it
	// may hold sessions that aren't agentyard's.
	Named bool
	// Unrecorded is where a block whose record names no server is: a
	// daemon older than agentyard's own server started it on your default
	// server (""), or on Own when the daemon is told which server to use.
	Unrecorded string
	// Dial makes the driver for another server ("": your default one).
	Dial func(addr string) driver.Rex
}

// otherServer says where a recorded block is when it's not on the
// daemon's server: its address, and true.
func (b *Broker) otherServer(rec agentRecord) (string, bool) {
	sv := b.cfg.Servers
	if sv == nil || sv.Dial == nil {
		return "", false
	}
	addr := rec.Server
	if addr == "" {
		addr = sv.Unrecorded
	}
	if addr == sv.Own {
		return "", false
	}
	return addr, true
}

// serverOfLocked is the server to record with the agent's block: "" under
// rex: vm (its VM's, by its name), the other server it's followed on, else
// the daemon's. Callers hold mu.
func (b *Broker) serverOfLocked(a *agent) string {
	switch {
	case a.vmRex != nil || a.spec.RexInVM():
		return ""
	case a.otherRex != nil:
		return a.otherAddr
	case b.cfg.Servers != nil:
		return b.cfg.Servers.Own
	}
	return ""
}

// serverName is how a server is named to people.
func serverName(addr string) string {
	if addr == "" {
		return "your default Rex server"
	}
	return "the Rex server at " + addr
}

// Elsewhere is every agent still running on another server than the
// daemon's: agent → server ("" your default one).
func (b *Broker) Elsewhere() map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out map[string]string
	for addr, a := range b.agents {
		if a.otherRex != nil && a.block.ID != "" {
			if out == nil {
				out = map[string]string{}
			}
			out[addr] = a.otherAddr
		}
	}
	return out
}

// ServerOf says which server the agent's session is on when it's another
// than the daemon's (not rex: vm's): its address ("" your default one),
// and true.
func (b *Broker) ServerOf(addr string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[addr]
	if a == nil || a.otherRex == nil {
		return "", false
	}
	return a.otherAddr, true
}

// followOther follows an adopted agent's block on the other server it
// runs on: that server's events. Called without the lock.
func (b *Broker) followOther(a *agent, rex driver.Rex) {
	stop, err := rex.WatchServer(b.ctx, func(ev driver.Event) { b.onOtherServerEvent(a, rex, ev) })
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		b.audit(audit.Entry{Kind: "rex_watch_failed", Agent: a.addr, Detail: map[string]any{"server": a.otherAddr, "error": err.Error()}})
		return
	}
	if a.otherRex != rex {
		stop() // it moved on already
		return
	}
	a.stopOtherWatch = stop
}

// leaveOther stops following the other server, before a start on the
// daemon's: it returns the subscriptions to end. Callers hold mu.
func (b *Broker) leaveOther(a *agent) (moved bool, from string, unwatch []func()) {
	if a.otherRex == nil {
		return false, "", nil
	}
	from = a.otherAddr
	unwatch = []func(){a.stopOtherWatch}
	a.otherRex, a.otherAddr, a.stopOtherWatch = nil, "", nil
	return true, from, unwatch
}

// onOtherServerEvent handles the other server's server-level events.
func (b *Broker) onOtherServerEvent(a *agent, rex driver.Rex, ev driver.Event) {
	b.mu.Lock()
	if a.otherRex != rex || b.closed {
		b.mu.Unlock()
		return
	}
	switch ev.Kind {
	case driver.EventSessionRemoved:
		kick := false
		if a.block.ID != "" && a.block.SessionID == ev.SessionID {
			b.userStopped(a, "session_closed")
			kick = true
		}
		if a.watching == ev.SessionID {
			a.watching = ""
		}
		b.mu.Unlock()
		if kick {
			b.kick(a)
		}
		return
	case driver.EventServerRestarted:
		stale := a.block
		if stale.ID != "" {
			a.watching = ""
			a.relaunch, a.op = true, progress.OpRecover
			b.exited(a)
			b.note(a.addr, progress.OpRecover, progress.StepRecover, serverName(a.otherAddr)+" it ran on restarted, which ended the harness: relaunching it on agentyard's own Rex server to continue its conversation", map[string]any{"server": a.otherAddr})
		}
		b.mu.Unlock()
		if stale.ID != "" {
			_ = rex.CloseBlock(b.ctx, stale.SessionID, stale.ID) // a plain shell now
			b.kick(a)
		}
		return
	case driver.EventServerGone:
		running := a.block.ID != ""
		b.mu.Unlock()
		if running {
			b.clk.AfterFunc(0, func() { b.otherServerGone(a, rex) })
		}
		return
	}
	b.mu.Unlock()
}

// otherServerGone runs when the other server a running agent is on stops
// answering. Its harness went with it only if the server's process is
// gone; one that runs without answering may still hold it, and a second
// harness on the same conversation must never start. Called without the
// lock.
func (b *Broker) otherServerGone(a *agent, rex driver.Rex) {
	time.Sleep(vmServerRecheck) // a restart answers again shortly, as a new instance
	if _, err := rex.Instance(b.ctx); err == nil {
		return
	}
	dead := false
	if p, ok := rex.(driver.ServerProcess); ok {
		dead = p.ServerDead()
	}
	b.mu.Lock()
	if a.otherRex != rex || a.block.ID == "" {
		b.mu.Unlock()
		return
	}
	if !dead {
		b.note(a.addr, progress.OpRecover, progress.StepRecover, serverName(a.otherAddr)+" it runs on stopped answering, but still runs: waiting for it (its harness may still run there)", map[string]any{"server": a.otherAddr})
		b.mu.Unlock()
		return
	}
	a.relaunch, a.op = true, progress.OpRecover
	b.exited(a)
	b.note(a.addr, progress.OpRecover, progress.StepRecover, serverName(a.otherAddr)+" it ran on stopped, which ended the harness: relaunching it on agentyard's own Rex server to continue its conversation", map[string]any{"server": a.otherAddr})
	b.persistLocked()
	b.mu.Unlock()
	b.kick(a)
}
