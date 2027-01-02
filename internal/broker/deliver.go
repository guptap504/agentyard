package broker

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// Bracketed paste: one write of ESC[200~ … ESC[201~ then CR submits the
// envelope as exactly one message at every size tested (§3 guard 5).
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

func paste(text string) string { return pasteStart + text + pasteEnd + "\r" }

// typeInto writes data into an agent's own tab: the one way the broker
// types into a harness. It refuses a key the harness's adapter says never
// to send it (Context.NeverKeys: Ctrl-C quits some when they're idle),
// whatever its state; clean already strips them from an envelope, so this
// holds for any write added later too (§3 guard 7).
func typeInto(ctx context.Context, rex driver.Rex, block string, s *spec.Spec, data string) error {
	if k := contextOf(s).CheckKeys(data); k != "" {
		return fmt.Errorf("not typed: it holds %q, a key its harness must never get", k)
	}
	return rex.Write(ctx, block, data)
}

// header is the envelope's fixed first part. It can never begin with /, !
// or #, and the UserPromptSubmit hook that carries it confirms the send.
func header(kind, from, task string) string {
	return "[" + kind + " · from " + from + " · task " + task + "]"
}

// clean strips control characters (§3 guard 4): everything below space and
// DEL and C1, except newline and tab. A CR would submit early and an ESC
// could end the paste, so both go; CRLF and lone CR become newlines.
func clean(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// oneLine is a short single-line summary for badges and notices.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > n {
		s = string([]rune(s)[:n-1]) + "…"
	}
	return s
}

// newDelivery builds a delivery, falling back to a short notice when the
// envelope is past MaxInline (§3 guard 10); the full body is served by
// a2a_check_inbox.
func (b *Broker) newDelivery(kind, from string, t *Task, body string) *delivery {
	h := header(kind, from, t.ID)
	text := h + " " + clean(body)
	if len(text) > b.cfg.Options.MaxInline {
		text = fmt.Sprintf("%s %s (%d bytes; too long to paste: run a2a_check_inbox for the full text.)",
			h, oneLine(clean(body), 120), len(body))
	}
	return &delivery{kind: kind, task: t, from: from, header: h, text: text, summary: oneLine(clean(t.Message), 80), queued: b.clk.Now()}
}

// taskDelivery is a new task for its target.
func (b *Broker) taskDelivery(t *Task, land string) *delivery {
	if w := b.agents[t.To]; w != nil && w.worker != nil {
		return b.workerDelivery(w, t)
	}
	if t.From == CheckSender {
		return b.newDelivery(kindTask, t.From, t, t.Message+"\n\n"+checkTrailer(t.ID))
	}
	// A commit only when files change: a question needs none, and an
	// orchestrator has no project to commit to.
	where := "Do the work in your project. If you change files, commit on your current branch and put the commit SHA in the reply."
	if land == "branch" {
		where = fmt.Sprintf("Do the work in your project. If you change files, commit on a new branch agentyard/%s from the current HEAD (git switch -c agentyard/%s), leave it checked out, and name the branch and SHA in the reply.", t.ID, t.ID)
	}
	if main := config.MainOf(t.To); main != t.To { // it shares the folder, and its branch
		where = "Do the work in the folder you share. If you change files, commit only your own, by name, on the current branch, and put the commit SHA in the reply."
		if config.MainOf(t.From) == main {
			where = fmt.Sprintf("Do the work in the folder you share. Don't commit, unless this asks you to: `%s` does that. Name the files you changed in the reply.", main)
		}
	}
	if a := b.agents[t.To]; a != nil && a.spec != nil && a.spec.Kind == spec.KindOrchestrator && a.spec.Sub == "" {
		where = "Do it through the agents you coordinate."
	} else if a != nil && a.spec != nil && a.spec.Kind != spec.KindProject {
		where = "You have no project and nothing to commit: put what they need in the reply, as they can't see your files."
	}
	body := fmt.Sprintf("%s\n\n(agentyard: task %s from %s. %s When done, call a2a_reply once with task_id %q, a summary %s can act on, and artifacts {files, commit, branch, tests, deviations, breaking}: deviations is anything you did differently from what was asked, breaking is any contract change.)",
		t.Message, t.ID, t.From, where, t.ID, t.From)
	return b.newDelivery(kindTask, t.From, t, body)
}

// replyDelivery is a task's reply, or its failure, for the sender.
// Deviations and breaking changes come first (skeleton surprise 13).
func (b *Broker) replyDelivery(t *Task) *delivery {
	var body strings.Builder
	switch t.Status {
	case wire.TaskCompleted:
		if a := t.Artifact; a != nil && a.Breaking != "" {
			fmt.Fprintf(&body, "BREAKING: %s\n", a.Breaking)
		}
		if a := t.Artifact; a != nil && a.Deviations != "" {
			fmt.Fprintf(&body, "Deviations from what you asked: %s\n", a.Deviations)
		}
		body.WriteString(t.Summary)
		if a := t.Artifact; a != nil {
			if s := artifactLine(a); s != "" {
				body.WriteString("\nartifacts: " + s)
			}
		}
		fmt.Fprintf(&body, "\n(agentyard: this is %s's reply to your task %s. Continue your work with it.)", config.FirstOf(t.To), t.ID)
	default:
		fmt.Fprintf(&body, "(agentyard: your task %s for %s %s: %s)", t.ID, config.FirstOf(t.To), t.Status, t.Error)
	}
	return b.newDelivery(kindReply, config.FirstOf(t.To), t, body.String())
}

// tidyArtifacts drops what an agent writes for nothing ("none", "n/a"),
// so a reply doesn't carry "BREAKING: none".
func tidyArtifacts(a *wire.Artifacts) *wire.Artifacts {
	if a == nil {
		return nil
	}
	c := *a
	for _, f := range []*string{&c.Commit, &c.Branch, &c.Tests, &c.Deviations, &c.Breaking} {
		if nothing(*f) {
			*f = ""
		}
	}
	return &c
}

func nothing(s string) bool {
	switch strings.ToLower(strings.TrimRight(strings.TrimSpace(s), ".")) {
	case "", "none", "n/a", "na", "no", "nothing", "-", "null", "nil":
		return true
	}
	return false
}

func artifactLine(a *wire.Artifacts) string {
	var parts []string
	add := func(k, v string) {
		if v != "" {
			parts = append(parts, k+" "+v)
		}
	}
	add("commit", a.Commit)
	add("branch", a.Branch)
	if len(a.Files) > 0 {
		add("files", strings.Join(a.Files, ", "))
	}
	add("tests", a.Tests)
	return strings.Join(parts, "; ")
}

// cancelDelivery tells the target that a task it has was cancelled.
func (b *Broker) cancelDelivery(t *Task) *delivery {
	body := fmt.Sprintf("%s cancelled task %s. Stop working on it, and don't call a2a_reply for it.", t.From, t.ID)
	return b.newDelivery(kindCancel, t.From, t, body)
}

// enqueue adds a delivery for an agent. Callers hold mu.
func (b *Broker) enqueue(a *agent, d *delivery, front bool) {
	if front {
		a.queue = append([]*delivery{d}, a.queue...)
	} else {
		a.queue = append(a.queue, d)
	}
	b.audit(audit.Entry{Kind: "queued", Agent: a.addr, Task: d.taskID(), Trace: d.trace(), Detail: map[string]any{"kind": d.kind, "bytes": len(d.text), "redeliver": d.redeliver}})
}

// obsolete reports whether a queued delivery no longer needs typing: a
// reply the sender already read, or a task that closed before delivery.
func obsolete(d *delivery) bool {
	switch d.kind {
	case kindReply:
		return d.task.seen
	case kindTask, kindRemind:
		return !d.task.open()
	}
	return false
}

// pump moves an agent's queue forward as far as it can now.
func (b *Broker) pump(a *agent) {
	b.mu.Lock()
	if b.closed || a.pumping {
		a.again = a.pumping
		b.mu.Unlock()
		return
	}
	a.pumping = true
	b.mu.Unlock()
	for range 4 { // a drop or a checkpoint asks for another pass
		if !b.pumpOnce(a) {
			break
		}
	}
	b.syncBadge(a)
	b.mu.Lock()
	a.pumping = false
	again := a.again
	a.again = false
	b.mu.Unlock()
	if again {
		b.kick(a)
	}
}

// pumpOnce takes one delivery decision. It reports whether to look again
// at once.
func (b *Broker) pumpOnce(a *agent) bool {
	b.mu.Lock()
	if b.dispatches(a) { // an ephemeral project: its tasks go to workers
		b.mu.Unlock()
		return b.dispatchOnce(a)
	}
	now := b.clk.Now()
	if b.shares(a) {
		b.shareOut(a, now)
	}
	var d *delivery
	if a.inflight == nil && !a.spawning && len(a.queue) > 0 && !(b.shares(a) && a.queue[0].shared()) {
		d = a.queue[0]
	}
	if a.renew && a.block.ID != "" || b.renews(a, d, now) {
		b.mu.Unlock()
		return false // it comes back once its harness has ended
	}
	st := a.m.State(now)
	mayStart := b.mayStart(a, now) // no failed start holds it back (startfail.go)
	if st == state.Stopped && a.inflight == nil && !a.spawning && mayStart {
		if a.waiting = b.waitsTurn(a, d, now); a.waiting {
			b.mu.Unlock()
			return false
		}
	}
	if d == nil && a.relaunch && a.inflight == nil && !a.spawning && st == state.Stopped && mayStart {
		a.taken = true
		b.mu.Unlock()
		b.spawn(a, nil)
		return false
	}
	// Before typing into an agent, its pane is looked at: whether its
	// program is still there, and whether you're at it. Its screen isn't
	// read: the state is the harness's own signals.
	look := a.block.ID != "" && d != nil && (st == state.Idle || st == state.Waiting || d.forced)
	if d == nil {
		b.mu.Unlock()
		return false
	}
	block, rex := a.block, b.rexOf(a)
	b.mu.Unlock()

	var capt driver.Capture
	var view driver.View
	var capErr, viewErr error
	if look {
		capt, capErr = rex.Capture(b.ctx, block.ID) // for Exited alone
		if capErr == nil {
			view, viewErr = rex.View(b.ctx, block.SessionID)
		}
	}

	b.mu.Lock()
	now = b.clk.Now()
	if look && capErr == nil && a.block.ID == block.ID && capt.Exited {
		b.exited(a)
	}
	if len(a.queue) == 0 || a.queue[0] != d || a.inflight != nil {
		b.mu.Unlock()
		return false
	}
	pres := notFocused
	if look && viewErr == nil && capErr == nil {
		pres = b.presenceOf(a, view, now)
	}
	if pres != notFocused {
		b.touch(a, "focused") // a person is at the pane: idle_timeout no longer applies
	}
	st = a.m.State(now)
	signIn := a.signInFirst(st)
	if signIn {
		st = state.Blocked
	}
	act, reason := decide(decision{
		Seen:             obsolete(d),
		AwaitingApproval: d.kind == kindTask && d.task.Status == wire.TaskAwaitingApproval,
		Paused:           b.pausedFor(d),
		CanSpawn:         a.spec.Local() && !a.removed && mayStart && !a.exiting && d.task != nil && (d.kind == kindTask || !a.stoppedByUser || d.forced),
		State:            st,
		Reason:           a.m.Reason(now),
		Policy:           policyFor(a, d),
		Presence:         pres,
		Accepted:         d.accepted,
		Deferred:         d.deferred,
		Away:             d.deferred && now.Sub(later(a.lastHuman, d.deferredAt)) >= b.cfg.Options.DeferQuiet,
		Alive:            look && capErr == nil && !capt.Exited,
		Free:             a.m.Free(now),
		Forced:           d.forced,
		Dialog:           signIn || a.m.AtDialog(now),
		Settling:         now.Sub(a.upAt) < state.StableIdleFor,
		Unsent:           b.unsentIn(a, now),
	})
	d.asked = act == actAsk
	if act == actSpawn && b.waitsForRoom(a, d, now) {
		b.mu.Unlock()
		return false
	}
	a.roomSince = time.Time{}
	if act == actHold || act == actAsk {
		b.noteHold(a, d, act, reason, st, now)
	}
	switch act {
	case actDrop:
		a.queue = a.queue[1:]
		b.audit(audit.Entry{Kind: "dropped", Agent: a.addr, Task: d.taskID(), Trace: d.trace(), Detail: map[string]any{"kind": d.kind, "why": reason}})
		b.mu.Unlock()
		return true
	case actSpawn, actSend:
		if d.kind == kindTask && !d.task.checkpointed {
			b.mu.Unlock()
			b.checkpoint(a, d.task) // before the task, whichever way it goes in
			return true             // that took time: check everything again
		}
	}
	switch act {
	case actSpawn:
		a.queue = a.queue[1:]
		a.taken = true
		b.mu.Unlock()
		b.spawn(a, d)
		return false
	case actSend:
		a.queue = a.queue[1:]
		a.inflight = d
		a.used, d.here = true, true
		d.attempts++
		d.sentAt, d.launch, d.behind = now, false, st != state.Idle && st != state.Waiting
		a.unsent = false // what you'd left there went with it
		sp := a.spec
		b.mu.Unlock()
		err := typeInto(b.ctx, rex, block.ID, sp, paste(d.text))
		b.mu.Lock()
		if err != nil {
			if a.inflight == d {
				a.inflight = nil
				d.attempts--
				b.enqueue(a, d, true)
			}
			a.failure = "couldn't type into the pane: " + err.Error()
		} else {
			b.armConfirm(a, d, max(b.cfg.Options.ConfirmTimeout, a.upAt.Add(statusOf(sp).QueuesFor).Sub(now)))
			b.audit(audit.Entry{Kind: "typed", Agent: a.addr, Task: d.taskID(), Trace: d.trace(), Detail: map[string]any{"kind": d.kind, "bytes": len(d.text), "attempt": d.attempts}})
		}
		b.mu.Unlock()
		return false
	default: // hold or ask
		b.mu.Unlock()
		return false
	}
}

// presenceOf applies §3's "Human active": the pane is shown in the app or
// an attached terminal, and you typed in it within Options.TypingQuiet, or
// left text in it unsent. Callers hold mu.
func (b *Broker) presenceOf(a *agent, v driver.View, now time.Time) presence {
	if !v.Watched(a.block.ID) {
		return notFocused
	}
	if !a.lastKey.IsZero() && now.Sub(a.lastKey) < b.cfg.Options.TypingQuiet || b.unsentIn(a, now) {
		return humanActive
	}
	return focusedStill
}

// unsentIn says you left text in a's input box: keys with no Enter after
// them, within Options.UnsentFor. Callers hold mu.
func (b *Broker) unsentIn(a *agent, now time.Time) bool {
	return a.unsent && now.Sub(a.lastKey) < b.cfg.Options.UnsentFor
}

// armConfirm waits for the UserPromptSubmit carrying d's header. Callers
// hold mu.
func (b *Broker) armConfirm(a *agent, d *delivery, after time.Duration) {
	d.confirm = b.clk.AfterFunc(after, func() { b.unconfirmed(a, d) })
}

// unconfirmed handles a send whose UserPromptSubmit never came: retry once
// (through every guard again), then give up with an error badge (§3 guard
// 6).
func (b *Broker) unconfirmed(a *agent, d *delivery) {
	b.mu.Lock()
	if a.inflight != d {
		b.mu.Unlock()
		return
	}
	if d.behind {
		// The turn it was typed during may last hours. Once that's over, the
		// harness has as long to say it took it as any other time.
		st := a.m.State(b.clk.Now())
		d.behind = st == state.Working || st == state.Blocked
		b.armConfirm(a, d, b.cfg.Options.ConfirmTimeout)
		b.mu.Unlock()
		return
	}
	a.inflight = nil
	if d.attempts < 2 {
		b.enqueue(a, d, true)
		b.audit(audit.Entry{Kind: "unconfirmed", Agent: a.addr, Task: d.taskID(), Trace: d.trace(), Detail: map[string]any{"retry": true}})
		if d.kind == kindTask {
			b.taskEvent(a.addr, d.task, progress.StepTaskHeld, progress.Info, fmt.Sprintf("%s from %s: no UserPromptSubmit confirmed it; trying once more", d.task.ID, d.task.From), map[string]any{"reason": "unconfirmed"}, 0)
		}
	} else {
		if d.task != nil {
			a.failure = fmt.Sprintf("couldn't deliver %s: no UserPromptSubmit after %d tries", d.task.ID, d.attempts)
		}
		b.audit(audit.Entry{Kind: "undeliverable", Agent: a.addr, Task: d.taskID(), Trace: d.trace(), Detail: map[string]any{"kind": d.kind}})
		if d.kind == kindTask {
			b.failTask(d.task, "agentyard couldn't deliver it to "+a.addr)
		}
	}
	b.mu.Unlock()
	b.kick(a)
}

// confirmed handles a UserPromptSubmit: it confirms the in-flight delivery
// if it carries that delivery's header, and counts the turn against the
// agent's current task. Callers hold mu.
func (b *Broker) confirmed(a *agent, prompt string) {
	a.over = false
	if !a.agentyardPrompt(prompt) {
		a.byHand = true
		b.unremind(a)
		b.touch(a, "typed") // a person typed into the agent block
		a.killed = ""       // a new turn of theirs: it may delegate again
		a.unsent = false    // and sent what they'd typed
	}
	if a.inflight == nil {
		// One given up on that got in after all: a start's first prompt waits
		// behind the harness's own question (trust this folder?) for as long as
		// that does. Typed again, the agent would do it twice.
		for i, d := range a.queue {
			if d.attempts > 0 && strings.Contains(prompt, d.header) {
				a.queue, a.inflight = slices.Delete(a.queue, i, i+1), d
				break
			}
		}
	}
	if d := a.inflight; d != nil && strings.Contains(prompt, d.header) {
		if d.confirm != nil {
			d.confirm.Stop()
		}
		a.inflight, a.failure = nil, ""
		if d.kind == kindBrief {
			b.audit(audit.Entry{Kind: "delivered", Agent: a.addr, Detail: map[string]any{"kind": d.kind, "attempts": d.attempts}})
			return
		}
		a.turn, a.byHand = d, false
		t := d.task
		switch d.kind {
		case kindTask:
			if t.open() {
				t.Status, t.Updated = wire.TaskWorking, b.clk.Now()
				a.current, a.killed = t.ID, ""
			}
		case kindRemind:
			if t.open() {
				a.current = t.ID
			}
			b.taskEvent(a.addr, t, progress.StepTaskReminded, progress.Info, fmt.Sprintf("%s from %s: %s ended its turn without a reply, and was reminded", t.ID, t.From, a.addr), nil, 0)
		case kindReply:
			t.seen, t.read = true, true
			if t.ReplyVia == "" {
				t.ReplyVia = "typed"
			}
		}
		b.audit(audit.Entry{Kind: "delivered", Agent: a.addr, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"kind": d.kind, "attempts": d.attempts, "latency_ms": b.clk.Now().Sub(d.queued).Milliseconds()}})
		b.noteDelivered(a, d, b.clk.Now())
	}
	if t := b.tasks[a.current]; t != nil && t.open() {
		t.Turns++
		if max := b.mesh().Guardrails.MaxTurnsPerTask; max > 0 && t.Turns > max {
			b.failTask(t, fmt.Sprintf("max_turns_per_task (%d) reached", max))
			a.failure = fmt.Sprintf("%s stopped: max_turns_per_task (%d)", t.ID, max)
		}
	}
}

// --- badges (§3 "Badges") ---

// badgeFor is the agentyard badge an agent should show: a child status
// record (id=agentyard) beside the harness's own. "" means none. Callers hold mu.
func (b *Broker) badgeFor(a *agent, now time.Time) string {
	queued := 0
	var ask *delivery
	for _, d := range a.queue {
		if obsolete(d) || d.task == nil || d.kind == kindRemind {
			continue
		}
		queued++
		if d.asked && ask == nil {
			ask = d
		}
	}
	more := ""
	if queued > 0 {
		more = fmt.Sprintf(" · %d queued", queued)
	}
	switch {
	case a.failure != "":
		return osc7501("error", "", a.failure)
	case ask != nil:
		return osc7501("blocked", "question", fmt.Sprintf("%s → %s waiting: %s · agentyard accept %s", ask.from, ask.task.ID, ask.summary, ask.task.ID))
	case a.m.State(now) == state.Error && queued > 0:
		return osc7501("error", "", fmt.Sprintf("%d queued: the agent is in error", queued))
	}
	if t := b.tasks[a.current]; t != nil && t.open() {
		return osc7501("working", "", fmt.Sprintf("%s → %s: %s%s", t.From, t.ID, oneLine(t.Message, 80), more))
	}
	if queued > 0 {
		return osc7501("idle", "", fmt.Sprintf("%d queued", queued))
	}
	if b.notice != "" {
		return osc7501("error", "", b.notice)
	}
	return ""
}

// osc7501 encodes an agentyard child status record. msg is base64, so it
// can't break out of the sequence.
func osc7501(st, kind, msg string) string {
	s := "\x1b]7501;state=" + st
	if kind != "" {
		s += ":kind=" + kind
	}
	s += ":id=agentyard:app=agentyard:msg=" + base64.StdEncoding.EncodeToString([]byte(msg)) + "\x1b\\"
	return s
}

const clearBadge = "\x1b]7501;state=clear:id=agentyard\x1b\\"

// badgeArgv writes an OSC sequence to the harness's pty from a separate
// exec (P2: it never disturbs the harness's screen): the pty the agent's own
// SessionStart hook reported, if it's still a character device. With no
// tty known yet it falls back to the oldest harness process's stdin
// (Status.Process), which picks the wrong one when two share the VM
// (slice 3). The tty and the sequence are arguments, never interpolated
// into the script; the process name is the adapter's own constant.
func badgeArgv(tty, process, seq string) []string {
	if tty != "" {
		return []string{"sh", "-c", `[ -c "$1" ] && printf %s "$2" > "$1"`, "agentyard-badge", tty, seq}
	}
	return []string{"sh", "-c", `p=$(readlink /proc/$(pgrep -xo ` + process + `)/fd/0) && printf '%s' "$1" > "$p"`, "agentyard-badge", seq}
}

// syncBadge writes the agent's badge if it changed and the harness is up.
func (b *Broker) syncBadge(a *agent) {
	b.mu.Lock()
	now := b.clk.Now()
	st := a.m.State(now)
	up := a.block.ID != "" && st != state.Stopped && st != state.Building && st != state.Starting
	want := b.badgeFor(a, now)
	if !up || want == a.badge {
		b.mu.Unlock()
		return
	}
	vm, tty := vmName(a.spec), a.tty
	b.mu.Unlock()
	host := b.unisolated(a.spec)
	if tty == "" && (host || processOf(a.spec) == "") {
		return // pgrep on the host could find the user's own harness: no badge without the agent's tty
	}
	seq := want
	if seq == "" {
		seq = clearBadge
	}
	err := b.vmOf(a.spec).Exec(b.ctx, vm, badgeArgv(tty, processOf(a.spec), seq))
	b.mu.Lock()
	if err == nil {
		a.badge = want
	}
	b.mu.Unlock()
}

// checkpoint records the target's folder in git before an inbound task
// (§4.2), once per task. A folder that isn't a git repo, or a failing git,
// is audited but never blocks the task. Called without the lock.
func (b *Broker) checkpoint(a *agent, t *Task) {
	b.mu.Lock()
	t.checkpointed = true
	dir := a.spec.Path
	b.mu.Unlock()
	if dir == "" {
		return // it has no folder of its own
	}
	sha, err := b.cfg.Checkpoints.Checkpoint(b.ctx, dir, t.ID)
	b.mu.Lock()
	defer b.mu.Unlock()
	e := audit.Entry{Kind: "checkpoint", Agent: a.addr, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"sha": sha}}
	where := config.AbbrevPath(dir, b.mesh().Home)
	if err != nil {
		e.Detail = map[string]any{"error": err.Error()}
		b.taskEvent(a.addr, t, progress.StepTaskCheckpoint, progress.Info, fmt.Sprintf("%s from %s: no checkpoint of %s (%v); agentyard rollback won't have one", t.ID, t.From, where, err), map[string]any{progress.DetailError: err.Error()}, 0)
	} else {
		b.taskEvent(a.addr, t, progress.StepTaskCheckpoint, progress.OK, fmt.Sprintf("%s from %s: checkpointed %s at %s (agentyard rollback %s %s undoes the task)", t.ID, t.From, where, shortSHA(sha), a.addr, t.ID), map[string]any{"sha": sha, "ref": "refs/agentyard/checkpoints/" + t.ID}, 0)
	}
	t.Checkpoint = sha
	b.audit(e)
}

// policyFor is the inbound policy for a delivery. A brief or a reminder is
// never worth an ask: it waits until nobody is looking at the pane.
func policyFor(a *agent, d *delivery) string {
	if d.kind == kindBrief || d.kind == kindRemind {
		return "queue"
	}
	return a.policy().Inbound
}

// briefDelivery types the brief into an agent whose SessionStart was
// spooled while the broker was down, so its context never got one.
func (b *Broker) briefDelivery(a *agent) *delivery {
	h := "[" + kindBrief + "]"
	a.briefed = b.brief(a)
	return &delivery{kind: kindBrief, header: h, text: h + " " + clean(b.brief(a)), summary: "agentyard brief", queued: b.clk.Now()}
}

// agentyardPrompt reports whether a submitted prompt is one agentyard or
// the harness itself put in (an envelope agentyard typed or launched with, the
// brief, or a background task's notification), not one a person typed.
func (a *agent) agentyardPrompt(prompt string) bool {
	if slices.ContainsFunc(contextOf(a.spec).OwnPrompts, func(mark string) bool { return mark != "" && strings.Contains(prompt, mark) }) {
		return true
	}
	for _, k := range []string{kindTask, kindReply, kindCancel, kindRemind} {
		if strings.Contains(prompt, "["+k+" · from ") {
			return true
		}
	}
	return strings.Contains(prompt, "["+kindBrief+"]")
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// processOf is the process name of s's harness ("" with no adapter: no
// badge without a tty).
func processOf(s *spec.Spec) string { return statusOf(s).Process }
