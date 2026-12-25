package broker

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/screen"
	"github.com/guptap504/agentyard/internal/state"
)

// A harness that dies before SessionStart leaves its reason on its
// window: smolvm's error, a missing binary, a crash. The broker reads the
// window then, so the reason reaches status, list and the UI instead of a
// bare "error". One failure it fixes by itself: smolvm 1.41 can't make
// a new interactive container once the VM's persistent one has ended
// ("run interactive: File exists (os error 17)"), and every exec in that
// VM fails until it restarts. The broker restarts the VM once and starts
// the agent again.

// launchCaptureFor bounds the window read after a failed launch.
const launchCaptureFor = 3 * time.Second

// maxLaunchErr bounds the window text kept as the reason.
const maxLaunchErr = 400

// staleExecMark is smolvm's error for a VM whose interactive exec is broken.
const staleExecMark = "run interactive: File exists"

// launchReason is the reason a dead launch's window shows: from the first
// line that mentions an error (else the last few lines), joined.
func launchReason(lines []string) string {
	var kept []string
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			kept = append(kept, l)
		}
	}
	from := max(0, len(kept)-3)
	for i, l := range kept {
		if low := strings.ToLower(l); strings.Contains(low, "error") || strings.Contains(low, "fatal") || strings.Contains(low, "panic") || strings.Contains(low, "not found") {
			from = i
			break
		}
	}
	kept = kept[from:min(len(kept), from+5)]
	s := strings.Join(kept, " ") // a long line wraps across window lines
	if len(s) > maxLaunchErr {
		s = s[:maxLaunchErr] + "…"
	}
	return s
}

// preSession reports whether the agent's harness was launched but hasn't
// reached SessionStart. Callers hold mu.
func (b *Broker) preSession(a *agent, now time.Time) bool {
	switch a.m.State(now) {
	case state.Starting:
		return true
	case state.Error:
		return a.m.Reason(now) == state.ReasonStartTimeout
	}
	return false
}

// readLaunch reads a dead (or stuck) launch's window: the reason it shows,
// and whether its process has exited. It runs without mu.
func (b *Broker) readLaunch(rex driver.Rex, blk driver.Block) (reason string, exited, ok bool) {
	ctx, cancel := context.WithTimeout(b.ctx, launchCaptureFor)
	defer cancel()
	c, err := rex.Capture(ctx, blk.ID)
	if err != nil {
		return "", false, false
	}
	return launchReason(screen.Text(c.VT, 0)), c.Exited, true
}

// launchExited handles a child_exited before SessionStart: the window is
// read first (without mu), then the exit is handled as usual, with the
// reason kept. Callers hold mu; it returns with mu released.
func (b *Broker) launchExited(a *agent) {
	blk, rex := a.block, b.rexOf(a)
	b.mu.Unlock()
	go func() {
		reason, _, _ := b.readLaunch(rex, blk)
		b.mu.Lock()
		if a.block.ID != blk.ID { // handled meanwhile (stop, restart, Rex restart)
			b.mu.Unlock()
			return
		}
		closeIt := b.launchDied(a, reason, false)
		b.mu.Unlock()
		b.closeLaunch(rex, closeIt)
		b.kick(a)
	}()
}

// launchTimedOut is checkReady's start_timeout, explained: the window is
// read, and a launch that died (or shows smolvm's broken exec) is handled
// as an exit; one that's still running fails the start with what its
// window shows. Callers hold mu.
func (b *Broker) launchTimedOut(a *agent, rep *progress.Reporter, msg, hint string, detail map[string]any) {
	blk, rex := a.block, b.rexOf(a)
	go func() {
		reason, exited, ok := b.readLaunch(rex, blk)
		b.mu.Lock()
		if a.block.ID != blk.ID || !ok {
			b.mu.Unlock()
			rep.FinalFail(progress.StepReady, msg, hint, detail)
			return
		}
		if exited || strings.Contains(reason, staleExecMark) {
			a.ready = rep // exited reports the failure, unless the VM restart retries it
			closeIt := b.launchDied(a, reason, !exited)
			b.mu.Unlock()
			b.closeLaunch(rex, closeIt)
			b.kick(a)
			return
		}
		a.launchErr = reason
		host := b.unisolated(a.spec)
		b.mu.Unlock()
		b.publish()
		if host {
			// This account's own harness: on a new machine it may first ask
			// for a theme and a login, once, in its window.
			msg = statusText(a.spec, func(t hn.StatusText) string { return t.FirstRun }, "the harness is up but waiting for you: on this account it's usually its first-run setup or login, answered once in its window")
			hint = fmt.Sprintf(statusText(a.spec, func(t hn.StatusText) string { return t.FirstRunHint }, "agentyard attach %s and finish it there"), a.addr)
			detail["waiting"] = "user"
		}
		if reason != "" {
			msg += "; its window shows: " + reason
			detail["window"] = reason
		}
		rep.FinalFail(progress.StepReady, msg, hint, detail)
	}()
}

// launchLate is checkReady's late start: the harness has taken longer
// than its start timeout to reach SessionStart. The window is read; a
// launch that died (or shows smolvm's broken exec) is handled as an exit,
// as at the timeout. One that's still running is a warning, not a
// failure: it often comes up on a loaded machine, and the start's ready
// (or its failure at the start limit) follows. Callers hold mu.
func (b *Broker) launchLate(a *agent, rep *progress.Reporter) {
	blk, rex := a.block, b.rexOf(a)
	within, limit := a.m.StartWithin(), a.m.StartLimit()
	label := a.addr + "'s harness"
	if ad := adapterOf(a.spec); ad != nil {
		label = ad.Info().Label
	}
	host := b.unisolated(a.spec)
	go func() {
		reason, exited, ok := b.readLaunch(rex, blk)
		b.mu.Lock()
		if a.block.ID != blk.ID || a.ready != rep {
			b.mu.Unlock()
			return
		}
		if ok && (exited || strings.Contains(reason, staleExecMark)) {
			closeIt := b.launchDied(a, reason, !exited)
			b.mu.Unlock()
			b.closeLaunch(rex, closeIt)
			b.kick(a)
			return
		}
		b.mu.Unlock()
		msg := fmt.Sprintf("not up after %s, later than %s usually takes; still waiting, up to %s after the launch", within, label, limit)
		detail := map[string]any{"late": within.String(), "limit": limit.String()}
		if host {
			msg += "; on this account it may be its first-run setup or login, answered once in its window"
			detail[progress.DetailHint] = fmt.Sprintf(statusText(a.spec, func(t hn.StatusText) string { return t.FirstRunHint }, "agentyard attach %s and finish it there"), a.addr)
		}
		if reason != "" {
			msg += "; its window shows: " + reason
			detail["window"] = reason
		}
		rep.Warn(progress.StepReady, msg, detail)
	}()
}

// launchDied ends a launch that died before SessionStart, keeping what its
// window showed. smolvm's broken exec restarts the VM and starts the
// agent again, once per start. stuck is a launch whose process is still
// there: the block it returns is closed once mu is released. Callers hold
// mu.
func (b *Broker) launchDied(a *agent, reason string, stuck bool) (closeIt driver.Block) {
	a.launchErr = reason
	if stuck {
		closeIt = a.block
	} else {
		a.deadLaunch = a.block // kept for agentyard open to show; the next start closes it
	}
	if strings.Contains(reason, staleExecMark) && !a.vmReset && a.spec != nil {
		a.vmReset = true
		a.restartVM, a.relaunch = true, true
		op := a.op
		if op == "" {
			op = progress.OpRecover
		}
		if rep := a.ready; rep != nil {
			op = rep.Op()
			a.rep = rep // the retry reports under the same start
		}
		a.op, a.ready = op, nil
		b.note(a.addr, op, progress.StepRecover, "smolvm couldn't open a terminal in "+vmName(a.spec)+" ("+reason+"): its VM's exec is broken, so it is restarted and "+a.addr+" started again", map[string]any{"window": reason, "action": "restart_vm"})
		b.exited(a)
		return closeIt
	}
	if a.continued && !a.freshTried && a.spec != nil {
		// Continuing its last conversation died at launch: that
		// conversation can't be resumed (the harness exits at once, saying
		// little or nothing). Start a new one instead, once per start.
		a.freshTried, a.fresh = true, true
		a.relaunch = true
		op := a.op
		if op == "" {
			op = progress.OpRecover
		}
		if rep := a.ready; rep != nil {
			op = rep.Op()
			a.rep = rep
		}
		a.op, a.ready = op, nil
		why := "its harness exited at once while continuing its last conversation"
		if reason != "" {
			why += " (" + reason + ")"
		}
		old := "the old one stays in its history"
		if h := statusText(a.spec, func(t hn.StatusText) string { return t.ResumeHint }, ""); h != "" {
			old += " (" + h + ")"
		}
		b.note(a.addr, op, progress.StepRecover, why+": starting it again with a new conversation; "+old, map[string]any{"window": reason, "action": "fresh_conversation"})
		b.exited(a)
		return closeIt
	}
	b.exited(a)
	// A message the exit re-queued would start it again at once, and a
	// launch that dies every time would loop: back off as for any failed
	// start (the count survives the spawn's own startOK).
	a.launchFails++
	now := b.clk.Now()
	msg := "the harness exited at launch"
	if reason != "" {
		msg += ": " + reason
	}
	f := &startFail{msg: msg, step: progress.StepReady, attempts: a.launchFails, checked: now, print: a.wantPrint, specErr: a.specErr,
		hint: "agentyard open " + a.addr + " to see its window; agentyard up " + a.addr + " tries again now"}
	f.retryIn = backoff(f.attempts)
	f.short = "its harness exits at launch (" + oneLine(msg, 120) + "); retrying in " + waitText(f.retryIn)
	a.startFail, a.retryAfter = f, now.Add(f.retryIn)
	return closeIt
}

func (b *Broker) closeLaunch(rex driver.Rex, blk driver.Block) {
	if blk.ID == "" {
		return
	}
	_ = rex.CloseBlock(b.ctx, blk.SessionID, blk.ID)
}

// closeDead closes the windows named window that dead launches left in the
// session. A launch's window is kept to show why it died (keepOpen), and
// the daemon that knew of it may be gone: each took one of the 64 windows a
// session has room for, until no start could open its own. The window of
// block keep stays: agentyard open shows it.
func (b *Broker) closeDead(ctx context.Context, rex driver.Rex, session, window, keep string) {
	wins, err := rex.Layout(ctx, session)
	if err != nil {
		return
	}
	for _, w := range wins {
		if w.Label != window || len(w.Blocks) != 1 || w.Blocks[0] == keep { // split: somebody uses it
			continue
		}
		if c, err := rex.Capture(ctx, w.Blocks[0]); err == nil && c.Exited {
			_ = rex.CloseBlock(ctx, session, w.Blocks[0])
		}
	}
}
