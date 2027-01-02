package broker

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// Multi-host (PLAN.md §7). An agent on another host is name@host. A task
// for one is made here as usual (peers, trace stamping, max_hops and
// max_tasks_per_trace are checked on this side) and handed to the link
// (internal/link), which keeps it until that host has it. That host's
// daemon checks its own peers and guardrails, owns the task from then on
// and delivers it to its agent with its own policy; it sends the task's
// end back (a reply, a failure or a cancel) and best-effort progress.
// While the link is down the task stays the owner's, and a waiting
// caller here hears "link to <host> is down, reconnecting".
//
// A bare name is always a local agent (§7): an agent that only exists on
// another host must be written name@host.

// Remote is the link as the broker uses it. Its methods journal before
// returning (an error: not queued); none blocks for the network.
type Remote interface {
	SendTask(host string, t RemoteTask) error
	SendCancel(host, taskID, why string) error
	SendReply(host string, r RemoteReply) error
	SendKill(host, trace string) error
	SendProgress(host, taskID, status, msg string) bool
}

// RemoteTask is a task crossing a link. From and To are local to their
// own hosts; Trace is in the sending side's form.
type RemoteTask struct {
	ID         string
	From, To   string
	Message    string
	Trace      string
	Hop        int
	TraceTasks int
	ToolUseID  string
	Created    time.Time
}

// RemoteReply is how a task that crossed a link ended. TaskID is the
// sender's id, RemoteID the owner's.
type RemoteReply struct {
	TaskID     string
	RemoteID   string
	Status     string
	Summary    string
	Artifacts  *wire.Artifacts
	Error      string
	TraceTasks int
}

// RemoteCard is an agent as a host shares it with another (and as this
// broker shares its own). Name is local to its host; Task and Trace are
// in the receiving side's form, except in what CardsFor returns, where
// TaskOrigin and TaskOriginID say where the task came from.
type RemoteCard struct {
	Name             string
	Kind             string
	Description      string
	Harness          string
	Model            string
	Lifecycle        string
	Inbound          string
	ApprovalRequired bool
	Path             string
	RexSession       string
	State            state.State
	Reason           state.Reason
	StartError       string   // why its last start failed (to the owner only)
	Held             []string // what its repo spec asks for without a yes (to the owner only)
	OwnLogin         bool     // registry.Live.OwnLogin (to the owner only)
	SignIn           string   // registry.Live.SignIn (to the owner only)
	LoginEnded       string   // registry.Live.LoginEnded (to the owner only)
	Update           string   // registry.Live.Update (to the owner only)
	Stale            *bool
	Inbox            *registry.Inbox
	Task             string
	TaskOrigin       string // the host it came from ("" = this host's own)
	TaskOriginID     string
	Trace            string
	UpdatedAt        *time.Time
	Peers            *RemotePeers // nil: its host's agentyard is older, and doesn't say
	Awaits           int          // registry.Card.Awaits
	Silent           *registry.Silence
	Reserved         []registry.Reserved
	Instances        int // registry.Card.Instances
}

// RemotePeers is whom an agent may exchange tasks with by its own host's
// mesh.yaml: From and To are the other host's agents, Here its own host's
// that it may send tasks to (for the owner only: nil).
type RemotePeers struct {
	From, To, Here []string
	Owner          bool // Here is told, if it's empty too
}

// peersFor is what this host's agent addr may exchange with host's, by
// this mesh.yaml: what RemoteTask and a delegation check.
func peersFor(m *config.Mesh, addr, host string, owner bool) *RemotePeers {
	p := &RemotePeers{From: []string{}, To: []string{}, Owner: owner}
	for from, to := range m.Peers {
		a, err := config.ParseAddress(from)
		if err != nil || a.Host != host || !slices.Contains(to, config.MainOf(addr)) {
			continue
		}
		if m.ProjectAt(a) != nil {
			p.From = append(p.From, a.Name)
		}
	}
	for _, to := range m.PeersOf(addr) {
		switch a, err := config.ParseAddress(to); {
		case err != nil:
		case a.Host == host:
			p.To = append(p.To, a.There())
		case a.Host == "" && owner:
			p.Here = append(p.Here, a.There())
		}
	}
	slices.Sort(p.From)
	slices.Sort(p.To)
	slices.Sort(p.Here)
	return p
}

// onHost is the address of host's agent that it calls name (web, web/review).
func onHost(name, host string) string { return config.Address{Name: name, Host: host}.String() }

// remoteSubs are the subagents of the agents on other hosts that this mesh
// has, as their hosts told of them: they're in the mesh.yaml there. Callers
// hold mu.
func (b *Broker) remoteSubs() (out []*spec.Spec) {
	if b.rs == nil {
		return nil
	}
	for _, s := range b.specs {
		if s.Local() || s.Sub != "" {
			continue
		}
		cards := b.rs.cards[s.Host]
		for _, name := range slices.Sorted(maps.Keys(cards)) {
			sub, ok := strings.CutPrefix(name, s.Name+"/")
			if !ok {
				continue
			}
			x, c := s.Told(sub), cards[name]
			x.Harness, x.Model, x.Description, x.Instances = c.Harness, c.Model, c.Description, c.Instances
			out = append(out, x)
		}
	}
	return out
}

// peersOf is who the agent at addr may message, with the subagents that other
// hosts told of. Callers hold mu.
func (b *Broker) peersOf(addr string) []string {
	peers := b.mesh().PeersOf(addr)
	subs := b.remoteSubs()
	if len(subs) == 0 {
		return peers
	}
	var out []string
	for _, p := range peers {
		out = append(out, p)
		for _, s := range subs {
			if a := s.Address(); config.MainOf(a) == p && config.FirstOf(a) == a {
				out = append(out, a)
			}
		}
	}
	return out
}

// peersNow is peersOf for a caller without the lock.
func (b *Broker) peersNow(addr string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.peersOf(addr)
}

// allowsOf is a card's peers with this side's names for them.
func allowsOf(p *RemotePeers, host string) *registry.Allows {
	if p == nil {
		return nil
	}
	out := &registry.Allows{From: append([]string{}, p.From...), To: append([]string{}, p.To...), All: p.Owner}
	for _, n := range p.Here {
		out.To = append(out.To, onHost(n, host))
	}
	return out
}

// remoteOp is a message for a host that's yet to be handed to the link.
type remoteOp struct {
	host, op, task, trace string
	do                    func(Remote) error
	failed                bool // and it was said
}

// remoteState is the broker's view of its links. Guarded by Broker.mu.
type remoteState struct {
	r     Remote
	up    map[string]bool                  // host → link up
	cards map[string]map[string]RemoteCard // host → name → card
	ops   []remoteOp                       // cancels and kills to send, in order
	// resent are the hosts that were sent what may not have been queued
	// for them when this daemon's last run ended.
	resent map[string]bool
	kick   chan struct{}
}

// SetRemote connects the broker to its links and starts sending what
// they need: task ends and progress to the hosts tasks came from, and
// cancels and kills. Call it once, after New.
func (b *Broker) SetRemote(r Remote) {
	b.mu.Lock()
	b.rs = &remoteState{r: r, up: map[string]bool{}, cards: map[string]map[string]RemoteCard{}, kick: make(chan struct{}, 1), resent: map[string]bool{}}
	rs := b.rs
	b.mu.Unlock()
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-b.ctx.Done():
				return
			case <-rs.kick:
			case <-t.C:
			}
			b.remoteSweep()
		}
	}()
}

// hostOf is the host of an address ("" for a local one).
func hostOf(addr string) string {
	if a, err := config.ParseAddress(addr); err == nil {
		return a.Host
	}
	return ""
}

// remoteSpec is the spec of an agent on another host. Callers hold mu.
func (b *Broker) remoteSpec(addr string) *spec.Spec {
	if s := b.specOf(addr); s != nil && !s.Local() {
		return s
	}
	return nil
}

// bareHint helps an agent that wrote a bare name for an agent on another
// host: a bare name is always local.
func bareHint(peer string, peers []string) string {
	if strings.Contains(peer, "@") {
		return ""
	}
	for _, p := range peers {
		if strings.HasPrefix(p, peer+"@") {
			return fmt.Sprintf(" (a bare name is an agent on this host; %s is on another host, so write %s)", peer, p)
		}
	}
	return ""
}

// remoteNudgeLocked runs the sweep soon. Callers hold mu.
func (b *Broker) remoteNudgeLocked() {
	if b.rs == nil {
		return
	}
	select {
	case b.rs.kick <- struct{}{}:
	default:
	}
}

// sendRemote hands a new task for another host to the link. If the link
// can't take it (an unknown host, over the size cap), the task fails at
// once and the error is the caller's tool error.
func (b *Broker) sendRemote(t *Task, s *spec.Spec) error {
	b.mu.Lock()
	rs := b.rs
	rt := b.asRemoteLocked(t, s.Host)
	b.mu.Unlock()
	b.flushStore() // else a crash could give its id, which that host will know, to another task
	var err error
	if rs == nil {
		err = fmt.Errorf("this daemon has no links to other hosts")
	} else {
		err = rs.r.SendTask(s.Host, rt)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		b.failTask(t, "not sent to "+s.Host+": "+err.Error())
		t.seen = true // the caller has it as its tool error
		b.persistLocked()
		return toolErr("%s is on host %s, and the task couldn't be sent there: %v", t.To, s.Host, err)
	}
	up := rs.up[s.Host]
	how := "queued for the link to " + s.Host
	if !up {
		how += " (down now: it goes when the link is back)"
	}
	b.audit(audit.Entry{Kind: "sent_remote", Agent: t.From, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"host": s.Host, "to": s.Name, "link_up": up}})
	b.taskEvent(t.To, t, progress.StepTaskQueued, progress.Info, fmt.Sprintf("%s from %s: %s", t.ID, t.From, how), map[string]any{"host": s.Host, "link_up": up}, 0)
	return nil
}

// asRemoteLocked is t as it goes to host. Callers hold mu.
func (b *Broker) asRemoteLocked(t *Task, host string) RemoteTask {
	return RemoteTask{ID: t.ID, From: config.FirstOf(t.From), To: strings.TrimSuffix(t.To, "@"+host), Message: t.Message, Trace: t.Trace, Hop: t.Hop, TraceTasks: b.traces[t.Trace], ToolUseID: t.ToolUseID, Created: t.Created}
}

// remotePeerState is a task on another host as its waiting sender sees
// it. Callers hold mu.
func (b *Broker) remotePeerState(t *Task, host string) string {
	if b.rs == nil || !b.rs.up[host] {
		s := "link to " + host + " is down, reconnecting"
		if t.remoteNote != "" {
			s += "; last heard: " + t.remoteNote
		}
		return s
	}
	if t.remoteNote != "" {
		return t.remoteNote
	}
	name := strings.TrimSuffix(t.To, "@"+host)
	if c, ok := b.rs.cards[host][name]; ok {
		return string(c.State) + " (on " + host + ")"
	}
	return "sent to " + host
}

// remoteCancelLocked tells a task's owning host it was cancelled here.
// Callers hold mu.
func (b *Broker) remoteCancelLocked(t *Task, why string) {
	host := hostOf(t.To)
	if host == "" || b.rs == nil {
		return
	}
	id := t.ID
	b.rs.ops = append(b.rs.ops, remoteOp{host: host, op: "cancel", task: id, do: func(r Remote) error { return r.SendCancel(host, id, why) }})
	b.remoteNudgeLocked()
}

// remoteKillLocked sends agentyard kill to every other host the killed
// tasks' traces crossed to, but not back to from. Callers hold mu.
func (b *Broker) remoteKillLocked(killed []*Task, from string) {
	if b.rs == nil {
		return
	}
	type hk struct{ host, trace string }
	seen := map[hk]bool{}
	for _, t := range killed {
		for _, h := range []string{hostOf(t.To), t.RemoteHost, hostOf(t.From)} {
			k := hk{h, t.Trace}
			if h == "" || h == from || seen[k] {
				continue
			}
			seen[k] = true
			b.rs.ops = append(b.rs.ops, remoteOp{host: k.host, op: "kill", trace: k.trace, do: func(r Remote) error { return r.SendKill(k.host, k.trace) }})
		}
	}
	b.remoteNudgeLocked()
}

// remoteSweep sends what the links need: the queued cancels and kills,
// then for each task that came from another host its end (once) or its
// progress (when it changed).
func (b *Broker) remoteSweep() {
	type progressMsg struct{ host, id, status, msg string }
	b.mu.Lock()
	rs := b.rs
	if rs == nil || b.closed {
		b.mu.Unlock()
		return
	}
	ops := rs.ops
	rs.ops = nil
	var replies []*Task
	var replyMsgs []RemoteReply
	var progs []progressMsg
	for _, t := range b.sortedTasks() {
		if t.RemoteHost == "" {
			continue
		}
		if !t.open() {
			if !t.remoteDone {
				replies = append(replies, t)
				replyMsgs = append(replyMsgs, RemoteReply{TaskID: t.RemoteID, RemoteID: t.ID, Status: t.Status, Summary: t.Summary, Artifacts: t.Artifact, Error: t.Error, TraceTasks: b.traces[t.Trace]})
			}
			continue
		}
		if !rs.up[t.RemoteHost] {
			continue
		}
		msg := b.peerState(t)
		if key := t.Status + "|" + msg; key != t.remoteNote {
			t.remoteNote = key
			progs = append(progs, progressMsg{t.RemoteHost, t.RemoteID, t.Status, msg})
		}
	}
	b.mu.Unlock()
	for _, op := range ops {
		if err := op.do(rs.r); err != nil {
			b.mu.Lock()
			if !op.failed {
				b.audit(audit.Entry{Kind: "remote_failed", Task: op.task, Trace: op.trace, Detail: map[string]any{"host": op.host, "op": op.op, "error": err.Error()}})
			}
			if op.failed = true; b.mesh().Host(op.host) != nil { // no room for it now: again
				rs.ops = append(rs.ops, op)
			}
			b.mu.Unlock()
		}
	}
	var sent []*Task
	for i, t := range replies {
		if err := rs.r.SendReply(t.RemoteHost, replyMsgs[i]); err != nil {
			b.mu.Lock()
			if t.remoteErr != err.Error() { // it's tried again at every sweep
				t.remoteErr = err.Error()
				b.audit(audit.Entry{Kind: "remote_failed", Task: t.ID, Detail: map[string]any{"host": t.RemoteHost, "op": "reply", "error": err.Error()}})
			}
			b.mu.Unlock()
			continue
		}
		sent = append(sent, t)
	}
	for _, p := range progs {
		rs.r.SendProgress(p.host, p.id, p.status, p.msg)
	}
	if len(sent) > 0 {
		b.mu.Lock()
		for _, t := range sent {
			t.remoteDone = true
			b.audit(audit.Entry{Kind: "reply_sent_remote", Agent: t.To, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"host": t.RemoteHost, "status": t.Status, "their_task": t.RemoteID}})
		}
		b.persistLocked()
		b.mu.Unlock()
	}
}

// --- what the link brings ---

// RemoteTask takes a task another host sent (from is its name in this
// mesh.yaml). This side checks its own peers and guardrails: the sender
// must be a peer of the target here too. It is idempotent: the same task
// again gets the same answer. It returns this side's id and status, or a
// *wire.Error refusal.
func (b *Broker) RemoteTask(from string, rt RemoteTask) (id, status string, err error) {
	b.mu.Lock()
	for _, t := range b.tasks {
		if t.RemoteHost == from && t.RemoteID == rt.ID {
			b.mu.Unlock()
			return t.ID, t.Status, nil
		}
	}
	sender := onHost(rt.From, from)
	refuse := func(limit, format string, args ...any) (string, string, error) {
		b.audit(audit.Entry{Kind: "guardrail", Agent: sender, Trace: rt.Trace, Detail: map[string]any{"limit": limit, "to": rt.To, "host": from, "their_task": rt.ID}})
		b.mu.Unlock()
		return "", "", &wire.Error{Code: -32004, Message: fmt.Sprintf(format, args...)}
	}
	target := b.agents[rt.To]
	switch {
	case target == nil:
		return refuse("no_agent", "no agent %q on this host (%s)", rt.To, b.mesh().File)
	case target.removed:
		return refuse("removed", "%s was removed from the mesh here and takes no new tasks", rt.To)
	case b.mesh().ProjectAt(config.Address{Name: config.MainOf(rt.From), Host: from}) == nil:
		return refuse("peers", "%s isn't in this host's mesh.yaml: add it (projects: { %s }) and let it message %s (peers: { %s: [%s] })", config.MainOf(sender), b.mesh().EntryFor(config.MainOf(rt.From), from), config.MainOf(rt.To), config.MainOf(sender), config.MainOf(rt.To))
	case !b.mesh().MayMessage(sender, rt.To):
		return refuse("peers", "%s may not message %s on this host: add it to peers: in this host's mesh.yaml (peers: { %s: [%s] })", sender, rt.To, config.MainOf(sender), config.MainOf(rt.To))
	case strings.TrimSpace(rt.Message) == "":
		return refuse("empty", "the message is empty")
	}
	if why := b.noRoom(sender, len(rt.Message)); why != "" {
		return refuse("room", "refused: %s", why)
	}
	g := b.mesh().Guardrails
	count := max(b.traces[rt.Trace], rt.TraceTasks-1)
	switch {
	case g.MaxHops > 0 && rt.Hop > g.MaxHops:
		return refuse("max_hops", "refused: trace %s is already %d hops deep (max_hops %d on this host). Do the work yourself or reply with what you have.", rt.Trace, rt.Hop-1, g.MaxHops)
	case g.MaxTasksPerTrace > 0 && count >= g.MaxTasksPerTrace:
		return refuse("max_tasks_per_trace", "refused: trace %s already has %d tasks (max_tasks_per_trace %d on this host)", rt.Trace, count, g.MaxTasksPerTrace)
	}
	b.traces[rt.Trace] = count + 1
	b.nTask++
	now := b.clk.Now()
	t := &Task{
		ID: fmt.Sprintf("t-%d", b.nTask), From: sender, To: rt.To, Message: rt.Message,
		Trace: rt.Trace, Hop: max(rt.Hop, 1), Status: wire.TaskSubmitted, Created: now, Updated: now,
		ToolUseID: rt.ToolUseID, done: make(chan struct{}), nudge: make(chan struct{}, 1),
		RemoteHost: from, RemoteID: rt.ID,
	}
	if target.policy().Approval {
		t.Status = wire.TaskAwaitingApproval
	}
	b.tasks[t.ID] = t
	b.audit(audit.Entry{Kind: "task_created", Agent: sender, Task: t.ID, Trace: t.Trace, Detail: map[string]any{
		"to": rt.To, "hop": t.Hop, "host": from, "their_task": rt.ID, "bytes": len(rt.Message),
	}})
	b.taskEvent(rt.To, t, progress.StepTaskCreated, progress.Start, fmt.Sprintf("%s from %s (their %s, over the link): %s", t.ID, sender, rt.ID, preview(rt.Message)),
		map[string]any{"hop": t.Hop, "host": from, "their_task": rt.ID, "preview": oneLine(clean(rt.Message), 80), "bytes": len(rt.Message)}, 0)
	if t.Status == wire.TaskAwaitingApproval {
		b.taskEvent(rt.To, t, progress.StepTaskApproval, progress.Info, fmt.Sprintf("%s from %s waits for your approval: %s is approval_required (agentyard approve %s, or agentyard deny %s)", t.ID, sender, rt.To, t.ID, t.ID), map[string]any{"reason": "approval_required"}, 0)
	}
	b.enqueue(target, b.taskDelivery(t, target.policy().Land), false)
	b.persistLocked()
	id, status = t.ID, t.Status
	b.mu.Unlock()
	b.flushStore() // journaled before the link acks it
	b.kick(target)
	b.publish()
	return id, status, nil
}

// flushStore waits until what the broker persisted is written, when its
// Store can say so.
func (b *Broker) flushStore() {
	if f, ok := b.cfg.Store.(interface{ Flush() }); ok {
		f.Flush()
	}
}

// RemoteAcked records the owner's id for a task sent to host.
func (b *Broker) RemoteAcked(host, taskID, theirID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if t := b.tasks[taskID]; t != nil && hostOf(t.To) == host && t.RemoteID == "" {
		t.RemoteID = theirID
		if t.Status == wire.TaskSubmitted && t.remoteNote == "" {
			t.remoteNote = "delivered to " + host + " as " + theirID
		}
		b.audit(audit.Entry{Kind: "acked_remote", Agent: t.From, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"host": host, "their_task": theirID}})
		b.persistLocked()
	}
}

// RemoteFailed is a task host refused for good (its ACL, a guardrail, no
// such agent): it fails back to its sender.
func (b *Broker) RemoteFailed(host, taskID, why string) {
	b.mu.Lock()
	t := b.tasks[taskID]
	if t == nil || hostOf(t.To) != host || !t.open() {
		b.mu.Unlock()
		return
	}
	b.failTask(t, host+" refused it: "+why)
	b.persistLocked()
	b.mu.Unlock()
	b.publish()
}

// RemoteReply closes a task this host sent to host: completed, failed or
// cancelled there. A reply for a task already closed here (cancelled by
// its sender, or a resend) is taken and ignored.
func (b *Broker) RemoteReply(host string, r RemoteReply) error {
	b.mu.Lock()
	t := b.tasks[r.TaskID]
	if t == nil {
		b.mu.Unlock()
		return nil
	}
	if hostOf(t.To) != host {
		b.mu.Unlock()
		return &wire.Error{Code: -32004, Message: fmt.Sprintf("task %s wasn't sent to %s", r.TaskID, host)}
	}
	if r.RemoteID != "" {
		t.RemoteID = r.RemoteID
	}
	b.traces[t.Trace] = max(b.traces[t.Trace], r.TraceTasks)
	if !t.open() {
		b.mu.Unlock()
		return nil
	}
	now := b.clk.Now()
	t.Updated = now
	took := now.Sub(t.Created)
	switch r.Status {
	case wire.TaskCompleted:
		t.Status, t.Summary, t.Artifact = wire.TaskCompleted, r.Summary, tidyArtifacts(r.Artifacts)
		b.audit(audit.Entry{Kind: "replied", Agent: t.To, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"host": host, "their_task": t.RemoteID, "waiter": t.waiters > 0}})
		b.taskEvent(t.To, t, progress.StepTaskReplied, progress.OK, replyMsg(t, took)+" (over the link from "+host+")", map[string]any{"host": host, "waiter": t.waiters > 0, "elapsed_ms": took.Milliseconds()}, took)
		b.checkLater(t)
	case wire.TaskCanceled:
		t.Status, t.Error = wire.TaskCanceled, or(r.Error, "cancelled on "+host)
		b.audit(audit.Entry{Kind: "task_canceled", Agent: t.From, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"host": host, "why": t.Error}})
		b.taskEvent(t.To, t, progress.StepTaskCancelled, progress.Info, fmt.Sprintf("%s from %s: %s", t.ID, t.From, t.Error), map[string]any{"host": host}, 0)
	default:
		t.Status, t.Error = wire.TaskFailed, or(OnHost(r.Error, strings.TrimSuffix(t.To, "@"+host), host), "failed on "+host)
		b.audit(audit.Entry{Kind: "task_failed", Agent: t.To, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"host": host, "why": t.Error}})
		b.taskEvent(t.To, t, progress.StepTaskFailed, progress.Fail, fmt.Sprintf("%s from %s failed on %s: %s", t.ID, t.From, host, t.Error), map[string]any{progress.DetailError: t.Error, "host": host}, 0)
	}
	t.closeWaiters()
	if t.waiters == 0 {
		b.queueReply(t) // nobody waits in a call: type it in (a cancel too: the sender didn't ask for it)
	}
	b.persistLocked()
	b.mu.Unlock()
	b.flushStore() // it isn't sent again once the link has our answer
	b.publish()
	return nil
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// RemoteCancel cancels a task host sent here (its sender cancelled it).
func (b *Broker) RemoteCancel(host, theirID, why string) error {
	b.mu.Lock()
	for _, t := range b.tasks {
		if t.RemoteHost == host && t.RemoteID == theirID && t.open() {
			b.cancelLocked(t, cmp.Or(why, "cancelled on "+host))
			b.persistLocked()
			break
		}
	}
	b.mu.Unlock() // one that never arrived, or is already gone, has nothing to cancel
	b.flushStore()
	return nil
}

// RemoteKill is agentyard kill of a trace on host that crossed to here.
func (b *Broker) RemoteKill(host, trace string) error {
	killed, err := b.killFrom(trace, host)
	if err == nil && len(killed) > 0 {
		b.mu.Lock()
		b.audit(audit.Entry{Kind: "killed_remote", Trace: trace, Detail: map[string]any{"host": host, "tasks": killed}})
		b.mu.Unlock()
	}
	b.flushStore()
	return err
}

// RemoteProgress is the owner's view of a task this host sent, for its
// waiting call.
func (b *Broker) RemoteProgress(host, taskID, status, msg string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tasks[taskID]
	if t == nil || hostOf(t.To) != host || !t.open() {
		return
	}
	t.remoteNote = OnHost(msg, strings.TrimSuffix(t.To, "@"+host), host)
	if status == wire.TaskWorking || status == wire.TaskSubmitted {
		t.Status = status
	}
	nudge(t)
}

func nudge(t *Task) {
	select {
	case t.nudge <- struct{}{}:
	default:
	}
}

// RemoteLinkChanged records a link going up or down; callers waiting on a
// task there hear about it at once.
func (b *Broker) RemoteLinkChanged(host string, up bool) {
	b.mu.Lock()
	if b.rs == nil {
		b.mu.Unlock()
		return
	}
	b.rs.up[host] = up
	for _, t := range b.tasks {
		if t.open() && hostOf(t.To) == host && t.waiters > 0 {
			nudge(t)
		}
	}
	if up {
		for _, t := range b.tasks {
			if t.RemoteHost == host && t.open() {
				t.remoteNote = "" // send its progress again on the new session
			}
		}
		// A task from before this daemon that it may have died on before it
		// was queued. One that was is the same again.
		if !b.rs.resent[host] {
			b.rs.resent[host] = true
			for _, t := range b.tasks {
				if t.open() && hostOf(t.To) == host && t.RemoteID == "" {
					b.rs.ops = append(b.rs.ops, remoteOp{host: host, op: "task", task: t.ID, do: func(r Remote) error {
						b.mu.Lock()
						rt, open := b.asRemoteLocked(t, host), t.open()
						b.mu.Unlock()
						if !open {
							return nil
						}
						return r.SendTask(host, rt)
					}})
				}
			}
		}
	}
	b.audit(audit.Entry{Kind: "link", Detail: map[string]any{"host": host, "up": up}})
	b.remoteNudgeLocked()
	b.mu.Unlock()
	b.publish()
}

// RemoteCards replaces what host shares.
func (b *Broker) RemoteCards(host string, cards []RemoteCard) {
	b.mu.Lock()
	if b.rs == nil {
		b.mu.Unlock()
		return
	}
	m := map[string]RemoteCard{}
	for _, c := range cards {
		// A worker has its project's name, and an agentyard before 0.9.1
		// sends its card too: it isn't the project's.
		if c.Kind != string(spec.KindWorker) {
			m[c.Name] = c
		}
	}
	b.rs.cards[host] = m
	b.mu.Unlock()
	b.publish()
}

// CardsFor is what this host shares with host: the local agents that some
// agent on host may message, by this mesh.yaml's peers; with all, every
// local agent (host is this host's own user, who dialled in over ssh).
// Seeing an agent isn't messaging it: peers still decide that.
func (b *Broker) CardsFor(host string, all bool) []RemoteCard {
	live, _ := b.Live(context.Background())
	b.mu.Lock()
	defer b.mu.Unlock()
	m := b.mesh()
	shared := map[string]bool{}
	for from, to := range m.Peers {
		if hostOf(from) != host {
			continue
		}
		for _, addr := range to {
			shared[addr] = true
		}
	}
	for _, o := range m.Folderless { // an orchestrator here coordinating an agent there
		for _, c := range o.Coordinates {
			if hostOf(c) == host {
				shared[o.Name] = true
			}
		}
	}
	var out []RemoteCard
	for _, c := range registry.Build(b.allSpecs(), live, m.Home) {
		// A project's workers aren't shared: each has the project's name,
		// and would be taken for the project there.
		if c.Host != nil || c.Kind == spec.KindWorker || !(all || shared[config.MainOf(c.Address)]) {
			continue
		}
		rc := RemoteCard{Name: c.Address, Kind: string(c.Kind), Harness: c.Harness, Lifecycle: c.Lifecycle, Inbound: c.Inbound,
			ApprovalRequired: c.ApprovalRequired, RexSession: c.RexSession, State: c.State, Stale: c.Stale, Inbox: c.Inbox, UpdatedAt: c.UpdatedAt,
			Peers: peersFor(m, c.Address, host, all), Awaits: c.Awaits, Silent: c.Silent, Instances: c.Instances}
		if c.Description != nil {
			rc.Description = *c.Description
		}
		if c.Model != nil {
			rc.Model = *c.Model
		}
		if c.Path != nil {
			rc.Path = *c.Path
		}
		if c.StateReason != nil {
			rc.Reason = state.Reason(*c.StateReason)
		}
		if all { // its owner: what it needs to fix; peers get the reason
			rc.StartError, rc.Held, rc.OwnLogin, rc.SignIn, rc.LoginEnded, rc.Update = c.StartError, c.Held, c.OwnLogin, c.SignIn, c.LoginEnded, c.Update
			rc.Reserved = c.Reserved
		}
		if c.Trace != nil {
			rc.Trace = *c.Trace
		}
		if c.Task != nil {
			rc.Task = *c.Task
			if t := b.tasks[*c.Task]; t != nil && t.RemoteHost != "" {
				rc.TaskOrigin, rc.TaskOriginID = t.RemoteHost, t.RemoteID
			}
		}
		out = append(out, rc)
	}
	return out
}

// liveChange is one agent's new live state, for subscribers.
type liveChange struct {
	addr string
	l    registry.Live
}

// remoteLivesLocked is the live state of the agents on other hosts, from
// their hosts' cards: unknown (link_down) while a link is down, never
// dropped. It returns the changes since the last publish. Callers hold mu.
func (b *Broker) remoteLivesLocked(now time.Time) []liveChange {
	var out []liveChange
	want := map[string]bool{}
	for _, s := range b.allSpecs() {
		if s.Local() {
			continue
		}
		addr := s.Address()
		name := config.Address{Name: s.Name, Sub: s.Sub}.String() // as it's called there
		want[addr] = true
		l := registry.Live{State: state.Unknown, StateReason: state.ReasonLinkDown, Inbox: &registry.Inbox{}}
		if b.rs != nil && b.rs.up[s.Host] {
			l.StateReason = state.ReasonNotShared
			if b.rs.cards[s.Host] != nil { // it said which it shares: an agent that one of ours may message is
				l.Allows = &registry.Allows{From: []string{}, To: []string{}, ToUnknown: true}
			}
			if c, ok := b.rs.cards[s.Host][name]; ok {
				l = registry.Live{Allows: allowsOf(c.Peers, s.Host), State: c.State, StateReason: c.Reason, StartError: c.StartError, Held: c.Held, OwnLogin: c.OwnLogin, SignIn: c.SignIn, LoginEnded: c.LoginEnded, Update: c.Update, Stale: c.Stale, Inbox: c.Inbox, UpdatedAt: c.UpdatedAt, Awaits: c.Awaits, Silent: c.Silent, Reserved: c.Reserved,
					Remote: &registry.RemoteInfo{Description: c.Description, Harness: c.Harness, Model: c.Model, Lifecycle: c.Lifecycle,
						Inbound: c.Inbound, ApprovalRequired: c.ApprovalRequired, Path: c.Path, RexSession: c.RexSession, Instances: c.Instances}}
				if l.Inbox == nil {
					l.Inbox = &registry.Inbox{}
				}
				if c.Task != "" {
					task := c.Task
					l.Task = &task
				}
				if c.Trace != "" {
					tr := c.Trace
					l.Trace = &tr
				}
			}
		} else if b.rs != nil {
			// Down: keep what was last heard, as unknown.
			if c, ok := b.rs.cards[s.Host][name]; ok {
				l.Remote = &registry.RemoteInfo{Description: c.Description, Harness: c.Harness, Model: c.Model, Lifecycle: c.Lifecycle,
					Inbound: c.Inbound, ApprovalRequired: c.ApprovalRequired, Path: c.Path, RexSession: c.RexSession, Instances: c.Instances}
			}
		}
		old, seen := b.live[addr]
		if seen && sameLive(old, l) && sameRemote(old.Remote, l.Remote) && reflect.DeepEqual(old.Allows, l.Allows) && sameTime(old.UpdatedAt, l.UpdatedAt) {
			continue
		}
		if l.UpdatedAt == nil {
			at := now
			l.UpdatedAt = &at
		}
		b.live[addr] = l
		out = append(out, liveChange{addr, l})
	}
	for addr := range b.live {
		if strings.Contains(addr, "@") && !want[addr] {
			delete(b.live, addr) // no longer in the mesh
		}
	}
	return out
}

func sameRemote(a, b *registry.RemoteInfo) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func sameTime(a, b *time.Time) bool {
	if b == nil {
		return true // a down link's state keeps the time it was set
	}
	return a != nil && a.Equal(*b)
}

// LinkUp reports whether the broker knows host's link to be up.
func (b *Broker) LinkUp(host string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rs != nil && b.rs.up[host]
}
