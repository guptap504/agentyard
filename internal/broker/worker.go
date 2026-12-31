package broker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/checkpoint"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// lifecycle: ephemeral (PLAN.md §2, spike P10). An ephemeral
// project has no long-lived agent. Its agent in the broker is a
// dispatcher: tasks queue there, and each one admitted gets a worker,
// project#task, made for it. A worker is an agent like any other (same
// delivery, hooks, start check and recovery), with its own VM
// (project-task, created cold from the project's template), a `git clone
// --shared` of the project as /workspace, a fresh state dir, its own
// socket, and a window named after the task in the project's session.
//
// The task is retargeted to the worker (Task.To), so replies, get_task,
// cancels and stops work as for any agent. A worker's a2a_reply is held
// until its turn ends; then its commits are bundled in the VM, verified
// and fetched into the project as agentyard/<task> on the host, and the
// reply goes out with the branch and commit. The user's checkout is never
// written. Then the worker is removed: VM, clone, state and socket, unless
// a person touched it (kept until its window closes) or its task failed
// with keep_failed (kept until agentyard discard).

// workerFloor is the free space under which no new worker is made: its
// tasks queue until there's room.
const workerFloor = 2 * disk.GB

// Why a finished worker is kept.
const (
	keptTouched = "touched"     // a person focused or typed into it: kept until its window closes
	keptFailed  = "keep_failed" // its task failed or was cancelled, and keep_failed is set
	keptLand    = "land_failed" // its commits couldn't land: kept so nothing is lost
	keptOrphan  = "orphan"      // found at start with no record of its task
)

// workerState is a worker agent's own part. Guarded by Broker.mu.
type workerState struct {
	project string // the project's address
	task    string
	base    string // the commit its branch starts from
	dirty   bool   // the project's checkout had uncommitted changes when it was made
	objects string // the object store its clone borrows (mounted read-only)
	// reply is its a2a_reply, held until its commits have landed.
	reply   *wire.ReplyParams
	landing bool
	landed  bool
	commit  string // what landed on agentyard/<task>; "" with landed: no commits
	landErr string
	kept    string // why it's kept (kept*); "" while it isn't
	removed bool   // cleanup has begun
}

// workerRecord is a worker as persisted with its agent record.
type workerRecord struct {
	Project string            `json:"project"`
	Task    string            `json:"task"`
	Base    string            `json:"base,omitempty"`
	Dirty   bool              `json:"dirty,omitempty"`
	Objects string            `json:"objects,omitempty"`
	Reply   *wire.ReplyParams `json:"reply,omitempty"`
	Landed  bool              `json:"landed,omitempty"`
	Commit  string            `json:"commit,omitempty"`
	LandErr string            `json:"land_error,omitempty"`
	Kept    string            `json:"kept,omitempty"`
}

func (w *workerState) record() *workerRecord {
	return &workerRecord{Project: w.project, Task: w.task, Base: w.base, Dirty: w.dirty, Objects: w.objects,
		Reply: w.reply, Landed: w.landed, Commit: w.commit, LandErr: w.landErr, Kept: w.kept}
}

// machineLister is a VM driver that can list machines (smolvm machine
// ls), for the startup sweep of worker VMs.
type machineLister interface {
	List(ctx context.Context) ([]driver.Machine, error)
}

// dispatches reports whether the agent is an ephemeral project's
// dispatcher: its tasks go to workers. Callers hold mu.
func (b *Broker) dispatches(a *agent) bool {
	p := a.policy()
	return a.worker == nil && p != nil && p.Sub == "" && p.Local() && p.Lifecycle == "ephemeral" && p.Ephemeral != nil
}

// workerRefusal is why Up and Restart don't apply to an agent: an
// ephemeral project has no agent to start, and a worker starts with its
// task. Callers hold mu.
func (b *Broker) workerRefusal(a *agent) error {
	switch {
	case a.worker != nil:
		return fmt.Errorf("%s is a worker: it starts with its task, and agentyard discard %s removes it", a.addr, a.addr)
	case b.dispatches(a):
		return fmt.Errorf("%s is ephemeral: it has no agent to start; each task sent to it gets its own worker (agentyard list shows them as %s#<task>)", a.addr, a.addr)
	}
	return nil
}

// workers is every worker of the project ("" = all), sorted. Callers
// hold mu.
func (b *Broker) workers(project string) []*agent {
	var out []*agent
	for _, a := range b.agentList() {
		if a.worker != nil && (project == "" || a.worker.project == project) {
			out = append(out, a)
		}
	}
	return out
}

// busyWorkers counts workers whose task is still open: those of the
// project, and all of them. A finished worker that's kept doesn't count.
// Callers hold mu.
func (b *Broker) busyWorkers(project string) (mine, all int) {
	for _, w := range b.workers("") {
		if t := b.tasks[w.worker.task]; t != nil && t.open() {
			all++
			if w.worker.project == project {
				mine++
			}
		}
	}
	return mine, all
}

// freeSpace is the free space on the agentyard home's volume.
func (b *Broker) freeSpace() (int64, error) {
	if b.cfg.FreeSpace != nil {
		return b.cfg.FreeSpace(b.cfg.Dir)
	}
	return disk.Free(b.cfg.Dir)
}

// dispatchOnce moves the dispatcher's queue forward: each task that may
// start gets a worker, in order, within max_parallel, max_workers and the
// disk floor; the rest stay queued and their senders hear why. It
// reports whether to look again. Called without the lock.
func (b *Broker) dispatchOnce(a *agent) bool {
	b.mu.Lock()
	n := len(a.queue)
	b.mu.Unlock()
	if n == 0 {
		return false
	}
	free, ferr := b.freeSpace()

	b.mu.Lock()
	now := b.clk.Now()
	e := a.policy().Ephemeral
	maxAll := b.mesh().MaxWorkers
	if maxAll <= 0 {
		maxAll = config.DefaultMaxWorkers
	}
	mine, all := b.busyWorkers(a.addr)
	var made []*agent
	keep := a.queue[:0]
	for _, d := range a.queue {
		if d.kind != kindTask || d.task == nil {
			// A reply or cancel for the project itself: an ephemeral
			// project has no agent to type it into. Replies stay listed by
			// a2a_check_inbox; the rest go.
			if d.kind == kindReply {
				keep = append(keep, d)
			}
			continue
		}
		t := d.task
		why := ""
		switch {
		case obsolete(d):
			b.audit(audit.Entry{Kind: "dropped", Agent: a.addr, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"kind": d.kind, "why": "closed before a worker took it"}})
			continue
		case t.Status == wire.TaskAwaitingApproval:
			keep = append(keep, d) // sendTask told the sender
			continue
		case b.pausedFor(d):
			why = pausedWhy
		case a.removed:
			why = a.addr + " was removed from mesh.yaml"
		case mine >= e.MaxParallel:
			why = fmt.Sprintf("queued (%d workers busy, max_parallel %d)", mine, e.MaxParallel)
		case all >= maxAll:
			why = fmt.Sprintf("queued (%d workers busy on this host, max_workers %d)", all, maxAll)
		case ferr == nil && free < workerFloor:
			why = fmt.Sprintf("queued (only %s free; a new worker needs %s: agentyard clean shows what it can free)", disk.Human(free), disk.Human(workerFloor))
		}
		if why != "" {
			if key := "workers|" + why; d.heldWhy != key {
				d.heldWhy, d.heldSince, d.heldShown = key, now, true
				b.taskEvent(a.addr, t, progress.StepTaskQueued, progress.Info, fmt.Sprintf("%s from %s: %s: %s", t.ID, t.From, a.addr, why),
					map[string]any{"reason": "workers", "workers": mine, "max_parallel": e.MaxParallel, "position": len(keep) + 1}, 0)
			}
			keep = append(keep, d)
			continue
		}
		made = append(made, b.newWorker(a, t))
		mine++
		all++
	}
	a.queue = keep
	b.persistLocked()
	b.mu.Unlock()
	for _, w := range made {
		b.prepareWorker(w)
	}
	return false
}

// dispatchNote is what a sender's progress and status say about a task
// still waiting at its ephemeral project's dispatcher ("" if it isn't).
// Callers hold mu.
func (b *Broker) dispatchNote(t *Task) string {
	a := b.agents[t.To]
	if a == nil || !b.dispatches(a) || t.Status != wire.TaskSubmitted {
		return ""
	}
	for _, d := range a.queue {
		if d.task == t && d.kind == kindTask {
			if b.pausedFor(d) {
				return "" // held by the pause, not by the workers: holdNote says so
			}
			if why, ok := strings.CutPrefix(d.heldWhy, "workers|"); ok {
				return t.To + ": " + why
			}
			return t.To + ": starting a worker"
		}
	}
	return ""
}

// newWorker makes the worker agent for a task and gives it the task.
// Callers hold mu.
func (b *Broker) newWorker(p *agent, t *Task) *agent {
	ps := p.policy()
	s := ps.ForTask(t.ID)
	w := &agent{addr: s.Address(), spec: s, want: s, m: state.New(), tabs: map[string]string{},
		worker: &workerState{project: p.addr, task: t.ID}}
	w.m.Apply(state.ChildExited{At: b.clk.Now()}) // stopped until its start
	b.agents[w.addr] = w
	t.To = w.addr
	t.checkpointed = true // the checkout is never written: nothing to checkpoint
	t.Updated = b.clk.Now()
	b.audit(audit.Entry{Kind: "worker_created", Agent: w.addr, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"project": p.addr}})
	b.taskEvent(w.addr, t, progress.StepTaskQueued, progress.Info, fmt.Sprintf("%s from %s: %s is ephemeral, so a new worker %s takes it", t.ID, t.From, p.addr, w.addr), map[string]any{"worker": w.addr, "project": p.addr}, 0)
	return w
}

// prepareWorker finds the worker's base in the project (git, so without
// the lock) and hands it its task. A project that can't have workers (not
// a git repo, no commits, a bad base) fails the task.
func (b *Broker) prepareWorker(w *agent) {
	b.mu.Lock()
	dir, base, task := w.spec.Path, w.spec.Ephemeral.Base, w.worker.task
	b.mu.Unlock()
	sha, dirty, err := checkpoint.WorkerBase(b.ctx, dir, base)

	b.mu.Lock()
	t := b.tasks[task]
	if err != nil {
		if t != nil {
			b.failTask(t, "no worker: "+err.Error())
		}
		delete(b.agents, w.addr)
		b.forgetLocked(w.addr)
		b.mu.Unlock()
		b.publish()
		return
	}
	w.worker.base, w.worker.dirty = sha, dirty
	if t != nil && t.open() {
		b.enqueue(w, b.taskDelivery(t, ""), false)
	}
	b.persistLocked()
	b.mu.Unlock()
	b.kick(w)
	b.publish()
}

// resolveFor is the spec an agent's start runs: its own, resolved from the
// mesh as it is now; a worker's is its project's, made for its task.
func (b *Broker) resolveFor(a *agent) (*spec.Spec, error) {
	s, _, err := b.resolveStart(a)
	return s, err
}

// resolveStart is resolveFor, and what was approved of its repo spec, which
// it's held to (repohold.go).
func (b *Broker) resolveStart(a *agent) (*spec.Spec, *repoOK, error) {
	b.mu.Lock()
	ws, owner, addr, sub := a.worker, b.ownerOf(a), a.addr, ""
	task := ""
	if ws == nil {
		addr, sub = config.MainOf(addr), config.SubOf(addr)
	}
	if ws != nil {
		addr, task = ws.project, ws.task
	}
	b.mu.Unlock()
	s, err := b.cfg.Resolve(addr)
	if err != nil {
		return nil, nil, err
	}
	if owner == nil && s.Repo != nil {
		return nil, nil, fmt.Errorf("%s isn't in the mesh any more", addr)
	}
	ps, ok, err := b.holdRepo(b.mesh(), owner, s)
	if err == nil && sub != "" {
		if ps = ps.Subagent(sub); ps == nil {
			return nil, nil, fmt.Errorf("%s has no subagent %s in mesh.yaml any more", addr, sub)
		}
	}
	if err != nil || ws == nil {
		return ps, ok, err
	}
	if ps.Ephemeral == nil { // no longer ephemeral: the task still runs as it was dispatched
		ps.Ephemeral = &config.Ephemeral{MaxParallel: config.DefaultMaxParallel, Base: config.BaseHead}
	}
	return ps.ForTask(task), ok, nil
}

// gitObjectsOf is the object store a worker's clone borrows ("" for any
// other agent, or before its clone: the plan's default).
func (b *Broker) gitObjectsOf(a *agent) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if a.worker == nil {
		return ""
	}
	return a.worker.objects
}

// workerWorkspace is a worker's start step between its spec and its
// template: its git clone --shared of the project on agentyard/<task> at
// its base (kept from an earlier start), its result dir, its socket, and
// a copy of the project agent's Claude memory for a new state dir. It
// returns the plan, made again if the clone borrows from somewhere else
// than planned. A no-op for other agents.
func (b *Broker) workerWorkspace(ctx context.Context, a *agent, s *spec.Spec, p *spec.Plan, rep *progress.Reporter) (*spec.Plan, error) {
	if p.Worker == nil {
		return p, nil
	}
	rep.Begin(progress.StepWorkspace)
	b.mu.Lock()
	ws := a.worker
	base, dirty := ws.base, ws.dirty
	b.mu.Unlock()
	if base == "" { // a record from before its base was found
		var err error
		if base, dirty, err = checkpoint.WorkerBase(ctx, s.Path, s.Ephemeral.Base); err != nil {
			return p, err
		}
	}
	w := p.Worker
	var objects, msg string
	detail := map[string]any{"clone": w.Clone, "branch": w.Branch, "base": base, "dirty": dirty}
	if _, err := os.Lstat(w.Clone); err == nil {
		if objects, err = checkpoint.Alternates(w.Clone); err != nil {
			return p, err
		}
		msg = fmt.Sprintf("its workspace %s is there from an earlier start (branch %s)", config.AbbrevPath(w.Clone, b.mesh().Home), w.Branch)
		detail["reused"] = true
	} else {
		start := b.clk.Now()
		var err error
		if objects, err = checkpoint.CloneWorker(ctx, s.Path, w.Clone, w.Branch, base, spec.WorkerObjectsAt); err != nil {
			return p, err
		}
		msg = fmt.Sprintf("git clone --shared of %s into %s, on new branch %s at %s", config.AbbrevPath(s.Path, b.mesh().Home), config.AbbrevPath(w.Clone, b.mesh().Home), w.Branch, shortSHA(base))
		if dirty {
			msg += " (your checkout's uncommitted changes aren't in it)"
		}
		detail["elapsed_ms"] = b.clk.Now().Sub(start).Milliseconds()
	}
	if err := os.MkdirAll(w.Out, 0o700); err != nil {
		return p, err
	}
	state := s.StateDir(b.cfg.Dir)
	if _, err := os.Lstat(state); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(state, 0o700); err != nil {
			return p, err
		}
		n := 0
		for _, h := range hn.All() {
			if m := h.Context().Memory; m.Home != "" {
				n += copyMemory(filepath.Join(b.cfg.Dir, "state", s.Name, filepath.FromSlash(m.Home)), filepath.Join(state, filepath.FromSlash(m.Home)), m.Rel)
			}
		}
		if n > 0 {
			detail["memory_files"] = n
		}
	}
	b.mu.Lock()
	ws.base, ws.dirty, ws.objects = base, dirty, objects
	b.persistLocked()
	b.mu.Unlock()
	if objects != w.Objects {
		var err error
		has := spec.HasConversation(state, s.Workdir())
		if p, err = spec.PlanSpawn(s, b.planEnvWith(func(e *spec.Env) { e.HasConversation = has; e.GitObjects = objects })); err != nil {
			return p, err
		}
	}
	// Its socket, before the VM is created with it (--mount-socket).
	if err := b.listenAgent(a.addr, strings.TrimSuffix(filepath.Base(w.Socket), ".sock"), false); err != nil {
		return p, err
	}
	rep.OK(progress.StepWorkspace, msg, detail)
	return p, nil
}

// copyMemory copies the project agent's harness memory (rel in its
// config home, Context.Memory: Claude's projects/-workspace/memory/,
// regular files only, never following a link: the agent's state dir is
// guest-writable) into a new worker's config dir, as a snapshot
// discarded with the worker. It returns the number of files copied.
func copyMemory(fromCfg, toCfg, rel string) int {
	root, err := os.OpenRoot(fromCfg)
	if err != nil {
		return 0
	}
	defer root.Close()
	n := 0
	_ = fs.WalkDir(root.FS(), rel, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil // a dir is walked; links and the rest are skipped
		}
		src, err := root.Open(p)
		if err != nil {
			return nil
		}
		defer src.Close()
		if fi, err := src.Stat(); err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
			return nil
		}
		dst := filepath.Join(toCfg, filepath.FromSlash(p))
		if os.MkdirAll(filepath.Dir(dst), 0o700) != nil {
			return nil
		}
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil
		}
		defer out.Close()
		if _, err := io.Copy(out, src); err == nil {
			n++
		}
		return nil
	})
	return n
}

// workerDelivery is a worker's task envelope: where it works, and how its
// work comes back. Callers hold mu.
func (b *Broker) workerDelivery(w *agent, t *Task) *delivery {
	ws := w.worker
	branch := spec.WorkerBranch(ws.task)
	dirty := ""
	if ws.dirty {
		dirty = fmt.Sprintf(" Uncommitted changes in the user's checkout of %s are not in this copy.", ws.project)
	}
	body := fmt.Sprintf("%s\n\n(agentyard: task %s from %s. You are a fresh worker for %s, made for this task only: /workspace is a git clone of the project on branch %s, from %s.%s Commit your work on %s. When done, call a2a_reply once with task_id %q, a summary %s can act on, and artifacts {files, tests, deviations, breaking}: deviations is anything you did differently from what was asked, breaking is any contract change. agentyard then lands your commits in the project as branch %s and adds the branch and commit to your reply. Anything not committed is discarded with this worker.)",
		t.Message, t.ID, t.From, ws.project, branch, shortSHA(ws.base), dirty, branch, t.ID, t.From, branch)
	return b.newDelivery(kindTask, t.From, t, body)
}

// workerBrief is a worker's SessionStart context. Callers hold mu.
func (b *Broker) workerBrief(a *agent) string {
	s, ws := a.spec, a.worker
	from := ""
	if t := b.tasks[ws.task]; t != nil {
		from = " from `" + t.From + "`"
	}
	var w strings.Builder
	fmt.Fprintf(&w, "agentyard brief (replaces any earlier agentyard brief): you are `%s`, a worker for the project `%s`, made for one task (%s%s) in an agentyard mesh of project agents. /workspace is a fresh git clone of the project on branch %s; the user's own checkout isn't here, and nothing outside your commits survives the task.",
		a.addr, ws.project, ws.task, from, spec.WorkerBranch(ws.task))
	var ro []string
	for _, r := range s.Reads {
		if _, ok := s.ReadPaths[r]; ok {
			ro = append(ro, fmt.Sprintf("`%s` at /peers/%s", r, r))
		}
	}
	if len(ro) > 0 {
		fmt.Fprintf(&w, " Read-only copies of other projects are mounted for you: %s.", strings.Join(ro, ", "))
	}
	fmt.Fprintf(&w, " Messages that start with `[a2a · from <agent> · task %s]` are your task: do the work, commit it on %s, then call a2a_reply(task_id, summary, artifacts) once; agentyard lands your branch in the project and sends the reply with its commit."+
		" You can't delegate: a2a_send_task, a2a_list_peers and a2a_cancel_task aren't available to workers. a2a_get_task shows your task, and a2a_check_inbox its full text.", ws.task, spec.WorkerBranch(ws.task))
	return w.String()
}

// workerTools are the tools a worker may call.
var workerTools = []string{wire.MethodReply, wire.MethodGetTask, wire.MethodCheckInbox}

// workerCall refuses the tools a worker may not call (P10): it replies to
// its own task and reads it, nothing else. Callers hold mu.
func (b *Broker) workerCall(caller, method string) error {
	a := b.agents[caller]
	if a == nil || a.worker == nil || slices.Contains(workerTools, method) {
		return nil
	}
	b.audit(audit.Entry{Kind: "guardrail", Agent: caller, Detail: map[string]any{"limit": "worker", "method": method}})
	return toolErr("%s is an ephemeral worker for task %s: it can't call %s (workers may only call a2a_reply, a2a_get_task and a2a_check_inbox). Do the work in /workspace yourself, and say in your reply what another project would need to do.", caller, a.worker.task, method)
}

// holdWorkerReply holds a worker's a2a_reply until its commits have landed
// (its turn may still commit more): the reply goes to the sender then,
// with the branch and commit. A later reply replaces a held one. Callers
// hold mu.
func (b *Broker) holdWorkerReply(caller string, t *Task, p wire.ReplyParams) (wire.ReplyResult, bool) {
	a := b.agents[caller]
	if a == nil || a.worker == nil || a.worker.landed {
		return wire.ReplyResult{}, false
	}
	held := p
	a.worker.reply = &held
	branch := spec.WorkerBranch(a.worker.task)
	b.audit(audit.Entry{Kind: "worker_replied", Agent: caller, Task: t.ID, Trace: t.Trace, Detail: map[string]any{"tool_use_id": p.ToolUseID}})
	b.note(caller, progress.OpWorker, progress.StepLand, fmt.Sprintf("%s replied to %s; its commits land as %s once its turn ends", caller, t.ID, branch), map[string]any{progress.DetailTask: t.ID, "branch": branch})
	b.persistLocked()
	return wire.ReplyResult{OK: true, TaskID: t.ID, DeliveredTo: t.From,
		Note: fmt.Sprintf("Received. When this turn ends, agentyard lands your commits on %s in the project and sends your reply to %s with the branch and commit. Make no more changes; end your turn now.", branch, t.From)}, true
}

// landable reports whether a worker's turn is over, so its commits can be
// bundled: not working, starting or blocked mid-turn. Callers hold mu.
func landable(a *agent, now time.Time) bool {
	if a.spawning {
		return false
	}
	switch a.m.State(now) {
	case state.Idle, state.Waiting, state.Stopped, state.Unknown, state.Error:
		return true
	}
	return false
}

// workerTick moves every worker on: a start that can't succeed fails its
// task, a held reply lands once its turn is over, and a finished worker
// is kept or removed. Called from tick without the lock.
func (b *Broker) workerTick() {
	b.mu.Lock()
	now := b.clk.Now()
	var land, remove, reland []string
	for _, w := range b.workers("") {
		ws := w.worker
		if ws.removed || ws.landing {
			continue
		}
		t := b.tasks[ws.task]
		switch {
		case t != nil && t.open() && w.startBlocked() != nil && w.startBlocked().login == nil && !w.spawning: // one that waits for a login starts once it's there
			b.failTask(t, "its worker can't start: "+w.startBlocked().msg)
		case t != nil && t.open() && ws.reply != nil && landable(w, now):
			ws.landing = true
			land = append(land, w.addr)
		case t != nil && t.open():
		case ws.kept == keptTouched:
			if b.stoppedNow(w, now) {
				ws.removed = true
				reland = append(reland, w.addr) // its window closed: discarded, after landing what was added
			}
		case ws.kept != "":
		case t == nil:
			ws.kept = keptOrphan
			b.persistLocked()
		case t.Status != wire.TaskCompleted && w.policy().Ephemeral != nil && w.policy().Ephemeral.KeepFailed:
			ws.kept = keptFailed
			b.note(w.addr, progress.OpWorker, progress.StepCleanup, fmt.Sprintf("%s %s, and keep_failed is set: the worker is kept (VM %s, workspace %s); agentyard discard %s removes it", t.ID, t.Status, w.spec.VMName(), config.AbbrevPath(spec.WorkerClone(b.cfg.Dir, w.spec.Name, ws.task), b.mesh().Home), w.addr), map[string]any{"kept": keptFailed})
			b.persistLocked()
		case w.touched && !b.stoppedNow(w, now):
			ws.kept = keptTouched
			b.note(w.addr, progress.OpWorker, progress.StepCleanup, fmt.Sprintf("%s is done, but you've been at its pane, so it's kept: close its window to discard it", w.addr), map[string]any{"kept": keptTouched})
			b.persistLocked()
		default:
			remove = append(remove, w.addr)
		}
	}
	b.mu.Unlock()
	for _, addr := range land {
		b.clk.AfterFunc(0, func() { b.landWorker(addr) })
	}
	for _, addr := range remove {
		b.mu.Lock()
		if w := b.agents[addr]; w != nil && w.worker != nil {
			w.worker.removed = true
		}
		b.mu.Unlock()
		b.clk.AfterFunc(0, func() { _ = b.removeWorker(addr, "done") })
	}
	for _, addr := range reland {
		b.clk.AfterFunc(0, func() { b.relandAndRemove(addr) })
	}
}

// relandAndRemove removes a touched worker once its window has closed.
// A person may have committed more in it after its reply: those commits
// land first, as a fast-forward of agentyard/<task>. If they can't, it's
// kept. Called without the lock.
func (b *Broker) relandAndRemove(addr string) {
	b.mu.Lock()
	w := b.agents[addr]
	if w == nil || w.worker == nil {
		b.mu.Unlock()
		return
	}
	ws, s := w.worker, w.spec
	landed, before := ws.landed, ws.commit
	branch := spec.WorkerBranch(ws.task)
	base, objects, out := ws.base, ws.objects, spec.WorkerOut(b.cfg.Dir, s.Name, ws.task)
	b.mu.Unlock()
	if landed {
		commit, err := b.bundleAndFetch(s, s.VMName(), branch, base, objects, out)
		b.mu.Lock()
		switch {
		case err != nil:
			ws.removed, ws.kept, ws.landErr = false, keptLand, err.Error()
			progress.NewReporter(b.sink(), addr, progress.OpWorker, b.clk.Now).Fail(progress.StepLand, "couldn't land what was committed in "+addr+" after its reply: "+err.Error(), err,
				"the worker is kept with its commits; agentyard discard "+addr+" removes it", map[string]any{"branch": branch})
			b.persistLocked()
			b.mu.Unlock()
			b.publish()
			return
		case commit != before && commit != "":
			ws.commit = commit
			b.note(addr, progress.OpWorker, progress.StepLand, fmt.Sprintf("landed the commits made in %s after its reply: %s is at %s now", addr, branch, shortSHA(commit)), map[string]any{"branch": branch, "commit": commit})
		}
		b.mu.Unlock()
	}
	_ = b.removeWorker(addr, "its window closed")
}

// landWorker bundles a worker's commits in its VM (started, or recreated
// cold with the same mounts, if it's down), verifies and fetches the
// bundle into the project as agentyard/<task>, and sends its held reply
// with the branch and commit. If they can't land, the task fails and the
// worker is kept, so nothing is lost. Called without the lock.
func (b *Broker) landWorker(addr string) {
	b.mu.Lock()
	w := b.agents[addr]
	if w == nil || w.worker == nil {
		b.mu.Unlock()
		return
	}
	ws, s := w.worker, w.spec
	task, base, objects := ws.task, ws.base, ws.objects
	vm := s.VMName()
	branch := spec.WorkerBranch(task)
	out := spec.WorkerOut(b.cfg.Dir, s.Name, task)
	rep := progress.NewReporter(b.sink(), addr, progress.OpWorker, b.clk.Now)
	b.mu.Unlock()

	rep.Begin(progress.StepLand)
	start := b.clk.Now()
	commit, err := b.bundleAndFetch(s, vm, branch, base, objects, out)

	b.mu.Lock()
	ws.landing = false
	t := b.tasks[task]
	if t == nil || !t.open() {
		b.mu.Unlock()
		return // cancelled or failed meanwhile: workerTick decides the rest
	}
	detail := map[string]any{progress.DetailTask: task, "branch": branch, "elapsed_ms": b.clk.Now().Sub(start).Milliseconds()}
	if err != nil {
		ws.landErr, ws.kept = err.Error(), keptLand
		detail[progress.DetailError] = err.Error()
		rep.Fail(progress.StepLand, "couldn't land "+addr+"'s commits as "+branch+": "+err.Error(), err, "the worker is kept with its commits; agentyard discard "+addr+" removes it", detail)
		b.failTask(t, fmt.Sprintf("its commits couldn't land as %s (%v); the worker %s is kept with them", branch, err, addr))
		b.persistLocked()
		b.mu.Unlock()
		b.publish()
		return
	}
	ws.landed, ws.commit = true, commit
	p := *ws.reply
	arts := wire.Artifacts{}
	if p.Artifacts != nil {
		arts = *p.Artifacts
	}
	if commit != "" {
		arts.Branch, arts.Commit = branch, commit
		detail["commit"] = commit
		rep.OK(progress.StepLand, fmt.Sprintf("landed %s's commits in %s as %s at %s (your checkout is untouched)", addr, config.AbbrevPath(s.Path, b.mesh().Home), branch, shortSHA(commit)), detail)
	} else {
		arts.Branch, arts.Commit = "", ""
		p.Summary += "\n(agentyard: the worker made no commits, so no branch was landed.)"
		rep.OK(progress.StepLand, addr+" made no commits: nothing to land", detail)
	}
	p.Artifacts = &arts
	b.audit(audit.Entry{Kind: "worker_landed", Agent: addr, Task: task, Trace: t.Trace, Detail: map[string]any{"branch": branch, "commit": commit}})
	b.persistLocked()
	b.mu.Unlock()
	if _, err := b.reply(addr, p); err != nil {
		b.mu.Lock()
		b.audit(audit.Entry{Kind: "worker_reply_failed", Agent: addr, Task: task, Detail: map[string]any{"error": err.Error()}})
		b.mu.Unlock()
	}
	b.publish()
}

// bundleAndFetch is landWorker's I/O: the bundle in the VM, then the
// verify and fetch on the host (never git in the worker's clone, whose
// .git is the worker's to write). It returns the landed commit, "" for no
// commits.
func (b *Broker) bundleAndFetch(s *spec.Spec, vm, branch, base, objects, out string) (string, error) {
	ctx := b.ctx
	m, err := b.cfg.VM.Machine(ctx, vm)
	if err != nil {
		return "", err
	}
	switch {
	case m.Exists && m.Running:
	case m.Exists:
		if err := b.cfg.VM.Start(ctx, vm); err != nil {
			return "", fmt.Errorf("starting %s to bundle its commits: %w", vm, err)
		}
	default:
		// The VM is gone: make it again, cold, with the same mounts, just
		// to bundle the clone's commits.
		p, err := spec.PlanSpawn(s, b.planEnvWith(func(e *spec.Env) { e.GitObjects = objects }))
		if err != nil {
			return "", err
		}
		if err := b.cfg.VM.Create(ctx, createArgv(p)); err != nil {
			return "", fmt.Errorf("recreating %s to bundle its commits: %w", vm, err)
		}
		if err := b.cfg.VM.Start(ctx, vm); err != nil {
			return "", fmt.Errorf("starting %s to bundle its commits: %w", vm, err)
		}
	}
	argv := append(slices.Clone(checkpoint.BundleScript), branch, base)
	if err := b.cfg.VM.Exec(ctx, vm, argv); err != nil {
		return "", fmt.Errorf("git bundle in %s: %w", vm, err)
	}
	if _, err := os.Lstat(filepath.Join(out, "none")); err == nil {
		return "", nil
	}
	bundle := filepath.Join(out, "result.bundle")
	if fi, err := os.Lstat(bundle); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s wrote no bundle", vm)
	}
	return checkpoint.LandBundle(ctx, s.Path, bundle, branch)
}

// Discard removes a worker now (agentyard discard, or agentyard stop on a
// worker): its task fails if it's still open, and its window, VM, clone,
// state and socket go, kept or not.
func (b *Broker) Discard(addr string) error {
	b.mu.Lock()
	w := b.agents[addr]
	if w == nil || w.worker == nil {
		b.mu.Unlock()
		if _, _, ok := spec.ParseWorker(addr); ok {
			return fmt.Errorf("no worker %s (agentyard list shows them)", addr)
		}
		return fmt.Errorf("%s isn't a worker: agentyard discard takes <project>#<task>", addr)
	}
	if t := b.tasks[w.worker.task]; t != nil && t.open() {
		b.failTask(t, "discarded by the user")
	}
	w.worker.removed = true
	b.mu.Unlock()
	return b.removeWorker(addr, "discarded")
}

// removeWorker deletes a worker: its window (the harness exits), its VM,
// its clone, result dir and state dir, its socket, and its record. A
// session it leaves with no windows is destroyed. Called without the lock.
func (b *Broker) removeWorker(addr, why string) error {
	b.mu.Lock()
	w := b.agents[addr]
	if w == nil || w.worker == nil {
		b.mu.Unlock()
		return nil
	}
	s, ws := w.spec, w.worker
	blk := w.block
	session := blk.SessionID
	if session == "" {
		session = w.watching
	}
	if blk.ID != "" {
		delete(b.byBlock, blk.ID) // its close is no longer the agent's: not a stop
	}
	if d := w.inflight; d != nil && d.confirm != nil {
		d.confirm.Stop()
	}
	w.block, w.queue, w.inflight, w.turn, w.current = driver.Block{}, nil, nil, nil, ""
	w.m.Apply(state.ChildExited{At: b.clk.Now()})
	unwatch := w.stopWatch
	w.stopWatch, w.watching = nil, ""
	ln := b.listeners[addr]
	delete(b.listeners, addr)
	rex := b.rexOf(w)
	kept := ws.kept
	rep := progress.NewReporter(b.sink(), addr, progress.OpWorker, b.clk.Now)
	rep.Begin(progress.StepCleanup)
	b.mu.Unlock()

	var errs []error
	var parts []string
	if blk.ID != "" {
		if err := rex.CloseBlock(b.ctx, blk.SessionID, blk.ID); err != nil {
			errs = append(errs, err)
		} else {
			parts = append(parts, "closed its window")
		}
	}
	vm := s.VMName()
	if m, err := b.cfg.VM.Machine(b.ctx, vm); err != nil {
		errs = append(errs, err)
	} else if m.Exists {
		if fe := b.foreignVM(m); fe != nil {
			errs = append(errs, fe) // never delete another home's VM
		} else if err := b.cfg.VM.Delete(b.ctx, vm); err != nil {
			errs = append(errs, err)
			parts = append(parts, "couldn't delete its VM "+vm+": "+err.Error())
		} else {
			parts = append(parts, "deleted its VM "+vm)
		}
	}
	for _, dir := range []string{spec.WorkerClone(b.cfg.Dir, s.Name, ws.task), spec.WorkerOut(b.cfg.Dir, s.Name, ws.task), s.StateDir(b.cfg.Dir)} {
		if err := removeUnder(dir, b.cfg.Dir); err != nil {
			errs = append(errs, err)
		}
	}
	parts = append(parts, "removed its workspace and state")
	if ln != nil {
		ln.Close()
	}
	_ = os.Remove(s.SocketPath(b.cfg.Dir))
	if unwatch != nil {
		unwatch()
	}
	b.dropEmptySession(addr, session, &errs, &parts)
	err := errors.Join(errs...)

	b.mu.Lock()
	delete(b.agents, addr)
	b.forgetLocked(addr)
	detail := map[string]any{"why": why, "vm": vm, "kept": kept}
	b.audit(audit.Entry{Kind: "worker_removed", Agent: addr, Task: ws.task, Detail: map[string]any{"why": why, "error": errString(err)}})
	msg := "removed (" + why + "): " + strings.Join(parts, "; ")
	if err != nil {
		rep.Fail(progress.StepCleanup, msg, err, "smolvm machine ls shows what's left; agentyard clean removes leftovers", detail)
	} else {
		rep.OK(progress.StepCleanup, msg, detail)
	}
	b.mu.Unlock()
	b.publish()
	b.mu.Lock()
	if p := b.agents[ws.project]; p != nil {
		b.kick(p) // a slot is free: the next queued task may start
	}
	b.mu.Unlock()
	return err
}

// forgetLocked drops a gone worker's live state and persisted record.
// Callers hold mu.
func (b *Broker) forgetLocked(addr string) {
	delete(b.live, addr)
	if b.cfg.Store != nil {
		key := keyAgent + addr
		b.saved[key] = "{}"
		b.cfg.Store.Put(key, []byte("{}")) // a tombstone: an empty record restores nothing
	}
}

// removeUnder removes dir, which must be under home (never a path from
// the guest), without following links.
func removeUnder(dir, home string) error {
	if !underDir(dir, home) {
		return fmt.Errorf("refusing to remove %s: it isn't under %s", dir, home)
	}
	return os.RemoveAll(dir)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// restoreWorkers makes the worker agents of the persisted records, before
// Start reconciles every agent. A worker whose project left the mesh isn't
// restored: its task fails, and the sweep removes its VM. Callers hold mu.
func (b *Broker) restoreWorkers(recs map[string]agentRecord) {
	now := b.clk.Now()
	for addr, rec := range recs {
		r := rec.Worker
		if r == nil || b.agents[addr] != nil {
			continue
		}
		p := b.agents[r.Project]
		if p == nil {
			if t := b.tasks[r.Task]; t != nil && t.open() {
				b.failTask(t, r.Project+" was removed from mesh.yaml")
			}
			continue
		}
		s := p.policy().ForTask(r.Task)
		if s.Ephemeral == nil {
			s.Ephemeral = &config.Ephemeral{MaxParallel: config.DefaultMaxParallel, Base: config.BaseHead}
		}
		w := &agent{addr: addr, spec: s, want: s, m: state.New(), tabs: map[string]string{}, worker: &workerState{
			project: r.Project, task: r.Task, base: r.Base, dirty: r.Dirty, objects: r.Objects, reply: r.Reply,
			landed: r.Landed, commit: r.Commit, landErr: r.LandErr, kept: r.Kept,
		}}
		w.m.Apply(state.ChildExited{At: now})
		b.agents[addr] = w
	}
}

// sweepWorkers handles worker VMs at start that no record explains (P10
// "reconcile the agentyard.role=worker VMs"): one whose workspace is gone
// is deleted; one with its workspace still there is kept as an orphan,
// listed, for agentyard discard. Only this home's VMs are looked at.
// Called without the lock.
func (b *Broker) sweepWorkers() {
	lister, ok := b.cfg.VM.(machineLister)
	if !ok {
		return
	}
	if b.hung[b.cfg.VM] {
		return
	}
	lctx, cancel := context.WithTimeout(b.ctx, machineTimeout)
	ms, err := lister.List(lctx)
	cancel()
	if err != nil {
		b.mu.Lock()
		b.audit(audit.Entry{Kind: "worker_sweep_failed", Detail: map[string]any{"error": err.Error()}})
		b.mu.Unlock()
		return
	}
	home, prefix := spec.HomeID(b.cfg.Dir), spec.VMPrefix(b.mesh().Dir, b.mesh().Home)
	for _, m := range ms {
		project, task := m.Labels[spec.LabelAgent], m.Labels[spec.LabelTask]
		if m.Labels[spec.LabelRole] != spec.RoleWorker || m.Labels[spec.LabelHome] != home || m.Name != prefix+spec.WorkerVM(project, task) {
			continue
		}
		addr := spec.WorkerAddress(project, task)
		if _, _, ok := spec.ParseWorker(addr); !ok {
			continue
		}
		clone := spec.WorkerClone(b.cfg.Dir, project, task)
		b.mu.Lock()
		known := b.agents[addr] != nil
		p := b.agents[project]
		_, cerr := os.Lstat(clone)
		if !known && cerr == nil && p != nil {
			// Its record is gone, but its work may not be: keep it.
			s := p.policy().ForTask(task)
			if s.Ephemeral == nil {
				s.Ephemeral = &config.Ephemeral{MaxParallel: config.DefaultMaxParallel, Base: config.BaseHead}
			}
			w := &agent{addr: addr, spec: s, want: s, m: state.New(), tabs: map[string]string{}, worker: &workerState{project: project, task: task, kept: keptOrphan}}
			w.m.Apply(state.ChildExited{At: b.clk.Now()})
			b.agents[addr] = w
			b.note(addr, progress.OpRecover, progress.StepRecover, "found worker VM "+m.Name+" with no record of its task, and its workspace is still there: kept (agentyard discard "+addr+" removes it)", map[string]any{"vm": m.Name})
			b.persistLocked()
			b.mu.Unlock()
			if m.Running {
				_ = b.cfg.VM.Stop(b.ctx, m.Name)
			}
			continue
		}
		b.mu.Unlock()
		if known {
			continue
		}
		err := b.cfg.VM.Delete(b.ctx, m.Name)
		for _, dir := range []string{clone, spec.WorkerOut(b.cfg.Dir, project, task), spec.WorkerStateDir(b.cfg.Dir, project, task)} {
			_ = removeUnder(dir, b.cfg.Dir)
		}
		_ = os.Remove(spec.WorkerSocket(b.cfg.Dir, project, task))
		b.mu.Lock()
		b.audit(audit.Entry{Kind: "worker_swept", Agent: addr, Detail: map[string]any{"vm": m.Name, "error": errString(err)}})
		b.note(addr, progress.OpRecover, progress.StepRecover, "deleted orphaned worker VM "+m.Name+": no record of its task and no workspace", map[string]any{"vm": m.Name})
		b.mu.Unlock()
	}
}

// requeuedWorkers drops, after requeue, the re-delivery of a task whose
// worker already replied: its commits are landed instead (workerTick),
// from the VM made again cold if needed. Callers hold mu.
func (b *Broker) requeuedWorkers() {
	for _, w := range b.workers("") {
		if w.worker.reply == nil && w.worker.kept == "" {
			continue
		}
		w.queue = slices.DeleteFunc(w.queue, func(d *delivery) bool { return d.kind == kindTask })
	}
}

// workerLive is a worker's part of its live state (nil for other
// agents). Callers hold mu.
func (b *Broker) workerLive(a *agent) *registry.WorkerInfo {
	ws := a.worker
	if ws == nil {
		return nil
	}
	info := &registry.WorkerInfo{Project: ws.project, Task: ws.task,
		Path: config.AbbrevPath(spec.WorkerClone(b.cfg.Dir, a.spec.Name, ws.task), b.mesh().Home)}
	t := b.tasks[ws.task]
	if t != nil {
		info.From = t.From
	}
	branch := spec.WorkerBranch(ws.task)
	switch {
	case ws.kept == keptTouched:
		info.Note = "done · touched: close its window to discard"
	case ws.kept == keptFailed:
		info.Note = "kept (keep_failed): agentyard discard " + a.addr + " removes it"
	case ws.kept == keptLand:
		info.Note = "kept: its commits couldn't land (" + oneLine(ws.landErr, 80) + "): agentyard discard " + a.addr + " removes it"
	case ws.kept == keptOrphan:
		info.Note = "kept: no record of its task: agentyard discard " + a.addr + " removes it"
	case ws.landed && ws.commit != "":
		info.Note = "landed " + branch + " at " + shortSHA(ws.commit)
	case ws.landed:
		info.Note = "done: no commits to land"
	case ws.landing:
		info.Note = "landing its commits as " + branch
	case ws.reply != nil:
		info.Note = "replied: its commits land as " + branch + " when its turn ends"
	}
	return info
}

// workerTasks is the tasks persisted for every worker, so Start keeps the
// workers' paths. (Used by tests.)
func (b *Broker) workerAddrs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, w := range b.workers("") {
		out = append(out, w.addr)
	}
	return out
}

// workerSame compares two lives' worker info, for publish.
func workerSame(x, y *registry.WorkerInfo) bool {
	if x == nil || y == nil {
		return x == y
	}
	return *x == *y
}
