package broker

// rex: vm (PLAN §5 "Tabs run in the VM", P8): the project's Rex session
// lives on a Rex server inside its VM, the machine's workload, reached
// through smolvm --expose-socket at ~/.agentyard/rex/<project>.sock. The
// broker keeps one Rex driver and one server-level subscription per VM
// server.
//
// Recovery differs from rex: host:
//   - a VM stop takes the server with it: the server stream ends ("server
//     went away") and no child_exited comes. The broker confirms with
//     smolvm that the VM is down, then treats it as the harness exiting;
//   - a server restart inside a running VM is seen as a new instance_id,
//     as on the host: relaunch with --continue;
//   - a server that dies while the VM keeps running isn't restarted by
//     anything, so the next start stops and starts the VM (the workload
//     comes back with it);
//   - the agent block a stop cut off comes back as a plain shell at the
//     next VM start (the session lives on the instance disk); the next
//     start closes it.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// vmServerWait is how long a start waits for the in-VM Rex server to
// answer after the VM starts (P8: about 100 ms), polling every
// vmServerPoll; vmServerRecheck is how long a server that stopped
// answering in a running VM gets before it counts as dead. Real time,
// not the broker's clock: these are waits on the outside world.
var (
	vmServerWait    = 20 * time.Second
	vmServerPoll    = 100 * time.Millisecond
	vmServerRecheck = 2 * time.Second
)

// connectVMRex makes sure the agent has a driver for its VM's Rex server,
// that the server answers, and that its server-level events are followed.
// It's called after the VM step of a rex: vm start. Called without the
// lock.
func (b *Broker) connectVMRex(ctx context.Context, a *agent, p *spec.Plan, rep *progress.Reporter) error {
	if b.cfg.VMRex == nil {
		return fmt.Errorf("rex: vm: this daemon can't reach Rex servers inside VMs")
	}
	b.mu.Lock()
	rex := a.vmRex
	if rex == nil {
		rex = b.cfg.VMRex(p.Rex.Server)
		a.vmRex = rex
	}
	old := a.stopVMWatch
	a.stopVMWatch = nil
	b.mu.Unlock()
	if old != nil {
		old() // a fresh subscription: the old one may be about to report this start as a restart
	}
	var inst string
	var err error
	for i := 0; ; i++ {
		if inst, err = rex.Instance(ctx); err == nil {
			break
		}
		if time.Duration(i)*vmServerPoll >= vmServerWait || ctx.Err() != nil {
			return fmt.Errorf("the Rex server in %s didn't answer on %s within %s: %w", p.Instance.Name, p.Rex.Server, vmServerWait, err)
		}
		time.Sleep(vmServerPoll)
	}
	stop, err := rex.WatchServer(b.ctx, func(ev driver.Event) { b.onVMServerEvent(a, rex, ev) })
	if err != nil {
		return fmt.Errorf("rex: vm: following the server in %s: %w", p.Instance.Name, err)
	}
	b.mu.Lock()
	a.stopVMWatch = stop
	cut := a.cutOff
	a.cutOff = driver.Block{}
	b.mu.Unlock()
	rep.Info(progress.StepRex, "the session lives on the Rex server in "+p.Instance.Name+" ("+p.Rex.Server+")", map[string]any{"server": p.Rex.Server, "instance": inst})
	if cut.ID != "" {
		// The agent block a VM stop cut off came back as a plain shell.
		if err := rex.CloseBlock(ctx, cut.SessionID, cut.ID); err != nil {
			b.mu.Lock()
			b.audit(audit.Entry{Kind: "rex_close_failed", Agent: a.addr, Detail: map[string]any{"block": cut.ID, "error": err.Error()}})
			b.mu.Unlock()
		}
	}
	return nil
}

// ensureRexDir makes the dir the VM's Rex socket is exposed in (0700:
// the socket gives full control of the session).
func ensureRexDir(dir string) error {
	return os.MkdirAll(filepath.Join(dir, "rex"), 0o700)
}

// onVMServerEvent handles one VM server's server-level events.
func (b *Broker) onVMServerEvent(a *agent, rex driver.Rex, ev driver.Event) {
	b.mu.Lock()
	if a.vmRex != rex || b.closed {
		b.mu.Unlock()
		return
	}
	switch ev.Kind {
	case driver.EventSessionCreated:
		resub := ev.Label == a.spec.RexSession() && a.watching != ev.SessionID
		b.mu.Unlock()
		if resub {
			b.watch(a, ev.SessionID)
		}
		return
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
		a.watching = ""
		stale := a.block
		if stale.ID != "" {
			a.relaunch, a.op = true, progress.OpRecover
			b.exited(a)
			b.note(a.addr, progress.OpRecover, progress.StepRecover, "the Rex server in its VM restarted, which ended the harness: relaunching it to continue its conversation", nil)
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
			b.clk.AfterFunc(0, func() { b.vmServerGone(a, rex) })
		}
		return
	}
	b.mu.Unlock()
}

// vmServerGone runs when a running agent's VM server stops answering:
// either its VM stopped (the harness went with it, and no child_exited
// came), or the server died with the VM up. Called without the lock.
func (b *Broker) vmServerGone(a *agent, rex driver.Rex) {
	b.mu.Lock()
	vm := vmName(a.spec)
	b.mu.Unlock()
	m, err := b.cfg.VM.Machine(b.ctx, vm)
	if err != nil {
		return
	}
	if m.Running {
		// The server may be restarting (a new instance follows), or it died
		// with the VM up: look again shortly.
		time.Sleep(vmServerRecheck)
		if _, err := rex.Instance(b.ctx); err == nil {
			return
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if a.vmRex != rex || a.block.ID == "" {
		return
	}
	blk := a.block
	why := "its VM stopped"
	if m.Running {
		// Nothing restarts a dead workload: the next start stops and starts
		// the VM, which runs it again.
		why = "the Rex server in its VM died (the VM is still up; the next start restarts the VM)"
		a.restartVM = true
	}
	b.note(a.addr, progress.OpRecover, progress.StepRecover, why+", which ended the harness", map[string]any{"vm": vm, "vm_running": m.Running})
	b.exited(a)
	a.cutOff = blk
	b.persistLocked()
}
