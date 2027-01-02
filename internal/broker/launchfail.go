package broker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/disk"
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
	menu := 0 // lines up to the last menu's keys
	for _, l := range lines {
		switch l = strings.TrimSpace(l); {
		case l == "":
		case keyHint(l):
			menu = len(kept)
		default:
			kept = append(kept, l)
		}
	}
	if menu < len(kept) {
		kept = kept[menu:] // what it said after the menu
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
		n := maxLaunchErr
		for n > 0 && !utf8.RuneStart(s[n]) {
			n-- // never part of a character
		}
		s = s[:n] + "…"
	}
	return s
}

// keyHint says that a line tells what the keys of a menu do, which its
// program's end leaves over its last words.
func keyHint(line string) bool {
	low := strings.ToLower(line)
	return strings.Contains(low, "esc to ") || strings.Contains(low, "to navigate") || strings.HasPrefix(low, "enter to ") || strings.HasPrefix(low, "press enter")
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

// launchLookFor bounds a look at whether a launch's process has exited.
const launchLookFor = 10 * time.Second

// lookAtLaunch says whether the harness in blk has exited already. Its
// child_exited is the broker's only once blk is a's and its session is
// watched, and a harness that dies at once (a missing program) is dead by
// then: its event came to nobody, and the start waited for its timeouts, half
// a minute each. From here on the event says it, so one look is enough;
// tries are for a Rex too busy to answer. It runs without mu.
func (b *Broker) lookAtLaunch(a *agent, blk driver.Block, tries int) {
	b.mu.Lock()
	rex, over := b.rexOf(a), b.closed || a.block.ID != blk.ID
	b.mu.Unlock()
	if over {
		return
	}
	ctx, cancel := context.WithTimeout(b.ctx, launchLookFor)
	defer cancel()
	p, err := rex.Process(ctx, blk.SessionID, blk.ID)
	switch {
	case err == nil && p.Exited:
		b.onRexEvent(driver.Event{Kind: driver.EventChildExited, SessionID: blk.SessionID, Block: blk.ID, ExitCode: p.Code})
	case err != nil && tries > 1 && !errors.Is(err, driver.ErrNoBlock):
		b.clk.AfterFunc(time.Second, func() { b.lookAtLaunch(a, blk, tries-1) })
	}
}

// noProgram says that code is a shell's, and agentyard's launcher's, for a
// program that isn't there or can't be run: starting it again right away,
// with another conversation, changes nothing.
func noProgram(code int) bool { return code == 126 || code == 127 }

// exitWords is how a program ended, after "exited".
func exitWords(code int) string {
	if code < 0 {
		return " (killed by a signal)"
	}
	return fmt.Sprintf(" (code %d)", code)
}

// readLaunch reads a dead (or stuck) launch's window: the reason it shows,
// whether it asks something there, and whether its process has exited, with which code. It runs without mu.
func (b *Broker) readLaunch(a *agent, rex driver.Rex, blk driver.Block) (reason string, asks, exited bool, code int, ok bool) {
	ctx, cancel := context.WithTimeout(b.ctx, launchCaptureFor)
	defer cancel()
	c, err := rex.Capture(ctx, blk.ID)
	if err != nil {
		return "", false, false, 0, false
	}
	lines := screen.Text(c.VT, 0)
	b.mu.Lock()
	open := stillOpen(a, strings.Join(lines, "\n"))
	b.mu.Unlock()
	if open != "" { // whole, for launchDied to read
		return strings.Join(strings.Fields(strings.Join(lines, " ")), " "), false, c.Exited, c.Code, true
	}
	return launchReason(lines), !c.Exited && slices.ContainsFunc(lines, keyHint), c.Exited, c.Code, true
}

// stillOpen is what a's harness says in window about its conversation being
// open in its background, for the user ("": nothing). Callers hold mu.
func stillOpen(a *agent, window string) string {
	if f := statusOf(a.spec).StillOpen; f != nil {
		return f(window)
	}
	return ""
}

// launchExited handles a child_exited with code before SessionStart: the window is
// read first (without mu), then the exit is handled as usual, with the
// reason kept. Callers hold mu; it returns with mu released.
func (b *Broker) launchExited(a *agent, code int) {
	blk, rex := a.block, b.rexOf(a)
	b.mu.Unlock()
	go func() {
		reason, _, _, _, _ := b.readLaunch(a, rex, blk)
		b.mu.Lock()
		if a.block.ID != blk.ID { // handled meanwhile (stop, restart, Rex restart)
			b.mu.Unlock()
			return
		}
		closeIt := b.launchDied(a, reason, code, false)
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
		reason, asks, exited, code, ok := b.readLaunch(a, rex, blk)
		b.mu.Lock()
		if a.block.ID != blk.ID || !ok {
			b.mu.Unlock()
			rep.FinalFail(progress.StepReady, msg, hint, detail)
			return
		}
		if exited || strings.Contains(reason, staleExecMark) {
			a.ready = rep // exited reports the failure, unless the VM restart retries it
			closeIt := b.launchDied(a, reason, code, !exited)
			b.mu.Unlock()
			b.closeLaunch(rex, closeIt)
			b.kick(a)
			return
		}
		a.launchErr, a.asks = reason, asks
		host := b.unisolated(a.spec) || asks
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
		reason, asks, exited, code, ok := b.readLaunch(a, rex, blk)
		b.mu.Lock()
		if a.block.ID != blk.ID || a.ready != rep {
			b.mu.Unlock()
			return
		}
		if ok && (exited || strings.Contains(reason, staleExecMark)) {
			closeIt := b.launchDied(a, reason, code, !exited)
			b.mu.Unlock()
			b.closeLaunch(rex, closeIt)
			b.kick(a)
			return
		}
		if ok && asks {
			a.asks = true
			b.mu.Unlock()
			b.publish()
			b.kick(a) // its start's outcome is this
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
// there: the block it returns is closed once mu is released; else it exited
// with code. Callers hold mu.
func (b *Broker) launchDied(a *agent, reason string, code int, stuck bool) (closeIt driver.Block) {
	a.launchErr = reason
	if stuck {
		closeIt = a.block
	} else {
		a.launchExit = exitWords(code)
		a.deadLaunch = a.block // kept for agentyard open to show; the next start closes it
	}
	again := func() progress.Op { // started again at once, reported under the same start
		op := a.op
		if op == "" {
			op = progress.OpRecover
		}
		if rep := a.ready; rep != nil {
			op = rep.Op()
			a.rep = rep
		}
		a.op, a.ready, a.relaunch = op, nil, true
		return op
	}
	if strings.Contains(reason, staleExecMark) && !a.vmReset && a.spec != nil {
		a.vmReset = true
		a.restartVM = true
		op := again()
		b.note(a.addr, op, progress.StepRecover, "smolvm couldn't open a terminal in "+vmName(a.spec)+" ("+reason+"): its VM's exec is broken, so it is restarted and "+a.addr+" started again", map[string]any{"window": reason, "action": "restart_vm"})
		b.exited(a)
		return closeIt
	}
	open := ""
	if a.continued {
		open = stillOpen(a, reason)
	}
	if open != "" && !a.reopen && a.conv.ID() != "" {
		a.reopen = true
		b.note(a.addr, again(), progress.StepRecover, "its last conversation is open in its harness's background: starting it again with the agent's own ("+a.conv.ID()+")", map[string]any{"window": reason, "action": "reopen", "conversation": a.conv.ID()})
		b.exited(a)
		return closeIt
	}
	if open != "" {
		reason, a.launchErr = open, open // never an empty one in its place
	}
	if open == "" && a.continued && !a.freshTried && a.spec != nil && (stuck || !noProgram(code)) {
		// Continuing its last conversation died at launch: that
		// conversation can't be resumed (the harness exits at once, saying
		// little or nothing). Start a new one instead, once per start.
		a.freshTried, a.fresh = true, true
		op := again()
		why := "its harness exited at once" + a.launchExit + " while continuing its last conversation"
		if reason != "" {
			why += " (" + reason + ")"
		}
		old := "the old one stays in its history"
		if id := a.conv.ID(); id != "" {
			old += ": " + id
		}
		if h := statusText(a.spec, func(t hn.StatusText) string { return t.ResumeHint }, ""); h != "" {
			old += " (" + h + ")"
		}
		b.note(a.addr, op, progress.StepRecover, why+": starting it again with a new conversation; "+old, map[string]any{"window": reason, "action": "fresh_conversation", "conversation": a.conv.ID()})
		b.exited(a)
		return closeIt
	}
	to := ""
	if open == "" && !stuck && code > 0 && !slices.Contains([]int{129, 130, 137, 143}, code) { // not ended by the user, nor killed
		to = b.otherVersion(a, reason)
	}
	if to != "" {
		a.freshTried, a.fresh = false, false
		op := again()
		b.note(a.addr, op, progress.StepRecover, notStarting(a, reason, a.launchExit, to), map[string]any{"window": reason, "action": "other_version", "version": to})
		b.exited(a)
		return closeIt
	}
	b.exited(a)
	// A message the exit re-queued would start it again at once, and a
	// launch that dies every time would loop: back off as for any failed
	// start (the count survives the spawn's own startOK).
	a.launchFails++
	now := b.clk.Now()
	msg := "the harness exited at launch" + a.launchExit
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

// otherVersion says that a's harness can't start, for reason, and returns the
// version its agents use instead now: "" if the reason isn't the version's
// (its login, the network, the disk), or there's none. Callers hold mu.
func (b *Broker) otherVersion(a *agent, reason string) string {
	if b.cfg.Versions == nil || a.spec == nil || a.loginRefused() || ofNetwork(errors.New(reason)) || disk.IsNoSpace(errors.New(reason)) {
		return ""
	}
	if a.script != "" { // its plugin first: one that has worked here is never to blame
		if to := b.cfg.Versions.StartFailed(hn.PluginOf(a.spec.Harness), a.script, reason); to != "" {
			return to
		}
	}
	if !a.spec.NewestHarness() {
		return ""
	}
	return b.cfg.Versions.StartFailed(a.spec.Harness, a.version, reason)
}

// notStarting says that a's harness didn't start and which version does now.
func notStarting(a *agent, reason, exit, to string) string {
	label := a.spec.Harness
	if ad := adapterOf(a.spec); ad != nil {
		label = ad.Info().Label
	}
	msg := label + " " + a.version + " doesn't start here" + exit
	if strings.Contains(to, "-") && a.script != "" && hn.Plain(a.script) != hn.Plain(to) {
		msg = label + " doesn't start here with its plugin " + hn.Plain(a.script) + exit
	}
	if reason != "" {
		msg += " (" + oneLine(reason, 200) + ")"
	}
	return msg + ": agents go back to " + hn.Plain(to) + ", and it's started again with that"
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

// closeLeft closes the windows named window in which a's harness runs and
// nobody knows of it: Rex made one after its answer had been given up
// (launchWithin), or the daemon that asked for it was killed just then. The
// next start would run the harness a second time beside it, in one
// conversation. A tab that a person named so stays. Called without the lock,
// while a has no window and isn't getting one.
func (b *Broker) closeLeft(ctx context.Context, a *agent, rex driver.Rex, session, window string) {
	wins, err := rex.Layout(ctx, session)
	if err != nil {
		return
	}
	for _, w := range wins {
		if w.Label != window || len(w.Blocks) != 1 {
			continue
		}
		blk := w.Blocks[0]
		b.mu.Lock()
		known := b.byBlock[blk] != nil || a.deadLaunch.ID == blk || slices.ContainsFunc(b.crew(a), func(o *agent) bool {
			return o.tabs[blk] != "" || o.opened[blk] != "" || o.tabCmd[blk] != ""
		})
		b.mu.Unlock()
		if known {
			continue
		}
		if p, err := rex.Process(ctx, session, blk); err != nil || !p.Started || p.Shell || p.Exited {
			continue
		}
		detail := map[string]any{"session": session, "block": blk}
		if err := rex.CloseBlock(ctx, session, blk); err != nil {
			detail["error"] = err.Error()
		}
		b.mu.Lock()
		b.audit(audit.Entry{Kind: "left_window_closed", Agent: a.addr, Detail: detail})
		b.mu.Unlock()
	}
}

// closeLeftSoon is closeLeft for a launch that failed, whose window may be
// there, or may yet come.
func (b *Broker) closeLeftSoon(a *agent) {
	look := func() {
		b.mu.Lock()
		if b.closed || a.spawning || a.block.ID != "" || a.spec == nil || a.spec.RexInVM() {
			b.mu.Unlock()
			return
		}
		rex, label, window := b.rexOf(a), a.spec.RexSession(), a.spec.RexWindow()
		b.mu.Unlock()
		if session, ok, err := rex.FindSession(b.ctx, label); err == nil && ok {
			b.closeLeft(b.ctx, a, rex, session, window)
		}
	}
	b.clk.AfterFunc(0, look)
	b.clk.AfterFunc(launchWithin, look)
}
