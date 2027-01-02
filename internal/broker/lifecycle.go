package broker

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// stoppedByUser is what a stopped agent's open tasks fail with.
const stoppedByUser = "stopped by user"

// Stop stops an agent explicitly (agentyard stop): its open tasks fail back
// to their senders as "stopped by user", its agent block is closed and its
// VM stopped, and a Rex session that this leaves with no windows is
// destroyed. Nothing restarts it except Up, Restart or a new task. Its
// subagents are stopped with it; stopping one of those stops only that one,
// with all its instances, or just one of those: web/report#2, or web/report#1
// for the first.
func (b *Broker) Stop(addr string) error {
	addr, alone := config.IsOnlyFirst(addr)
	b.mu.Lock()
	a := b.agents[addr]
	worker := a != nil && a.worker != nil
	var subs []*agent
	if a != nil && alone {
		a.alone = b.shares(a)
	} else if a != nil {
		subs = b.upInstances(a)
	}
	if a != nil && config.SubOf(addr) == "" {
		for _, o := range b.crew(a) {
			if !b.stoppedNow(o, b.clk.Now()) || o.relaunch || len(o.queue) > 0 {
				subs = append(subs, o)
			}
		}
	}
	b.mu.Unlock()
	if worker {
		return b.Discard(addr) // stopping a worker discards it
	}
	var errs []error
	if len(subs) > 0 && config.SubOf(addr) != "" { // what waits with it mustn't go to one of them
		errs, addr, subs = append(errs, b.stopAs(addr, "user")), subs[len(subs)-1].addr, subs[:len(subs)-1]
	}
	for _, o := range subs {
		errs = append(errs, b.stopAs(o.addr, "user"))
	}
	return errors.Join(append(errs, b.stopAs(addr, "user"))...)
}

func (b *Broker) stopAs(addr, how string) error { return b.stopIf(addr, how, nil) }

// stopIf is stopAs, if ok (called with the lock held) still says so.
func (b *Broker) stopIf(addr, how string, ok func(*agent) bool) error {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return fmt.Errorf("no local agent %s", addr)
	}
	if ok != nil && !ok(a) {
		b.mu.Unlock()
		return nil
	}
	if b.cancelStart(a, how) {
		return nil // the start ends, then afterCancel stops it
	}
	blk := a.block
	session := blk.SessionID
	if session == "" {
		session = a.watching
	}
	snap, keep := b.snapLocked(a) // its tabs as they are, to reopen at its next start
	b.userStopped(a, how)         // first, so the close's block_closed is no longer the agent's
	a.deadLaunch = driver.Block{} // seen: finishStop closes it
	vm := vmName(a.spec)
	rex := b.rexOf(a)
	b.mu.Unlock()
	if keep {
		b.keepTabs(a, snap)
	}
	var errs []error
	if blk.ID != "" {
		if err := rex.CloseBlock(b.ctx, blk.SessionID, blk.ID); err != nil {
			errs = append(errs, err)
			b.mu.Lock()
			b.audit(audit.Entry{Kind: "rex_close_failed", Agent: addr, Detail: map[string]any{"block": blk.ID, "error": err.Error()}})
			b.mu.Unlock()
		}
	}
	errs = append(errs, b.finishStop(addr, vm, session))
	b.publish()
	return errors.Join(errs...)
}

// Down stops every local agent (agentyard down, the only bulk stop).
func (b *Broker) Down() error {
	b.mu.Lock()
	agents := b.agentList()
	b.mu.Unlock()
	var errs []error
	for _, a := range agents {
		if err := b.stopAs(a.addr, "down"); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.addr, err))
		}
	}
	return errors.Join(errs...)
}

// stopWords says how an agent stopped, for people.
var stopWords = map[string]string{
	"user":           "agentyard stop",
	"down":           "agentyard down",
	"window_closed":  "its window was closed",
	"exit":           "/exit in its pane",
	"session_closed": "its Rex session was closed",
	"vanished":       "its window closed while the daemon was down",
	"removed":        "it was removed from mesh.yaml",
	"idle_exit":      "its harness exited with nothing in flight",
	idleStopWhy:      "idle_timeout",
	roomStopWhy:      "to make room for another subagent",
	renewWhy:         "for a new conversation",
	"sweep":          "found running with no agent in it when the daemon started",
}

// finishStop puts a stopped agent's VM down and, when the stop left its
// Rex session with no windows, destroys the session (an emptied session
// is otherwise left behind in Rex.app). Failures are audited and
// reported, never dropped. It reports the outcome as a stop event.
// Called without the lock.
func (b *Broker) finishStop(addr, vm, session string) error {
	var errs []error
	var parts []string
	removed := false
	b.mu.Lock()
	a := b.agents[addr]
	inVM := a != nil && a.vmRex != nil
	host := a != nil && b.unisolated(a.spec)
	hint := "agentyard log --agent " + addr
	if a == nil || b.inVM(a.spec) {
		hint = "smolvm machine ls shows the VM; smolvm machine stop --name " + vm + " stops it"
	}
	b.mu.Unlock()
	if inVM {
		// rex: vm: the session lives on the VM's own server, so look at it
		// before the VM goes down.
		removed = b.dropEmptySession(addr, session, &errs, &parts)
	}
	ran, err := false, error(nil)
	with := "" // who else runs in its sandbox, which stays up for them
	if a != nil {
		if release, lerr := b.lockBoxToStop(a); lerr != nil {
			return lerr
		} else if release != nil {
			defer release()
		}
		b.mu.Lock()
		with = addrs(b.crewUp(a))
		// Started again since it stopped: the sandbox is that start's now.
		// (It was stopped under it, and the agent was up with none.)
		again := b.agents[addr] == a && (a.block.ID != "" || a.spawnCancel != nil)
		if again {
			b.audit(audit.Entry{Kind: "stop_overtaken", Agent: addr, Detail: map[string]any{"vm": vm}})
		}
		b.mu.Unlock()
		if again {
			return nil
		}
	}
	if !host && with == "" { // an unisolated agent has no VM to stop
		ran, err = b.stopVM(a.spec, vm)
	}
	if a != nil && with == "" {
		if was, lerr := b.stopLeft(a, a.spec); lerr != nil {
			errs = append(errs, lerr)
			parts = append(parts, "couldn't stop the sandbox it ran in: "+lerr.Error())
		} else if was != "" {
			parts = append(parts, "stopped "+was)
		}
	}
	switch {
	case host:
	case with != "":
		parts = append(parts, "its sandbox "+vm+" keeps running for "+with)
	case err != nil:
		errs = append(errs, err)
		parts = append(parts, "couldn't stop its VM "+vm+": "+err.Error())
	case ran:
		parts = append(parts, "stopped its VM "+vm)
	default:
		parts = append(parts, "its VM "+vm+" wasn't running")
	}
	b.mu.Lock()
	a = b.agents[addr]
	label, why := "", ""
	if a != nil {
		label, why = a.spec.RexSession(), stopWords[a.stopWhy]
		if a.stopWhy == idleStopWhy {
			why = "after " + idleText(a.idleFor) + " idle (idle_timeout)"
		}
	}
	if err != nil {
		b.audit(audit.Entry{Kind: "vm_stop_failed", Agent: addr, Detail: map[string]any{"vm": vm, "error": err.Error()}})
	}
	var unwatch []func()
	if inVM && a != nil && !a.spawning && a.block.ID == "" {
		// Its server went with the VM: stop following it until the next
		// start subscribes afresh.
		unwatch = append(unwatch, a.stopVMWatch, a.stopWatch)
		a.stopVMWatch, a.stopWatch, a.watching = nil, nil, ""
	}
	b.mu.Unlock()
	for _, f := range unwatch {
		if f != nil {
			f()
		}
	}
	if !inVM {
		removed = b.dropEmptySession(addr, session, &errs, &parts)
	}
	err = errors.Join(errs...)
	msg := "stopped"
	switch {
	case strings.HasSuffix(why, "(idle_timeout)"):
		msg += " " + why
	case why != "":
		msg += " (" + why + ")"
	}
	msg += ": " + strings.Join(parts, "; ")
	detail := map[string]any{"vm": vm, "vm_was_running": ran, "session_removed": removed}
	b.mu.Lock()
	if a != nil {
		detail["by"] = a.stopWhy
		if a.stopWhy == idleStopWhy {
			detail["idle_timeout_s"] = int(a.idleFor.Seconds())
		}
	}
	if removed {
		b.audit(audit.Entry{Kind: "session_destroyed", Agent: addr, Detail: map[string]any{"session": session, "label": label}})
	}
	rep := progress.NewReporter(b.sink(), addr, progress.OpStop, b.clk.Now)
	if err != nil {
		rep.Fail(progress.StepStopped, msg, err, hint, detail)
	} else {
		rep.OK(progress.StepStopped, msg, detail)
	}
	b.mu.Unlock()
	return err
}

// dropEmptySession destroys the agent's Rex session if the stop left it
// with no windows (B4). Only windows count, whoever's: a session holding
// only VM or host tabs is not empty. It says whether it removed it.
// One that's being removed has its own terminals closed first (StopAndClose).
// Called without the lock.
func (b *Broker) dropEmptySession(addr, session string, errs *[]error, parts *[]string) bool {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return false
	}
	label, window, keep, inVM := a.spec.RexSession(), a.spec.RexWindow(), a.deadLaunch.ID, a.vmRex != nil
	// A start may have begun since: its window is in this session.
	busy := a.spawning || (a.block.ID != "" && a.block.SessionID == session)
	all := a.closeAll
	a.closeAll = false
	rex := b.rexOf(a)
	b.mu.Unlock()
	if busy {
		return false
	}
	if all {
		b.closeTerminals(a, errs, parts)
	}
	if session == "" && !inVM { // its start failed, under an earlier daemon
		session, _, _ = rex.FindSession(b.ctx, label)
	}
	if session == "" {
		return false
	}
	b.closeDead(b.ctx, rex, session, window, keep)
	b.closeLeft(b.ctx, a, rex, session, window)
	n, werr := rex.Windows(b.ctx, session)
	switch {
	case errors.Is(werr, driver.ErrNoBlock): // gone already
	case werr != nil:
		*errs = append(*errs, werr)
		*parts = append(*parts, "couldn't look at its Rex session: "+werr.Error())
	case n == 0:
		if derr := rex.DestroySession(b.ctx, session); derr != nil {
			*errs = append(*errs, derr)
			*parts = append(*parts, "couldn't remove its emptied Rex session "+label+": "+derr.Error())
		} else {
			*parts = append(*parts, "removed its Rex session "+label+", which had no windows left")
			return true
		}
	default:
		*parts = append(*parts, fmt.Sprintf("kept its Rex session %s: %d other window(s) are still open", label, n))
	}
	return false
}

// Restart stops an agent's harness and starts it again from its spec with
// --continue (agentyard restart, to pick up spec changes). No task fails:
// the turn that was cut off is re-delivered, as in recovery.
//
// Its VM keeps running, with its shells and whatever else runs in it,
// unless the spec now needs a new one (its template or its create args
// changed: keepVM). Then the VM is stopped, and the start recreates it.
// Only stop and idle_timeout otherwise stop a VM.
//
// A spec it couldn't start from (a .agentyard.yaml that can't be read)
// stops nothing: the agent stays as it is, and the error says why.
//
// A subagent's instances that run are restarted with it.
func (b *Broker) Restart(addr string) error {
	b.mu.Lock()
	var more []*agent
	a := b.agents[addr]
	if a != nil {
		more = b.upInstances(a)
	}
	idle := a != nil && len(more) > 0 && b.stoppedNow(a, b.clk.Now())
	b.mu.Unlock()
	var errs []error
	if !idle {
		errs = append(errs, b.restartIf(addr, nil))
	}
	for _, o := range more {
		errs = append(errs, b.restartIf(o.addr, func(o *agent) bool { return o.block.ID != "" }))
	}
	return errors.Join(errs...)
}

// restartIf is Restart of one agent, if ok (called with the lock held) still
// says so.
func (b *Broker) restartIf(addr string, ok func(*agent) bool) error { return b.restart(addr, "", ok) }

// restart is restartIf, for why: renewWhy has it begin a new conversation.
func (b *Broker) restart(addr, why string, ok func(*agent) bool) error {
	anew := why == renewWhy
	b.mu.Lock()
	if a := b.agents[addr]; a != nil && !a.removed && b.workerRefusal(a) == nil {
		b.mu.Unlock()
		if _, err := b.resolveFor(a); err != nil {
			return fmt.Errorf("%s wasn't restarted, and is as it was: %w", addr, err)
		}
		b.mu.Lock()
	}
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return fmt.Errorf("no local agent %s", addr)
	}
	if err := b.workerRefusal(a); err != nil {
		b.mu.Unlock()
		return err
	}
	if a.removed {
		b.mu.Unlock()
		return notStartedAgain(addr)
	}
	if ok != nil && !ok(a) {
		b.mu.Unlock()
		return nil
	}
	if b.cancelStart(a, cancelRestart) {
		return nil // the start ends, then afterCancel restarts it
	}
	if a.spawning {
		b.mu.Unlock()
		return fmt.Errorf("%s is restarting already", addr)
	}
	if config.SubOf(addr) != "" && !a.restartVM && len(b.crewUp(a)) > 0 {
		b.mu.Unlock()
		if keep, why := b.keepVM(a, vmName(a.spec), false); !keep {
			if err := b.sharedBox(a, why); err != nil {
				return fmt.Errorf("%s wasn't restarted, and is as it was: %w", addr, err)
			}
		}
		b.mu.Lock()
		if a.spawning || a.removed || ok != nil && !ok(a) {
			b.mu.Unlock()
			return nil // something else came first
		}
	}
	blk := a.block
	rep := progress.NewReporter(b.sink(), addr, progress.OpRestart, b.clk.Now)
	if !anew {
		b.startedBy(a)
	}
	a.relaunch, a.op, a.waiting = true, progress.OpRestart, false // set first: exited leaves the relaunch to us
	if blk.ID != "" {
		b.exited(a) // re-delivers the cut-off turn; the close is no longer the agent's
	}
	a.stoppedByUser = false // set again: a stop asked for while it's stopping here
	a.spawning = true       // no pump starts it until the harness (and maybe VM) is down
	vm := vmName(a.spec)
	rex := b.rexOf(a)
	restartVM := a.restartVM
	b.mu.Unlock()
	keep, why := b.keepVM(a, vm, restartVM)
	how := "to start it again from the spec, continuing its conversation"
	if anew {
		how = "to start it again with a new conversation for its next task"
	}
	if b.unisolated(a.spec) {
		rep.Start(progress.StepStop, "stopping its harness, "+how+" (no VM on this machine)", map[string]any{"vm_action": "none"})
	} else if keep {
		rep.Start(progress.StepStop, "stopping its harness, "+how+"; its VM "+vm+" keeps running ("+why+")", map[string]any{"vm": vm, "vm_action": "kept"})
	} else {
		rep.Start(progress.StepStop, "stopping its harness and its VM "+vm+": "+why, map[string]any{"vm": vm, "vm_action": "stopped", "why": why})
	}
	var errs []error
	if blk.ID != "" {
		errs = append(errs, rex.CloseBlock(b.ctx, blk.SessionID, blk.ID))
	}
	if !keep {
		again := b.endCrew(a)
		if release, err := b.lockBoxToStop(a); err != nil {
			errs = append(errs, err)
		} else {
			if _, err := b.stopVM(a.spec, vm); err != nil {
				errs = append(errs, err)
			}
			release()
		}
		defer again()
	}
	b.mu.Lock()
	for _, o := range b.retryCrew(a) {
		defer b.kick(o)
	}
	if err := errors.Join(errs...); err != nil {
		b.audit(audit.Entry{Kind: "vm_stop_failed", Agent: addr, Detail: map[string]any{"vm": vm, "error": err.Error()}})
		rep.Info(progress.StepStop, "stopping didn't go cleanly ("+err.Error()+"); starting it anyway", nil)
	} else {
		rep.OK(progress.StepStop, "stopped", nil)
	}
	if a.stoppedByUser || a.removed {
		// Stopped, or taken out of mesh.yaml, meanwhile: it stays stopped.
		a.spawning, a.relaunch, a.op, a.rep = false, false, "", nil
		a.m.Apply(state.ChildExited{At: b.clk.Now()})
		rep.FinalFail(progress.StepStop, "not started again: it was stopped meanwhile", "", map[string]any{progress.DetailState: string(state.Stopped)})
		b.audit(audit.Entry{Kind: "restart_stopped", Agent: addr})
		b.pruneLocked()
		b.persistLocked()
		b.mu.Unlock()
		b.publish()
		return errors.Join(errs...)
	}
	a.rep, a.op = rep, progress.OpRestart
	a.spawning, a.relaunch, a.retryAfter = false, true, b.clk.Now()
	a.startFail = nil // a person asked: try now, whatever failed before
	a.m.Apply(state.ChildExited{At: b.clk.Now()})
	b.audit(audit.Entry{Kind: "restarted", Agent: addr})
	b.mu.Unlock()
	b.kick(a)
	return errors.Join(errs...)
}

// keepVM says whether a restart can keep the agent's running VM: the plan
// it would start with now has the same template and create args as the
// VM's labels. Otherwise, or when it can't tell, the VM goes, and why says
// so in words. Called without the lock.
func (b *Broker) keepVM(a *agent, vm string, restartVM bool) (keep bool, why string) {
	if b.unisolated(a.spec) {
		return true, "no VM"
	}
	if restartVM {
		return false, "the Rex server inside it died, and only a VM start brings it back"
	}
	m, err := b.vmOf(a.spec).Machine(b.ctx, vm)
	switch {
	case err != nil:
		return false, "couldn't look at it (" + err.Error() + ")"
	case !m.Running:
		return false, "it isn't running"
	}
	s, err := b.resolveFor(a)
	if err != nil {
		return false, "its spec doesn't resolve (" + err.Error() + ")"
	}
	was, werr := a.spec.IsolationOn(b.planEnv())
	if iso, err := s.IsolationOn(b.planEnv()); err == nil && werr == nil && iso != was {
		return false, "its settings ask for another isolation now" // whose plan has no labels to compare, or another driver's
	}
	has := spec.HasConversation(s.StateDir(b.cfg.Dir), s.Workdir())
	p, err := spec.PlanSpawn(s, b.planEnvWith(func(e *spec.Env) { e.HasConversation = has; e.GitObjects = b.gitObjectsOf(a) }))
	if err != nil {
		return false, "its spec can't be planned (" + err.Error() + ")"
	}
	if labelsMatch(m.Labels, p.Instance.Labels) {
		return true, "same template and VM settings"
	}
	_, msg := recreateWhy(m, p.Instance.Labels)
	return false, "it needs a new one, because " + msg
}

// stopVM stops s's VM (or container) if it runs, and says whether it did.
func (b *Broker) stopVM(s *spec.Spec, name string) (ran bool, err error) {
	vm := b.vmOf(s)
	m, err := vm.Machine(b.ctx, name)
	if err != nil || !m.Exists || !m.Running {
		return false, err
	}
	return true, vm.Stop(b.ctx, name)
}

// stopLeft stops the sandbox a's last start ran in when s, its spec by now
// (after a daemon restart there's no other), asks for another kind, whose
// driver doesn't know of it, and says what it stopped ("" if nothing).
// Called without the lock.
func (b *Broker) stopLeft(a *agent, s *spec.Spec) (what string, err error) {
	b.mu.Lock()
	was := a.ranIn
	if was == "" && a.createdAs != "" {
		was = spec.IsolationVM // the record of an agentyard that only kept its label
	}
	b.mu.Unlock()
	if was == "" || s == nil {
		return "", nil
	}
	if now, err := s.IsolationOn(b.planEnv()); err == nil && now == was {
		return "", nil // its own driver sees to it
	}
	var vmd driver.VM
	switch was {
	case spec.IsolationVM:
		vmd, what = b.cfg.VM, "the VM "
	case spec.IsolationContainer:
		vmd, what = b.cfg.Container, "the dev container "
	case spec.IsolationGVisor:
		vmd, what = b.cfg.GVisor, "the gVisor sandbox "
	}
	if vmd == nil {
		return "", nil
	}
	name := vmName(s)
	m, err := vmd.Machine(b.ctx, name)
	if err != nil {
		return "", fmt.Errorf("%s%s: %w", what, name, err)
	}
	if !m.Exists || !m.Running || b.foreignVM(m) != nil {
		return "", nil
	}
	if err := vmd.Stop(b.ctx, name); err != nil {
		return "", fmt.Errorf("%s%s: %w", what, name, err)
	}
	return what + name + ", which its settings don't use any more", nil
}

// userStopped records that a person stopped the agent: agentyard stop, its
// window closed, or /exit in its pane. Its open tasks fail back to their
// senders, replies waiting to be typed into it are kept for
// a2a_check_inbox only, and nothing respawns it. Callers hold mu.
func (b *Broker) userStopped(a *agent, how string) {
	now := b.clk.Now()
	session := a.block.SessionID
	a.stopWhy = how
	a.m.Apply(state.ChildExited{At: now})
	if a.block.ID != "" {
		delete(b.byBlock, a.block.ID)
	}
	if d := a.inflight; d != nil && d.confirm != nil {
		d.confirm.Stop()
	}
	a.block, a.badge, a.unsent, a.tty, a.exiting, a.workingOn = driver.Block{}, "", false, "", false, ""
	a.inflight, a.turn, a.relaunch, a.waiting, a.current = nil, nil, false, false, ""
	a.op, a.rep = "", nil
	a.startFail = nil // stopped: a failed start no longer shows; the next start tries afresh
	if rep := a.ready; rep != nil {
		a.ready = nil
		rep.FinalFail(progress.StepReady, "stopped ("+how+") before it was ready", "", map[string]any{progress.DetailState: string(state.Stopped)})
	}
	// Replies stay queued, held until it's started again (a2a_check_inbox
	// has them meanwhile); new tasks, cancels and briefs go.
	kept := b.keepShared(a, how)
	a.queue = slices.DeleteFunc(a.queue, func(d *delivery) bool { return d.kind != kindReply && !slices.Contains(kept, d) })
	a.stoppedByUser, a.renew, a.alone = true, false, false
	var failed []string
	for _, t := range b.sortedTasks() {
		if t.To == a.addr && t.open() && !slices.ContainsFunc(kept, func(d *delivery) bool { return d.task == t }) {
			b.failTask(t, stoppedByUser)
			failed = append(failed, t.ID)
		}
	}
	b.audit(audit.Entry{Kind: "stopped", Agent: a.addr, Detail: map[string]any{"by": how, "failed": failed}})
	if how != "user" && how != "down" && how != "removed" && how != idleStopWhy && how != roomStopWhy {
		// The window or session is gone, or the harness exited, but the VM is
		// still up (Stop and Down put it down themselves).
		vm, addr := vmName(a.spec), a.addr
		b.clk.AfterFunc(0, func() { _ = b.finishStop(addr, vm, session) })
	}
	b.persistLocked()
}

// Reset forgets an agent's work before its state is wiped (agentyard
// reset), so a fresh agent never receives stale work: the open tasks sent
// to it fail, the open tasks it sent are cancelled, and replies held for
// it are dropped. It must be stopped.
func (b *Broker) Reset(addr string) (failed, cancelled, dropped []string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[addr]
	if a == nil {
		return nil, nil, nil, fmt.Errorf("no local agent %s", addr)
	}
	if !b.stoppedNow(a, b.clk.Now()) {
		return nil, nil, nil, fmt.Errorf("%s is %s: agentyard stop %s first", addr, a.m.State(b.clk.Now()), addr)
	}
	why := addr + " was reset (its state was wiped)"
	for _, t := range b.sortedTasks() {
		switch {
		case t.To == addr && t.open():
			b.failTask(t, why)
			failed = append(failed, t.ID)
		case t.From == addr && t.open():
			b.cancelLocked(t, "cancelled: "+why)
			cancelled = append(cancelled, t.ID)
		case t.From == addr && replyPending(t):
			t.seen = true // never typed into the fresh agent
			dropped = append(dropped, t.ID)
		}
	}
	a.queue = slices.DeleteFunc(a.queue, func(d *delivery) bool {
		if d.kind == kindReply && d.task != nil {
			d.task.seen = true
			if !slices.Contains(dropped, d.task.ID) {
				dropped = append(dropped, d.task.ID)
			}
			return true
		}
		return false
	})
	a.current, a.turn, a.relaunch, a.conv = "", nil, false, hn.Conversation{}
	b.audit(audit.Entry{Kind: "reset", Agent: addr, Detail: map[string]any{"failed": failed, "cancelled": cancelled, "dropped": dropped}})
	b.persistLocked()
	return failed, cancelled, dropped, nil
}

// Stopping reports whether a stop is ending the agent's start, which takes a
// moment: it still says that it's starting, and isn't going to be up.
func (b *Broker) Stopping(addr string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[addr]
	return a != nil && a.stopping()
}

func (a *agent) stopping() bool {
	return a.spawnCancel != nil && a.cancelSpawn != "" && a.cancelSpawn != cancelRestart && a.cancelSpawn != cancelUp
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
	} else if a.block.ID == "" && !a.relaunch && (a.launchErr != "" || a.launchExit != "") {
		// Its harness ended at launch, before anyone saw its window.
		if l := b.liveOf(a, b.clk.Now()); l.State == state.Error && l.StartError != "" {
			failure = startFailed + l.StartError
		}
	}
	return a.spawns, a.spawning, failure
}

// AgentBlock is the agent's current Rex block (for agentyard open).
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

// What a person asked for while the agent was starting, besides a stop's
// how: start it again from the spec, or start it (a start that a stop had
// cancelled).
const (
	cancelRestart = "restart"
	cancelUp      = "up"
)

// cancelStart cancels the agent's start in progress, if there's one, to do
// then once it has ended (afterCancel): a stop's how, cancelRestart or
// cancelUp. It reports whether it did; if so it has released mu, which the
// caller holds.
func (b *Broker) cancelStart(a *agent, then string) bool {
	cancel := a.spawnCancel
	if cancel == nil {
		return false
	}
	was := a.cancelSpawn
	a.cancelSpawn = then
	addr := a.addr
	b.mu.Unlock()
	if was == "" {
		cancel()
	}
	var msg string
	op := progress.OpStop
	switch then {
	case cancelRestart:
		op, msg = progress.OpRestart, "cancelling its start, to start it again from the spec"
	case cancelUp:
		op, msg = progress.OpUp, "starting it again once its cancelled start has ended"
	default:
		msg = "stopping: cancelling its start; whatever it started stops with it"
	}
	progress.NewReporter(b.sink(), addr, op, b.clk.Now).Info(progress.StepStop, msg, map[string]any{"then": then})
	b.mu.Lock()
	b.audit(audit.Entry{Kind: "spawn_cancel", Agent: addr, Detail: map[string]any{"then": then}})
	b.mu.Unlock()
	b.publish()
	return true
}

// cancelledStart ends a start that cancelStart cancelled: the agent is
// stopped, with no failure to retry, and the message it was starting for
// waits in its queue again (a stop then fails its task back; a restart
// delivers it). Callers hold mu.
func (b *Broker) cancelledStart(a *agent, d *delivery, rep *progress.Reporter, then string) {
	a.m.Apply(state.ChildExited{At: b.clk.Now()}) // back to stopped, out of building
	a.ready, a.launched, a.op = nil, false, ""
	if d != nil && a.inflight == d {
		a.inflight = nil
		b.enqueue(a, d, true)
	}
	step := rep.Current()
	if step == "" {
		step = progress.StepSpec
	}
	if then == cancelRestart || then == cancelUp {
		// Not final: whoever follows this start (agentyard up, a restart,
		// the app) follows the next one to ready.
		rep.Info(step, "start cancelled, to start it again", map[string]any{"cancelled": true})
	} else {
		rep.FinalFail(step, "start cancelled (stopped)", "", map[string]any{"cancelled": true, progress.DetailState: string(state.Stopped)})
	}
	b.audit(audit.Entry{Kind: "spawn_cancelled", Agent: a.addr, Detail: map[string]any{"step": step, "then": then}})
	b.persistLocked()
}

// afterCancel does what was asked while the agent was starting, once that
// start has ended (cancelled, or up just before the cancel came): stop it
// (its window, VM and session go, and its open tasks fail back as for any
// stop), restart it, or start it. What's asked last counts, until the moment
// it's done: a start right after a stop isn't undone by that stop. Called
// without the lock.
func (b *Broker) afterCancel(a *agent) {
	addr := a.addr
	for {
		if b.beforeAfterCancel != nil {
			b.beforeAfterCancel()
		}
		b.mu.Lock()
		then := a.cancelSpawn
		if then == "" || b.agents[addr] != a {
			a.cancelSpawn, a.spawnCancel = "", nil
			b.mu.Unlock()
			return
		}
		b.mu.Unlock()
		take := func(x *agent) bool {
			if x != a || a.cancelSpawn != then {
				return false // something else was asked: look again
			}
			a.cancelSpawn, a.spawnCancel = "", nil
			return true
		}
		var err error
		switch then {
		case cancelRestart:
			err = b.restartIf(addr, take)
		case cancelUp:
			err = b.upIf(addr, progress.OpUp, take)
		default:
			err = b.stopIf(addr, then, take)
		}
		if err != nil {
			b.mu.Lock()
			take(a) // refused before it was taken: not again
			b.audit(audit.Entry{Kind: "spawn_cancel_failed", Agent: addr, Detail: map[string]any{"then": then, "error": err.Error()}})
			b.mu.Unlock()
			progress.NewReporter(b.sink(), addr, progress.OpStop, b.clk.Now).Warn(progress.StepStop, "after its cancelled start: "+err.Error(), nil)
		}
	}
}
