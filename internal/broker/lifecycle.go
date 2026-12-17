package broker

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/smolmesh/smolmesh/internal/audit"
	"github.com/smolmesh/smolmesh/internal/driver"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/state"
	"github.com/smolmesh/smolmesh/internal/wire"
)

// stoppedByUser is what a stopped agent's open tasks fail with.
const stoppedByUser = "stopped by user"

// Stop stops an agent explicitly (smolmesh stop): its open tasks fail back
// to their senders as "stopped by user", its agent block is closed and its
// VM stopped. Nothing restarts it except Up, Restart or a new task.
func (b *Broker) Stop(addr string) error {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return fmt.Errorf("no local agent %s", addr)
	}
	blk := a.block
	b.userStopped(a, "user") // first, so the close's block_closed is no longer the agent's
	vm := vmName(a.spec)
	b.mu.Unlock()
	var errs []error
	if blk.ID != "" {
		errs = append(errs, b.cfg.Rex.CloseBlock(b.ctx, blk.SessionID, blk.ID))
	}
	errs = append(errs, b.stopVM(vm))
	b.publish()
	return errors.Join(errs...)
}

// Down stops every local agent (smolmesh down, the only bulk stop).
func (b *Broker) Down() error {
	b.mu.Lock()
	agents := b.agentList()
	b.mu.Unlock()
	var errs []error
	for _, a := range agents {
		if err := b.Stop(a.addr); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.addr, err))
		}
	}
	return errors.Join(errs...)
}

// Restart stops an agent's harness and VM and starts it again from its spec
// with --continue (smolmesh restart, to pick up spec changes). No task
// fails: the turn that was cut off is re-delivered, as in recovery.
func (b *Broker) Restart(addr string) error {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return fmt.Errorf("no local agent %s", addr)
	}
	if a.spawning {
		b.mu.Unlock()
		return fmt.Errorf("%s is starting; try again once it's up", addr)
	}
	blk := a.block
	rep := progress.NewReporter(b.sink(), addr, progress.OpRestart, b.clk.Now)
	a.relaunch, a.op = true, progress.OpRestart // set first: exited leaves the relaunch to us
	if blk.ID != "" {
		b.exited(a) // re-delivers the cut-off turn; the close is no longer the agent's
	}
	a.spawning = true // no pump starts it until the VM is down
	vm := vmName(a.spec)
	rep.Start(progress.StepStop, "stopping its harness and VM, to start again from the spec with --continue", map[string]any{"vm": vm})
	b.mu.Unlock()
	var errs []error
	if blk.ID != "" {
		errs = append(errs, b.cfg.Rex.CloseBlock(b.ctx, blk.SessionID, blk.ID))
	}
	errs = append(errs, b.stopVM(vm))
	b.mu.Lock()
	if err := errors.Join(errs...); err != nil {
		rep.Info(progress.StepStop, "stopping didn't go cleanly ("+err.Error()+"); starting it anyway", nil)
	} else {
		rep.OK(progress.StepStop, "stopped", nil)
	}
	a.rep, a.op = rep, progress.OpRestart
	a.spawning, a.relaunch, a.retryAfter, a.stoppedByUser = false, true, b.clk.Now(), false
	a.m.Apply(state.ChildExited{At: b.clk.Now()})
	b.audit(audit.Entry{Kind: "restarted", Agent: addr})
	b.mu.Unlock()
	b.kick(a)
	return errors.Join(errs...)
}

func (b *Broker) stopVM(name string) error {
	m, err := b.cfg.VM.Machine(b.ctx, name)
	if err != nil || !m.Exists || !m.Running {
		return err
	}
	return b.cfg.VM.Stop(b.ctx, name)
}

// userStopped records that a person stopped the agent: smolmesh stop, its
// window closed, or /exit in its pane. Its open tasks fail back to their
// senders, replies waiting to be typed into it are kept for
// a2a_check_inbox only, and nothing respawns it. Callers hold mu.
func (b *Broker) userStopped(a *agent, how string) {
	now := b.clk.Now()
	a.m.Apply(state.ChildExited{At: now})
	if a.block.ID != "" {
		delete(b.byBlock, a.block.ID)
	}
	if d := a.inflight; d != nil && d.confirm != nil {
		d.confirm.Stop()
	}
	a.block, a.badge, a.samples, a.tty, a.exiting = driver.Block{}, "", nil, "", false
	a.inflight, a.turn, a.relaunch, a.current = nil, nil, false, ""
	a.op, a.rep = "", nil
	if rep := a.ready; rep != nil {
		a.ready = nil
		rep.FinalFail(progress.StepReady, "stopped ("+how+") before it was ready", "", map[string]any{progress.DetailState: string(state.Stopped)})
	}
	// Replies stay queued, held until it's started again (a2a_check_inbox
	// has them meanwhile); new tasks, cancels and briefs go.
	a.queue = slices.DeleteFunc(a.queue, func(d *delivery) bool { return d.kind != kindReply })
	a.stoppedByUser = true
	var failed []string
	for _, t := range b.sortedTasks() {
		if t.To == a.addr && t.open() {
			b.failTask(t, stoppedByUser)
			failed = append(failed, t.ID)
		}
	}
	b.audit(audit.Entry{Kind: "stopped", Agent: a.addr, Detail: map[string]any{"by": how, "failed": failed}})
	if how != "user" {
		// The window is gone or Claude exited, but the VM is still up.
		vm := vmName(a.spec)
		b.clk.AfterFunc(0, func() { _ = b.stopVM(vm) })
	}
	b.persistLocked()
}

// SpawnAttempt is how many starts the agent has had since the broker
// started, whether one is running, and why the last one failed ("" if it
// didn't, or a later one succeeded).
func (b *Broker) SpawnAttempt(addr string) (n int, spawning bool, failure string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[addr]
	if a == nil {
		return 0, false, ""
	}
	if strings.HasPrefix(a.failure, startFailed) {
		failure = a.failure
	}
	return a.spawns, a.spawning, failure
}

// AgentBlock is the agent's current Rex block (for smolmesh open).
func (b *Broker) AgentBlock(addr string) (driver.Block, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[addr]
	if a == nil || a.block.ID == "" {
		return driver.Block{}, false
	}
	return a.block, true
}

// SetNotice sets a mesh-wide notice, shown as an error badge on every
// running agent that has no other badge: e.g. the host login is about to
// expire and nothing refreshed it (§11 decision 6). "" clears it.
func (b *Broker) SetNotice(msg string) {
	b.mu.Lock()
	if b.notice == msg {
		b.mu.Unlock()
		return
	}
	b.notice = msg
	b.audit(audit.Entry{Kind: "notice", Detail: map[string]any{"msg": msg}})
	agents := b.agentList()
	b.mu.Unlock()
	for _, a := range agents {
		b.kick(a)
	}
}

// replyPending reports whether the task's reply still has to reach its
// sender. Callers hold mu.
func replyPending(t *Task) bool {
	return !t.open() && !t.seen && t.Status != wire.TaskCanceled
}
