package broker

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// ProgressFunc sends a progress notification to a waiting caller.
type ProgressFunc func(wire.ProgressParams)

func toolErr(format string, args ...any) error {
	return &wire.Error{Code: wire.CodeToolError, Message: fmt.Sprintf(format, args...)}
}

// Call runs one a2a_* tool for caller, the agent whose socket the call came
// in on. progress may be nil. A *wire.Error is the model-visible answer.
func (b *Broker) Call(ctx context.Context, caller, method string, params json.RawMessage, report ProgressFunc) (any, error) {
	b.mu.Lock()
	_, ok := b.agents[caller]
	if method == wire.MethodShellStart && ok {
		defer b.mu.Unlock()
		return wire.ShellStartResult{Commands: b.agents[caller].policy().ShellStart}, nil
	}
	werr := b.workerCall(caller, method)
	b.mu.Unlock()
	if !ok {
		return nil, toolErr("no local agent %s", caller)
	}
	if werr != nil {
		return nil, werr
	}
	msg := &wire.Message{Method: method, Params: params}
	switch method {
	case wire.MethodListPeers:
		return b.listPeers(caller), nil
	case wire.MethodSendTask:
		var p wire.SendTaskParams
		if err := msg.DecodeParams(&p); err != nil {
			return nil, err
		}
		return b.sendTask(ctx, caller, p, report)
	case wire.MethodGetTask:
		var p wire.TaskIDParams
		if err := msg.DecodeParams(&p); err != nil {
			return nil, err
		}
		return b.getTask(caller, p.TaskID), nil
	case wire.MethodCheckInbox:
		return b.checkInbox(caller), nil
	case wire.MethodReply:
		var p wire.ReplyParams
		if err := msg.DecodeParams(&p); err != nil {
			return nil, err
		}
		return b.reply(caller, p)
	case wire.MethodCancelTask:
		var p wire.TaskIDParams
		if err := msg.DecodeParams(&p); err != nil {
			return nil, err
		}
		return b.cancelTask(caller, p.TaskID)
	}
	if isAdmin(method) {
		return b.adminCall(ctx, caller, method, params)
	}
	if wire.IsCanvas(method) {
		return b.canvasCall(caller, method, params)
	}
	if wire.IsFiles(method) {
		return b.filesCall(caller, method, params)
	}
	if wire.IsResult(method) {
		return b.resultCall(caller, method, params)
	}
	if wire.IsConnector(method) {
		return b.connectorCall(ctx, caller, method, params)
	}
	if wire.IsBrowser(method) {
		return b.browserCall(ctx, caller, method, params)
	}
	return nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + method}
}

// listPeers is a2a_list_peers: cards for the caller's peers only (§4.1).
func (b *Broker) listPeers(caller string) []registry.AgentCard {
	live, _ := b.Live(context.Background())
	b.mu.Lock()
	cards := registry.Build(b.allSpecs(), live, b.mesh().Home)
	cards = registry.Visible(b.peersOf(caller), cards)
	b.mu.Unlock()
	out := make([]registry.AgentCard, 0, len(cards))
	for _, c := range cards {
		out = append(out, c.Agent())
	}
	return out
}

// sendTask is a2a_send_task.
func (b *Broker) sendTask(ctx context.Context, caller string, p wire.SendTaskParams, report ProgressFunc) (any, error) {
	p.Peer = config.FirstOf(p.Peer) // which of its instances takes it is ours to say
	wait := p.Wait == nil || *p.Wait
	timeout := b.cfg.Options.DefaultWait
	if p.Timeout > 0 {
		timeout = min(time.Duration(p.Timeout)*time.Second, b.cfg.Options.MaxWait)
	}

	b.mu.Lock()
	from := b.agents[caller]
	// A harness may cap a caller's wait=true (one cancelled any MCP call
	// at 3 minutes, progress or not, with no background to hand it to, P9): the
	// call returns first, with the task id, and the reply is typed in
	// (§4.2).
	if c := contextOf(from.spec).WaitCap; wait && c > 0 && timeout > c {
		timeout = c
	}
	peers := b.peersOf(caller)
	if !slices.Contains(peers, p.Peer) && !(b.mesh().MayMessage(caller, p.Peer) && b.agents[p.Peer] != nil) {
		b.mu.Unlock()
		return nil, toolErr("%q isn't one of your peers%s. Your peers: %s", p.Peer, bareHint(p.Peer, peers), listOr(peers, "none"))
	}
	target := b.agents[p.Peer]
	var remote *spec.Spec // a peer on another host (remote.go)
	if target == nil {
		if remote = b.remoteSpec(p.Peer); remote == nil {
			b.mu.Unlock()
			return nil, toolErr("%s isn't an agent in this mesh any more", p.Peer)
		}
	} else if target.removed {
		b.mu.Unlock()
		return nil, toolErr("%s was removed from the mesh and takes no new tasks", p.Peer)
	}
	if strings.TrimSpace(p.Message) == "" {
		b.mu.Unlock()
		return nil, toolErr("message is empty: say what you need %s to do", p.Peer)
	}
	if why := b.noRoom(caller, len(p.Message)); why != "" {
		b.mu.Unlock()
		b.audit(audit.Entry{Kind: "guardrail", Agent: caller, Detail: map[string]any{"limit": "room", "to": p.Peer}})
		return nil, toolErr("refused: %s", why)
	}
	// Trace stamping: from the sender's current task, never from the agent.
	trace, hop := "", 1
	if parent := b.tasks[from.current]; parent != nil && parent.open() {
		trace, hop = parent.Trace, parent.Hop+1
	} else if why := killRefusal(from); why != "" {
		b.mu.Unlock()
		b.audit(audit.Entry{Kind: "guardrail", Agent: caller, Trace: from.killed, Detail: map[string]any{"limit": "killed", "to": p.Peer}})
		return nil, toolErr("%s", why)
	}
	g := b.mesh().Guardrails
	if trace != "" && g.MaxHops > 0 && hop > g.MaxHops {
		b.mu.Unlock()
		b.audit(audit.Entry{Kind: "guardrail", Agent: caller, Trace: trace, Detail: map[string]any{"limit": "max_hops", "to": p.Peer}})
		return nil, toolErr("refused: trace %s is already %d hops deep (max_hops %d). Do the work yourself or reply with what you have.", trace, hop-1, g.MaxHops)
	}
	if trace != "" && g.MaxTasksPerTrace > 0 && b.traces[trace] >= g.MaxTasksPerTrace {
		b.mu.Unlock()
		b.audit(audit.Entry{Kind: "guardrail", Agent: caller, Trace: trace, Detail: map[string]any{"limit": "max_tasks_per_trace", "to": p.Peer}})
		return nil, toolErr("refused: trace %s already has %d tasks (max_tasks_per_trace %d)", trace, b.traces[trace], g.MaxTasksPerTrace)
	}
	if trace == "" {
		b.nTrace++
		trace = fmt.Sprintf("tr-%d", b.nTrace)
	}
	b.nTask++
	now := b.clk.Now()
	t := &Task{
		ID: fmt.Sprintf("t-%d", b.nTask), From: caller, To: p.Peer, Message: p.Message,
		Trace: trace, Hop: hop, Status: wire.TaskSubmitted, Created: now, Updated: now,
		ToolUseID: p.ToolUseID, done: make(chan struct{}), nudge: make(chan struct{}, 1),
	}
	if target != nil && target.policy().Approval && config.MainOf(caller) != config.MainOf(p.Peer) { // between an agent and its subagents nobody asks
		t.Status = wire.TaskAwaitingApproval
	}
	b.tasks[t.ID] = t
	b.traces[trace]++
	b.audit(audit.Entry{Kind: "task_created", Agent: caller, Task: t.ID, Trace: trace, Detail: map[string]any{
		"to": p.Peer, "hop": hop, "wait": wait, "timeout_s": int(timeout.Seconds()), "tool_use_id": p.ToolUseID, "bytes": len(p.Message),
	}})
	cdetail := map[string]any{"hop": hop, "wait": wait, "timeout_s": int(timeout.Seconds()), "preview": oneLine(clean(p.Message), 80), "bytes": len(p.Message)}
	b.taskEvent(p.Peer, t, progress.StepTaskCreated, progress.Start, fmt.Sprintf("%s from %s: %s", t.ID, caller, preview(p.Message)), cdetail, 0)
	if t.Status == wire.TaskAwaitingApproval {
		b.taskEvent(p.Peer, t, progress.StepTaskApproval, progress.Info, fmt.Sprintf("%s from %s waits for your approval: %s is approval_required (agentyard approve %s, or agentyard deny %s)", t.ID, caller, p.Peer, t.ID, t.ID), map[string]any{"reason": "approval_required"}, 0)
	}
	paused := b.pausedTrace(trace)
	if remote != nil {
		paused = false // the owning host's pause applies there
	} else {
		b.enqueue(target, b.taskDelivery(t, target.policy().Land), false)
	}
	b.persistLocked()
	// The task as sent, for a call that doesn't wait: once unlocked, the
	// peer's progress (over the link) and its reply change it.
	sent := t.view()
	b.mu.Unlock()
	if remote != nil {
		if err := b.sendRemote(t, remote); err != nil {
			b.publish()
			return nil, err
		}
	} else {
		b.kick(target)
	}
	b.publish()

	if !wait {
		v := sent
		v.Message = ""
		v.Note = fmt.Sprintf("Sent. %s's reply will be typed into your pane as a message starting [a2a reply · from %s · task %s]; don't poll for it.", p.Peer, p.Peer, t.ID)
		switch {
		case remote != nil:
			v.Note = fmt.Sprintf("Sent to host %s. %s", remote.Host, v.Note)
		case sent.Status == wire.TaskAwaitingApproval:
			v.Note = fmt.Sprintf("Sent, but %s is approval_required: it waits for the user's approval in agentyard (agentyard approve %s). ", p.Peer, t.ID) + v.Note
		case paused:
			v.Note = "Sent, but agentyard delivery is paused by the user: it's queued until they resume. " + v.Note
		}
		return v, nil
	}
	return b.wait(ctx, t, timeout, report)
}

// wait holds a2a_send_task open until the reply, the cap or the caller
// leaving. Progress goes out every ProgressEvery with the peer's live state;
// the first one carries the task id. The task outlives the wait: a reply
// that comes after the caller left is typed in (§4.2).
func (b *Broker) wait(ctx context.Context, t *Task, timeout time.Duration, report ProgressFunc) (any, error) {
	b.mu.Lock()
	start := b.clk.Now()
	t.waiters++
	first := fmt.Sprintf("task %s sent to %s (%s)", t.ID, config.FirstOf(t.To), b.peerState(t))
	if note := b.holdNote(t); note != "" {
		first = fmt.Sprintf("task %s sent to %s: %s", t.ID, config.FirstOf(t.To), note)
	}
	b.mu.Unlock()
	send := func(msg string, first bool) {
		if report == nil {
			return
		}
		p := wire.ProgressParams{Progress: b.clk.Now().Sub(start).Seconds() + 1, Message: msg}
		if first {
			p.TaskID = t.ID
		}
		report(p)
	}
	capped := make(chan struct{})
	capTimer := b.clk.AfterFunc(timeout, func() { close(capped) })
	defer capTimer.Stop()
	var tickMu sync.Mutex
	var ticker Timer
	var tick func()
	tick = func() {
		b.mu.Lock()
		if !t.open() || b.closed {
			b.mu.Unlock()
			return
		}
		msg := fmt.Sprintf("%s: %s · task %s · %s", config.FirstOf(t.To), b.peerState(t), t.ID, b.clk.Now().Sub(start).Round(time.Second))
		b.mu.Unlock()
		send(msg, false)
		tickMu.Lock()
		if ticker != nil {
			ticker = b.clk.AfterFunc(b.cfg.Options.ProgressEvery, tick)
		}
		tickMu.Unlock()
	}
	tickMu.Lock()
	ticker = b.clk.AfterFunc(b.cfg.Options.ProgressEvery, tick)
	tickMu.Unlock()
	defer func() {
		tickMu.Lock()
		ticker.Stop()
		ticker = nil
		tickMu.Unlock()
	}()
	send(first, true) // after the timers are armed, so a test clock can't slip past them

wait:
	for {
		select {
		case <-t.done:
		case <-capped:
		case <-ctx.Done():
		case <-t.nudge: // the remote side has news (remote.go): say it now
			b.mu.Lock()
			if !t.open() || b.closed {
				b.mu.Unlock()
				continue
			}
			msg := fmt.Sprintf("%s: %s · task %s · %s", config.FirstOf(t.To), b.peerState(t), t.ID, b.clk.Now().Sub(start).Round(time.Second))
			b.mu.Unlock()
			send(msg, false)
			continue
		}
		break wait
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	t.waiters--
	elapsed := int(b.clk.Now().Sub(start).Seconds())
	switch {
	case ctx.Err() != nil:
		// The waiter went (Esc, TaskStop, a dropped connection). The task
		// goes on; its reply is typed in.
		if t.Status == wire.TaskCompleted && t.waiters == 0 && !t.seen {
			b.queueReply(t)
		}
		b.audit(audit.Entry{Kind: "waiter_gone", Agent: t.From, Task: t.ID, Trace: t.Trace})
		if t.open() && !b.closed {
			b.taskEvent(t.From, t, progress.StepTaskWaitEnded, progress.Info, fmt.Sprintf("%s to %s: %s's waiting call ended after %s (it left); the reply will be typed into its pane", t.ID, config.FirstOf(t.To), t.From, progress.Short(time.Duration(elapsed)*time.Second)), map[string]any{"why": "caller_left", "elapsed_s": elapsed}, 0)
		}
		return nil, ctx.Err()
	case t.Status == wire.TaskCompleted:
		t.seen, t.ReplyVia = true, "tool_result"
		b.audit(audit.Entry{Kind: "reply_returned", Agent: t.From, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"elapsed_s": elapsed}})
		b.taskEvent(t.From, t, progress.StepTaskReturned, progress.OK, fmt.Sprintf("%s to %s: reply returned to %s's waiting a2a_send_task after %s", t.ID, config.FirstOf(t.To), t.From, progress.Short(time.Duration(elapsed)*time.Second)), map[string]any{"via": "tool_result", "elapsed_s": elapsed}, 0)
		v := t.view()
		v.Message, v.ElapsedS = "", elapsed
		return v, nil
	case !t.open():
		// Failed or cancelled: the caller has it now, so it's never typed.
		t.seen = true
		if t.ReplyVia == "" {
			t.ReplyVia = "tool_result"
		}
		b.audit(audit.Entry{Kind: "reply_returned", Agent: t.From, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"elapsed_s": elapsed, "status": t.Status}})
		b.taskEvent(t.From, t, progress.StepTaskReturned, progress.OK, fmt.Sprintf("%s to %s: the %s went back as %s's waiting a2a_send_task result", t.ID, config.FirstOf(t.To), t.Status, t.From), map[string]any{"via": "tool_result", "elapsed_s": elapsed, "status": t.Status}, 0)
		v := t.view()
		v.Message, v.ElapsedS = "", elapsed
		return v, nil
	default: // the cap
		b.audit(audit.Entry{Kind: "wait_capped", Agent: t.From, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"after_s": elapsed}})
		b.taskEvent(t.From, t, progress.StepTaskWaitEnded, progress.Info, fmt.Sprintf("%s to %s: %s's waiting call timed out after %s; %s is still on it, and the reply will be typed into %s's pane", t.ID, config.FirstOf(t.To), t.From, progress.Short(time.Duration(elapsed)*time.Second), config.FirstOf(t.To), t.From), map[string]any{"why": "timeout", "elapsed_s": elapsed}, 0)
		return wire.Task{
			TaskID: t.ID, Status: wire.TaskWorking, From: t.From, To: config.FirstOf(t.To), PeerState: b.peerState(t), ElapsedS: elapsed,
			Trace: t.Trace, Hop: t.Hop,
			Note: fmt.Sprintf("%s is still working on it. Its reply will be typed into your pane as a message when it's done; don't poll.", config.FirstOf(t.To)),
		}, nil
	}
}

// peerState is the target's live state for progress and get_task, e.g.
// "working · Editing main.go". Callers hold mu.
func (b *Broker) peerState(t *Task) string {
	if note := b.holdNote(t); note != "" {
		return note // agentyard holds it: approval, accept, defer or pause
	}
	a := b.agents[t.To]
	if a == nil {
		if host := hostOf(t.To); host != "" {
			return b.remotePeerState(t, host)
		}
		return "unknown"
	}
	now := b.clk.Now()
	st := a.m.State(now)
	s := string(st)
	switch {
	case a.spawning && st == state.Stopped:
		s = "starting"
	case st == state.Building:
		s = "building its template…"
	case st == state.Stopped && a.startNote(now) != "":
		s = a.startNote(now) // its start failed: why, and whether it's retried
	}
	if msg := a.m.Msg(); msg != "" && (st == state.Working || st == state.Blocked) {
		s += " · " + oneLine(msg, 100)
	}
	if t.open() && b.pausedTrace(t.Trace) {
		s += " (agentyard delivery is paused by you)"
	}
	return s
}

// queueReply types a closed task's reply (or failure) into its sender.
// Callers hold mu.
func (b *Broker) queueReply(t *Task) {
	a := b.agents[t.From]
	if a == nil || t.seen {
		return
	}
	for _, d := range a.queue {
		if d.kind == kindReply && d.task == t {
			return
		}
	}
	b.enqueue(a, b.replyDelivery(t), false)
	b.kick(a)
}

// failTask closes a task with an error and tells its sender. Callers hold
// mu.
func (b *Broker) failTask(t *Task, why string) {
	if !t.open() {
		return
	}
	t.Status, t.Error, t.Updated = wire.TaskFailed, why, b.clk.Now()
	t.closeWaiters()
	if a := b.agents[t.To]; a != nil && a.current == t.ID {
		a.current = ""
	}
	b.remoteNudgeLocked()
	b.audit(audit.Entry{Kind: "task_failed", Agent: t.To, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"why": why}})
	b.taskEvent(t.To, t, progress.StepTaskFailed, progress.Fail, fmt.Sprintf("%s from %s failed: %s", t.ID, t.From, why), map[string]any{progress.DetailError: why}, 0)
	if t.waiters == 0 {
		b.queueReply(t)
	}
}

// getTask is a2a_get_task. No id, or one the caller can't see (often
// one of its harness's own background tasks), lists the caller's open tasks.
func (b *Broker) getTask(caller, id string) any {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tasks[id]
	if t == nil || (t.From != caller && t.To != caller) {
		note := "Your open agentyard tasks."
		if id != "" {
			not := ""
			if a := b.agents[caller]; a != nil {
				if own := contextOf(a.spec).OwnTaskID; own != "" {
					not = " (not " + own + ")"
				}
			}
			note = fmt.Sprintf("No task %q is visible to you. agentyard task ids look like t-N%s. Your open tasks:", id, not)
		}
		return wire.OpenTasks{Note: note, Tasks: b.openTasks(caller)}
	}
	v := t.view()
	if t.open() {
		v.PeerState = b.peerState(t)
	}
	if t.From == caller && !t.open() {
		b.markRead(t)
	}
	return v
}

// markRead records that the sender read a closed task's result through a
// tool, so its queued typed copy is dropped (§3 guard 8). Callers hold mu.
func (b *Broker) markRead(t *Task) {
	if !t.seen {
		b.audit(audit.Entry{Kind: "reply_seen", Agent: t.From, Task: t.ID, Trace: t.Trace})
		b.taskEvent(t.From, t, progress.StepTaskReturned, progress.OK, fmt.Sprintf("%s to %s: %s read its %s through a tool", t.ID, t.To, t.From, t.Status), map[string]any{"via": "read"}, 0)
	}
	t.seen, t.read = true, true
	if t.ReplyVia == "" {
		t.ReplyVia = "read"
	}
	if a := b.agents[t.From]; a != nil {
		b.kick(a)
	}
}

// openTasks is every open task the agent sent or received. Callers hold mu.
func (b *Broker) openTasks(addr string) []wire.Task {
	out := []wire.Task{}
	for _, t := range b.sortedTasks() {
		if t.open() && (t.From == addr || t.To == addr) {
			v := t.view()
			v.Message = oneLine(t.Message, 200)
			v.PeerState = b.peerState(t)
			out = append(out, v)
		}
	}
	return out
}

func (b *Broker) sortedTasks() []*Task {
	out := make([]*Task, 0, len(b.tasks))
	for _, t := range b.tasks {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return taskNum(out[i].ID) < taskNum(out[j].ID) })
	return out
}

func taskNum(id string) int {
	var n int
	fmt.Sscanf(id, "t-%d", &n)
	return n
}

// checkInbox is a2a_check_inbox: full bodies of open tasks for the caller
// and of replies it hasn't read through a tool yet. A reply that went back
// as a tool result is listed too, since a written result isn't proof it
// was read.
func (b *Broker) checkInbox(caller string) wire.Inbox {
	b.mu.Lock()
	defer b.mu.Unlock()
	in := wire.Inbox{Tasks: []wire.Task{}, Replies: []wire.Task{}, Open: []wire.Task{}}
	for _, t := range b.sortedTasks() {
		switch {
		case t.To == caller && t.open() && t.Status != wire.TaskAwaitingApproval:
			in.Tasks = append(in.Tasks, t.view())
		case t.From == caller && !t.open() && !t.read:
			in.Replies = append(in.Replies, t.view())
			b.markRead(t)
		case t.From == caller && t.open():
			v := t.view()
			v.PeerState = b.peerState(t)
			in.Open = append(in.Open, v)
		}
	}
	return in
}

// reply is a2a_reply.
func (b *Broker) reply(caller string, p wire.ReplyParams) (any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tasks[p.TaskID]
	if t == nil || t.To != caller {
		var mine []string
		for _, o := range b.openTasks(caller) {
			if t := b.tasks[o.TaskID]; t.To == caller {
				mine = append(mine, o.TaskID+" from "+o.From)
			}
		}
		return nil, toolErr("no task %q addressed to you. Tasks you have open: %s", p.TaskID, listOr(mine, "none"))
	}
	if !t.open() {
		return nil, toolErr("task %s is already %s; nothing to reply to", t.ID, t.Status)
	}
	if strings.TrimSpace(p.Summary) == "" {
		return nil, toolErr("summary is empty: say what you did, so %s can act on it", t.From)
	}
	if len(p.Summary)+artifactBytes(p.Artifacts) > maxMessage {
		return nil, toolErr("the reply is longer than 1 MB: put the text in a file and say where it is")
	}
	if res, held := b.holdWorkerReply(caller, t, p); held {
		return res, nil // sent once its commits have landed (worker.go)
	}
	t.Status, t.Summary, t.Artifact, t.Updated = wire.TaskCompleted, p.Summary, tidyArtifacts(p.Artifacts), b.clk.Now()
	if a := b.agents[caller]; a.current == t.ID {
		a.current = ""
	}
	detail := map[string]any{"tool_use_id": p.ToolUseID, "waiter": t.waiters > 0, "turns": t.Turns}
	if p.Artifacts != nil {
		detail["commit"], detail["breaking"], detail["deviations"] = p.Artifacts.Commit, p.Artifacts.Breaking != "", p.Artifacts.Deviations != ""
	}
	b.audit(audit.Entry{Kind: "replied", Agent: caller, Task: t.ID, Trace: t.Trace, Detail: detail})
	took := t.Updated.Sub(t.Created)
	rdetail := map[string]any{"waiter": t.waiters > 0, "turns": t.Turns, "elapsed_ms": took.Milliseconds()}
	if a := p.Artifacts; a != nil {
		rdetail["commit"], rdetail["breaking"], rdetail["deviations"] = a.Commit, a.Breaking != "", a.Deviations != ""
	}
	b.taskEvent(caller, t, progress.StepTaskReplied, progress.OK, replyMsg(t, took), rdetail, took)
	b.checkLater(t)
	t.closeWaiters()
	b.remoteNudgeLocked()
	if t.waiters == 0 {
		b.queueReply(t) // nobody's waiting in a call: type it in
	}
	b.kick(b.agents[caller])
	return wire.ReplyResult{OK: true, TaskID: t.ID, DeliveredTo: t.From}, nil
}

// cancelTask is a2a_cancel_task: the only way to stop a peer's work.
// Cancelling a wait never does this.
func (b *Broker) cancelTask(caller, id string) (any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tasks[id]
	if t == nil || t.From != caller {
		return nil, toolErr("no task %q sent by you", id)
	}
	if !t.open() {
		return nil, toolErr("task %s is already %s", t.ID, t.Status)
	}
	b.cancelLocked(t, "cancelled by "+caller)
	return t.view(), nil
}

// cancelLocked closes an open task as cancelled; its sender knows. A
// target already working on it is told. Callers hold mu.
func (b *Broker) cancelLocked(t *Task, why string) {
	delivered := t.Status == wire.TaskWorking
	t.Status, t.Error, t.Updated = wire.TaskCanceled, why, b.clk.Now()
	t.seen, t.read = true, true // the sender knows
	t.closeWaiters()
	target := b.agents[t.To]
	if target != nil && target.current == t.ID {
		target.current = ""
	}
	if delivered && target != nil {
		b.enqueue(target, b.cancelDelivery(t), false)
	}
	if target == nil {
		b.remoteCancelLocked(t, why) // a task on another host: it's told over the link
	}
	b.remoteNudgeLocked()
	b.audit(audit.Entry{Kind: "task_canceled", Agent: t.From, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"delivered": delivered, "why": why}})
	b.taskEvent(t.To, t, progress.StepTaskCancelled, progress.Info, fmt.Sprintf("%s from %s: %s", t.ID, t.From, why)+stopTurnHint(target, b.clk.Now()), map[string]any{"delivered": delivered}, 0)
	if target != nil {
		b.kick(target)
	}
}

// --- host-side controls (agentyard accept / approve / deny) ---

// Accept hands a held delivery to its agent (agentyard accept): it skips the
// inbound policy, never the send guards.
func (b *Broker) Accept(taskID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range b.agentList() {
		for _, d := range a.queue {
			if d.taskID() == taskID && taskID != "" {
				if d.kind == kindTask && d.task.Status == wire.TaskAwaitingApproval {
					return fmt.Errorf("%s is waiting for approval, not for accept: agentyard approve %s (or deny)", taskID, taskID)
				}
				d.accepted, d.deferred = true, false
				b.audit(audit.Entry{Kind: "accepted", Agent: a.addr, Task: taskID, Trace: d.task.Trace})
				if d.kind == kindTask {
					b.taskEvent(a.addr, d.task, progress.StepTaskHeld, progress.Info, fmt.Sprintf("%s from %s: accepted by you; it's typed into %s once the guards pass", taskID, d.task.From, a.addr), map[string]any{"reason": "accepted"}, 0)
				}
				b.kick(a)
				return nil
			}
		}
	}
	return b.notQueued(taskID)
}

// SendNow types a queued message in now, whatever its agent is doing: a task
// into the agent it's for, or its reply into the one that sent it. It's the
// user's to ask, never an agent's. The note says what it still waits for, if
// it does.
func (b *Broker) SendNow(taskID string) (note string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range b.agentList() {
		if d := a.inflight; d != nil && taskID != "" && d.taskID() == taskID {
			return a.addr + " has it already, and gets to it as soon as it can.", nil
		}
		i := slices.IndexFunc(a.queue, func(d *delivery) bool { return taskID != "" && d.taskID() == taskID && !obsolete(d) })
		if i < 0 {
			continue
		}
		d := a.queue[i]
		if d.kind == kindTask && d.task.Status == wire.TaskAwaitingApproval {
			return "", fmt.Errorf("%s needs your approval first", taskID)
		}
		if b.dispatches(a) {
			return "", fmt.Errorf("%s waits for a worker of %s: each does one task at a time", taskID, a.addr)
		}
		a.queue = slices.Delete(a.queue, i, i+1)
		first := 0
		for first < len(a.queue) && a.queue[first].forced {
			first++
		}
		a.queue = slices.Insert(a.queue, first, d)
		d.forced, d.deferred, d.asked = true, false, false
		a.startFail, a.retryAfter = nil, time.Time{} // you ask: try now, whatever failed before
		b.audit(audit.Entry{Kind: "send_now", Agent: a.addr, Task: taskID, Trace: d.trace(), Detail: map[string]any{"kind": d.kind, "state": string(a.m.State(b.clk.Now()))}})
		b.kick(a)
		return b.forcedNote(a), nil
	}
	return "", b.notQueued(taskID)
}

// forcedNote is what a message you sent now waits for, or what its agent
// does with it. Callers hold mu.
func (b *Broker) forcedNote(a *agent) string {
	now := b.clk.Now()
	switch st := a.m.State(now); {
	case a.m.AtDialog(now):
		return a.addr + " has a question up in its window: the message goes in once you've answered it."
	case a.inflight != nil:
		return "The message goes in right after the one " + a.addr + " is taking."
	case a.spawning, st == state.Building, st == state.Starting, a.m.Reason(now) == state.ReasonStartTimeout:
		return a.addr + " is starting: the message goes in once it's up."
	case st == state.Stopped:
		return a.addr + " isn't running: this starts it with the message."
	case st == state.Working:
		return a.addr + " is in the middle of a turn: it has the message, and takes it up as soon as it can."
	}
	return ""
}

// queuedKind is the Queued field of a task in the task list: whether its
// message or its reply still waits to be typed in, and may be sent now.
// Callers hold mu.
func (b *Broker) queuedKind(t *Task) string {
	if t.Status == wire.TaskAwaitingApproval {
		return ""
	}
	if a := b.agents[t.To]; a != nil && !b.dispatches(a) {
		for _, d := range a.queue {
			if d.task == t && d.kind == kindTask && !obsolete(d) {
				return "message"
			}
		}
	}
	if a := b.agents[t.From]; a != nil && !b.dispatches(a) {
		for _, d := range a.queue {
			if d.task == t && d.kind == kindReply && !obsolete(d) {
				return "reply"
			}
		}
	}
	if _, _, ok := b.queuedAfar(t); ok {
		return "message"
	}
	return ""
}

// queuedAfar is a task still waiting on the machine it was sent to, which
// queues it, and its id there. Callers hold mu.
func (b *Broker) queuedAfar(t *Task) (host, id string, ok bool) {
	host = hostOf(t.To)
	return host, t.RemoteID, host != "" && b.rs != nil && b.rs.up[host] && t.RemoteID != "" && t.Status == wire.TaskSubmitted
}

// QueuedAfar is queuedAfar of a task's id.
func (b *Broker) QueuedAfar(taskID string) (host, id string, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if t := b.tasks[taskID]; t != nil {
		return b.queuedAfar(t)
	}
	return "", "", false
}

// notQueued is the error for accept or defer of a task with nothing
// queued. Callers hold mu.
func (b *Broker) notQueued(taskID string) error {
	t := b.tasks[taskID]
	switch {
	case t == nil:
		return fmt.Errorf("no task %s (agentyard status lists them)", taskID)
	case !t.open():
		return fmt.Errorf("task %s is already %s", taskID, t.Status)
	case t.Status == wire.TaskWorking:
		return fmt.Errorf("task %s was delivered already: %s is working on it", taskID, t.To)
	}
	return fmt.Errorf("nothing queued for task %s", taskID)
}

// Defer puts a task that's waiting for agentyard accept back in the queue
// (agentyard defer): it's typed in by itself once the agent is idle and
// nobody has been at its pane for Options.DeferQuiet, with no more asking.
func (b *Broker) Defer(taskID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range b.agentList() {
		for _, d := range a.queue {
			if d.taskID() != taskID || taskID == "" {
				continue
			}
			if d.kind == kindTask && d.task.Status == wire.TaskAwaitingApproval {
				return fmt.Errorf("%s is waiting for approval: agentyard approve %s or agentyard deny %s", taskID, taskID, taskID)
			}
			now := b.clk.Now()
			d.deferred, d.deferredAt, d.accepted, d.asked = true, now, false, false
			b.audit(audit.Entry{Kind: "deferred", Agent: a.addr, Task: taskID, Trace: d.trace(), Detail: map[string]any{"kind": d.kind}})
			if d.kind == kindTask {
				b.taskEvent(a.addr, d.task, progress.StepTaskHeld, progress.Info,
					fmt.Sprintf("%s from %s deferred by you: typed into %s once it's idle and nobody has been at its pane for %s (agentyard accept %s hands it over sooner)", taskID, d.task.From, a.addr, progress.Short(b.cfg.Options.DeferQuiet), taskID),
					map[string]any{"reason": "deferred"}, 0)
			}
			b.kick(a)
			return nil
		}
	}
	return b.notQueued(taskID)
}

// Approve lets a task for an approval_required agent through.
func (b *Broker) Approve(taskID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tasks[taskID]
	if t == nil || t.Status != wire.TaskAwaitingApproval {
		return fmt.Errorf("task %s isn't awaiting approval", taskID)
	}
	if t.Admin != nil {
		b.approveAdmin(t) // an orchestrator's request: run it
		return nil
	}
	t.Status, t.approved, t.Updated = wire.TaskSubmitted, true, b.clk.Now()
	b.audit(audit.Entry{Kind: "approved", Agent: t.To, Task: t.ID, Trace: t.Trace})
	b.taskEvent(t.To, t, progress.StepTaskApproval, progress.OK, fmt.Sprintf("%s from %s: approved by you; it goes to %s now", t.ID, t.From, t.To), map[string]any{"approved": true}, 0)
	b.kick(b.agents[t.To])
	return nil
}

// Deny refuses a task awaiting approval; its sender is told.
func (b *Broker) Deny(taskID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tasks[taskID]
	if t == nil || t.Status != wire.TaskAwaitingApproval {
		return fmt.Errorf("task %s isn't awaiting approval", taskID)
	}
	if t.Admin != nil {
		if a := b.agents[t.From]; a != nil && t.Admin.Method == methodApproveRepo {
			a.deniedRepo = &repoNo{Asks: t.Admin.Asks} // not asked again for this
		}
		b.audit(audit.Entry{Kind: "denied", Agent: t.From, Task: t.ID, Trace: t.Trace})
		b.taskEvent(t.From, t, progress.StepTaskApproval, progress.Fail, fmt.Sprintf("%s from %s: denied by you; %s is told", t.ID, t.From, t.From), map[string]any{"approved": false}, 0)
		b.failTask(t, deniedAdmin)
		b.persistLocked()
		return nil
	}
	b.audit(audit.Entry{Kind: "denied", Agent: t.To, Task: t.ID, Trace: t.Trace})
	b.taskEvent(t.To, t, progress.StepTaskApproval, progress.Fail, fmt.Sprintf("%s from %s: denied by you; %s is told", t.ID, t.From, t.From), map[string]any{"approved": false}, 0)
	b.failTask(t, "denied by the host user")
	b.kick(b.agents[t.To])
	return nil
}

// Tasks lists every task (for `agentyard status`).
func (b *Broker) Tasks() []wire.Task {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []wire.Task
	for _, t := range b.sortedTasks() {
		v := b.listView(t)
		v.Message = oneLine(t.Message, 80)
		out = append(out, v)
	}
	return out
}

func (b *Broker) allSpecs() []*spec.Spec { return slices.Concat(b.specs, b.remoteSubs()) }

func (b *Broker) specOf(addr string) *spec.Spec {
	for _, s := range b.allSpecs() {
		if s.Address() == addr {
			return s
		}
	}
	return nil
}

func listOr(list []string, none string) string {
	if len(list) == 0 {
		return none
	}
	return strings.Join(list, ", ")
}

// stopTurnHint tells the person how to cut a's working turn short now, in
// its harness's own key (Context.Interrupt): a cancel is typed in only
// once it's idle, and agentyard never presses that key itself (§3 guard
// 7). "" when a isn't working. Callers hold mu.
func stopTurnHint(a *agent, now time.Time) string {
	if a == nil || a.m.State(now) != state.Working {
		return ""
	}
	if k := contextOf(a.spec).InterruptName(); k != "" {
		return "; to stop its turn now, press " + k + " in its window (agentyard open " + a.addr + ")"
	}
	return ""
}
