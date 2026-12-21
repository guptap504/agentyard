package broker

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/wire"
)

// An agent never widens its own settings (docs/wiki-self-settings.md).
//
// A project's .agentyard.yaml is in its folder, which its agent can
// write. So what a repo spec asks for that reaches past the sandbox (see
// spec.ResolveHeld) applies only once the user has approved it: the
// broker keeps, per project, the repo spec as the user last approved it
// (repoOK, in its own store, which no sandbox can reach). A start the user
// asks for (agentyard up, open, restart, the app's buttons) applies the
// repo spec as it is, approves it, and says in Activity what that
// changed. Any other start (the agent restarting itself, an orchestrator
// starting or restarting it, a task starting it, a recovery, a worker)
// starts from the approved version: what's new is left out, and a task
// asks the user to approve it. Taking things away applies at once.
//
// Agents with no isolation are left alone: they run as the user, and
// could change ~/.agentyard/mesh.yaml itself.

// methodApproveRepo is the task that asks the user to approve what a
// project's repo spec asks for. It isn't one of the agentyard_* tools,
// so no agent can call it: it runs only as an approved task.
const methodApproveRepo = "agentyard/approve_repo_spec"

// repoOK is a project's repo spec as the user last approved it (Layer
// nil: none of it).
type repoOK struct {
	Layer *config.Layer `json:"layer"`
}

// MarkAgentAsk says that the next start or restart of addr through the
// daemon (Up, UpFor, Restart) is an agent's doing, not the user's: an
// orchestrator's agentyard_start or _restart, an agent restarting
// itself, a tab an agent opens on another machine. The broker marks its
// own calls; the daemon marks what another machine's daemon says an
// agent asked for.
func (b *Broker) MarkAgentAsk(addr string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asks[addr]++
}

// TakeAgentAsk reports whether a start or restart of addr was marked as
// an agent's (MarkAgentAsk), and takes the mark.
func (b *Broker) TakeAgentAsk(addr string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.takeAskLocked(addr)
}

func (b *Broker) takeAskLocked(addr string) bool {
	if b.asks[addr] == 0 {
		return false
	}
	if b.asks[addr]--; b.asks[addr] == 0 {
		delete(b.asks, addr)
	}
	return true
}

// asAgent runs fn, a call that starts or restarts addr through the
// daemon, as an agent's: a mark fn didn't use is dropped after it.
func (b *Broker) asAgent(addr string, fn func() error) error {
	b.MarkAgentAsk(addr)
	defer b.TakeAgentAsk(addr)
	return fn()
}

// startedBy decides whether the start Up or Restart begins for a is the
// user's. Callers hold mu.
func (b *Broker) startedBy(a *agent) {
	a.userStart = !b.takeAskLocked(a.addr)
}

// ownerOf is the agent whose repo spec a's start uses: its project, for
// a worker. Callers hold mu.
func (b *Broker) ownerOf(a *agent) *agent {
	if a.worker != nil {
		return b.agents[a.worker.project]
	}
	return a
}

// holdRepo is the spec a start of owner runs, from s as mesh.yaml and the
// repo say now: held to the repo spec the user approved unless the user
// asked for this start (user), or nothing is approved yet. applied is
// what a user's start applies that wasn't approved before.
func (b *Broker) holdRepo(owner *agent, s *spec.Spec, user bool) (out *spec.Spec, applied []string, err error) {
	if owner == nil || s == nil || s.Kind != spec.KindProject || !s.Local() || b.unisolated(s) {
		return s, nil, nil
	}
	b.mu.Lock()
	ok := owner.okRepo
	b.mu.Unlock()
	if ok == nil || s.Repo == nil || spec.SameRepo(ok.Layer, s.Repo) {
		return s, nil, nil
	}
	hs, err := spec.ResolveHeld(b.mesh(), owner.addr, ok.Layer)
	if err != nil {
		return nil, nil, err
	}
	if user {
		return s, hs.Held, nil
	}
	return hs, nil, nil
}

// repoStarted records, after a's start from s, what of its repo spec is
// approved now: all of it after the user's start (or the first start
// this broker saw), and says what a user's start applied. Callers hold
// mu.
func (b *Broker) repoStarted(a *agent, s *spec.Spec, applied []string, rep *progress.Reporter) {
	user := a.userStart && a.worker == nil
	a.userStart = false
	owner := b.ownerOf(a)
	if owner == nil || s == nil || s.Kind != spec.KindProject {
		return
	}
	switch {
	case user:
		owner.okRepo, owner.deniedRepo = &repoOK{Layer: s.Repo}, nil
		if len(applied) > 0 {
			rep.Info(progress.StepSpec, "you started it, so what its "+specFile(s)+" asks for applies, and is approved from now on: "+strings.Join(applied, "; "), map[string]any{"applied": applied})
			b.audit(audit.Entry{Kind: "repo_spec_applied", Agent: owner.addr, Detail: map[string]any{"applied": applied, "by": "user_start"}})
		}
		if t := b.repoTask(owner.addr); t != nil {
			t.Status, t.Summary, t.Updated = wire.TaskCompleted, "You applied it yourself, by starting "+owner.addr+".", b.clk.Now()
			b.taskEvent(t.From, t, progress.StepTaskReplied, progress.OK, t.ID+": applied by your start of "+owner.addr, nil, 0)
			t.closeWaiters()
			b.queueReply(t)
		}
	case owner.okRepo == nil && len(s.Held) == 0:
		owner.okRepo = &repoOK{Layer: s.Repo} // the first this broker knows of: as it is
	}
}

// repoHeld is a start that left out what the repo spec asks for (s.Held):
// it says so, and asks the user to approve it with a task, unless one
// asks already or they denied this version.
func (b *Broker) repoHeld(owner *agent, s *spec.Spec, rep *progress.Reporter) {
	b.mu.Lock()
	msg := "started without what its " + specFile(s) + " asks for, which you haven't approved: " + strings.Join(s.Held, "; ")
	var created *Task
	switch t := b.repoTask(owner.addr); {
	case owner.deniedRepo != nil && spec.SameRepo(owner.deniedRepo.Layer, s.Repo):
		msg += ". You denied it: starting or restarting it yourself applies it"
	case t != nil && spec.SameRepo(t.Admin.Repo, s.Repo):
		msg += ". Approve " + t.ID + " (agentyard approve " + t.ID + "), or start or restart it yourself, to apply it"
	default:
		if t != nil {
			b.failTask(t, "its "+specFile(s)+" changed again, so a new task asks instead")
		}
		created = b.holdRepoLocked(owner.addr, s)
		msg += ". Approve " + created.ID + " (agentyard approve " + created.ID + "), or start or restart it yourself, to apply it"
	}
	b.audit(audit.Entry{Kind: "repo_spec_held", Agent: owner.addr, Detail: map[string]any{"held": s.Held}})
	b.persistLocked()
	b.mu.Unlock()
	rep.Warn(progress.StepSpec, msg, map[string]any{"held": s.Held})
	b.publish()
}

// repoTask is the open task asking to approve addr's repo spec, or nil.
// Callers hold mu.
func (b *Broker) repoTask(addr string) *Task {
	for _, t := range b.sortedTasks() {
		if t.open() && t.Admin != nil && t.Admin.Method == methodApproveRepo && t.From == addr {
			return t
		}
	}
	return nil
}

// holdRepoLocked makes the task asking the user to approve what s's repo
// spec asks for. Callers hold mu.
func (b *Broker) holdRepoLocked(addr string, s *spec.Spec) *Task {
	what := "what " + addr + "'s " + specFile(s) + " asks for: " + strings.Join(s.Held, "; ")
	raw, _ := json.Marshal(wire.AgentParams{Agent: addr})
	return b.newHeldLocked(addr, methodApproveRepo, raw, s.Repo, "Approve: "+what+".\n\n"+
		"Until you do, "+addr+" starts without it when it restarts itself, an orchestrator starts or restarts it, or a task starts it. "+
		"Starting or restarting it yourself applies it too.\n\nIt waits for you because "+addr+" can write that file itself.", what)
}

// approveRepo is an approved methodApproveRepo task: the repo spec it
// showed is approved for its project from now on.
func (b *Broker) approveRepo(addr string, t *Task) (any, error) {
	b.mu.Lock()
	a := b.agents[addr]
	if a != nil {
		a.okRepo, a.deniedRepo = &repoOK{Layer: t.Admin.Repo}, nil
		b.audit(audit.Entry{Kind: "repo_spec_approved", Agent: addr, Task: t.ID})
		b.persistLocked()
	}
	b.mu.Unlock()
	if a == nil {
		return nil, toolErr("%s isn't in the mesh any more", addr)
	}
	return wire.AdminResult{OK: true, Did: "what " + addr + "'s repo spec asks for is approved: it applies from its next start or restart (agentyard_restart)"}, nil
}

// repoAsks is what addr's repo spec asks for now beyond what's approved,
// and the repo spec as it is: what an agent's restart of it would leave
// out. None for an agent the user's start would treat as its own.
func (b *Broker) repoAsks(addr string) (held []string, cur *config.Layer) {
	b.mu.Lock()
	a := b.agents[addr]
	b.mu.Unlock()
	if a == nil || a.worker != nil {
		return nil, nil
	}
	s, err := b.cfg.Resolve(addr)
	if err != nil {
		return nil, nil
	}
	hs, _, err := b.holdRepo(a, s, false)
	if err != nil || hs == nil {
		return nil, nil
	}
	return hs.Held, s.Repo
}

func specFile(s *spec.Spec) string {
	if s.SpecFile != "" {
		return s.SpecFile
	}
	return config.SpecFileName
}

// newHeldLocked makes a task for the user to approve: method with raw,
// from caller, run when they approve it. repo is the repo spec it shows,
// approved with it. Callers hold mu.
func (b *Broker) newHeldLocked(caller, method string, raw json.RawMessage, repo *config.Layer, msg, what string) *Task {
	b.nTrace++
	trace := fmt.Sprintf("tr-%d", b.nTrace)
	if from := b.agents[caller]; from != nil {
		if parent := b.tasks[from.current]; parent != nil && parent.open() {
			trace = parent.Trace
		}
	}
	b.nTask++
	now := b.clk.Now()
	t := &Task{
		ID: fmt.Sprintf("t-%d", b.nTask), From: caller, To: UserSender, Message: msg,
		Trace: trace, Hop: 1, Status: wire.TaskAwaitingApproval, Created: now, Updated: now,
		done: make(chan struct{}), nudge: make(chan struct{}, 1),
		Admin: &AdminRequest{Method: method, Params: raw, Repo: repo},
	}
	b.tasks[t.ID] = t
	b.traces[trace]++
	b.audit(audit.Entry{Kind: "task_created", Agent: caller, Task: t.ID, Trace: trace, Detail: map[string]any{
		"to": UserSender, "via": "agentyard", "method": method, "bytes": len(msg),
	}})
	b.taskEvent(caller, t, progress.StepTaskApproval, progress.Info, fmt.Sprintf("%s: %s asks you to approve: %s (agentyard approve %s, or agentyard deny %s)", t.ID, caller, what, t.ID, t.ID), map[string]any{"reason": "orchestrator"}, 0)
	return t
}

// addRepoSpec is the repo spec in the folder an orchestrator's
// agentyard_add_project names, on this machine (nil: none, or on another).
func (b *Broker) addRepoSpec(p wire.AddProjectParams) *config.Layer {
	if p.Host != "" || b.cfg.UserHome == "" {
		return nil
	}
	dir, err := config.ExpandPath(strings.TrimSpace(p.Path), b.cfg.UserHome)
	if err != nil {
		return nil
	}
	rs, err := config.LoadRepoSpec(dir, b.cfg.UserHome)
	if err != nil || rs == nil {
		return nil
	}
	return &rs.Layer
}

// preApprove is the repo spec the user approved with an orchestrator's
// agentyard_add_project, for the agent it made: its own once it's in the
// mesh (it may be already).
func (b *Broker) preApprove(addr string, repo *config.Layer) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if a := b.agents[addr]; a != nil {
		if a.spawned == nil { // not started yet: nothing ran on what it found
			a.okRepo = &repoOK{Layer: repo}
		}
		return
	}
	b.preOK[addr] = &repoOK{Layer: repo}
}
