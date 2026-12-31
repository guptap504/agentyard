package broker

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
// spec.Hold) applies only once the user has said yes to it, having been
// shown it: AnswerRepo, from the app, the command line or a task they
// approve. The broker keeps, per project, the repo spec as they last
// approved it (repoOK, in its own store, which no sandbox can reach).
//
// No start approves anything, whoever asks for it: the user, the agent, an
// orchestrator, a task, a recovery, another machine. Each starts from the
// approved version, says what it leaves out, and a task asks the user about
// it, unless they said no to it already. Taking things away applies at once.

// methodApproveRepo is the task that asks the user to approve what a
// project's repo spec asks for. It isn't one of the agentyard_* tools,
// so no agent can call it: it runs only as an approved task.
const methodApproveRepo = "agentyard/approve_repo_spec"

// repoOK is a project's repo spec as the user last approved it (Layer
// nil: none of it).
type repoOK struct {
	Layer *config.Layer `json:"layer"`
	Dir   string        `json:"dir,omitempty"` // the project's folder: another's file is another file
}

// repoNo is what a repo spec asked for (spec.RepoChange.ID) when the user
// said no.
type repoNo struct {
	Asks []string `json:"asks"`
}

// MarkAgentAsk says that the next start or restart of addr through the
// daemon (Up, UpFor, Restart) is an agent's doing, not the user's (whose
// start also forgets what the repo spec no longer asks for): an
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

// AsAgent runs fn, a call that starts or restarts addr through the
// daemon, as an agent's: a mark fn didn't use is dropped after it.
func (b *Broker) AsAgent(addr string, fn func() error) error {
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
// a worker, and its main agent, for a subagent. Callers hold mu.
func (b *Broker) ownerOf(a *agent) *agent {
	if a.worker != nil {
		return b.agents[a.worker.project]
	}
	return b.mainOf(a)
}

// holdRepo is s, owner's spec as m and the repo say now, held to the repo
// spec the user approved: ok, which goes to repoStarted.
func (b *Broker) holdRepo(m *config.Mesh, owner *agent, s *spec.Spec) (hs *spec.Spec, ok *repoOK, err error) {
	if owner == nil {
		return s, nil, nil
	}
	b.mu.Lock()
	ok = owner.okRepo
	b.mu.Unlock()
	hs, err = b.holdTo(m, s, ok)
	return hs, ok, err
}

func (b *Broker) holdTo(m *config.Mesh, s *spec.Spec, ok *repoOK) (*spec.Spec, error) {
	if s == nil || s.Kind != spec.KindProject || !s.Local() {
		return s, nil
	}
	var l *config.Layer
	if ok != nil && (ok.Dir == "" || ok.Dir == s.Path) {
		l = ok.Layer
	}
	hs, err := spec.Hold(m, s, l, b.unisolated(s))
	if err == nil && s.RepoErr != "" {
		hs.RepoErr, hs.Warnings = s.RepoErr, s.Warnings
	}
	return hs, err
}

// repoStarted records, after a's start from s, held to ok, that the user's
// start leaves what the repo spec no longer asks for: it asks again, should
// it want that back. Callers hold mu.
func (b *Broker) repoStarted(a *agent, s *spec.Spec, ok *repoOK) {
	user := a.userStart && a.worker == nil
	a.userStart = false
	if user && s != nil && s.Hold != nil && a.okRepo == ok { // else it was approved meanwhile
		a.okRepo = &repoOK{Layer: s.Hold.Now, Dir: s.Path}
	}
}

// repoTold says what a start applies of what changed in the repo spec: what
// needs no yes. Once for each change.
func (b *Broker) repoTold(owner *agent, s *spec.Spec, rep *progress.Reporter) {
	if s.Hold == nil {
		return
	}
	var short []string
	ids := ""
	for _, c := range s.Hold.Changes {
		if !c.Widens {
			short, ids = append(short, c.Short()), ids+c.ID()
		}
	}
	b.mu.Lock()
	known := owner.toldRepo == ids
	owner.toldRepo = ids
	b.mu.Unlock()
	if len(short) > 0 && !known {
		rep.Info(progress.StepSpec, "its "+specFile(s)+" changed, which applies: "+strings.Join(short, "; "), map[string]any{"repo_changes": short})
	}
}

// repoHeld is a start that left out what the repo spec asks for (s.Held):
// it says so, and asks the user to approve it with a task, unless one
// asks already or they said no to it.
func (b *Broker) repoHeld(owner *agent, s *spec.Spec, rep *progress.Reporter) {
	asks := spec.AskIDs(s.Hold.Changes)
	b.mu.Lock()
	msg := "started without what its " + specFile(s) + " asks for, which you haven't approved: " + strings.Join(s.Held, "; ")
	t := b.repoTask(owner.addr)
	switch why := spec.TooMuch(s.Hold.Changes); {
	case why != "":
		msg += ". It can't be approved: " + why
	case owner.deniedRepo.covers(asks):
		msg += ". You said no to it: Review in the app, or agentyard approve " + owner.addr + ", shows it again"
	default:
		if t != nil && !covers(t.Admin.Asks, asks) {
			b.failTask(t, "its "+specFile(s)+" changed again, so a new task asks instead")
			t = nil
		}
		if t == nil {
			t = b.askRepoLocked(owner.addr, s)
		}
		msg += ". To allow it: Review in the app, or agentyard approve " + owner.addr
	}
	b.audit(audit.Entry{Kind: "repo_spec_held", Agent: owner.addr, Detail: map[string]any{"held": s.Held}})
	b.persistLocked()
	b.mu.Unlock()
	rep.Warn(progress.StepSpec, msg, map[string]any{"held": s.Held})
	b.publish()
}

// covers reports whether each of asks is one that was shown.
func covers(shown, asks []string) bool {
	return !slices.ContainsFunc(asks, func(id string) bool { return !slices.Contains(shown, id) })
}

func (n *repoNo) covers(asks []string) bool { return n != nil && len(asks) > 0 && covers(n.Asks, asks) }

// repoTask is the open task asking to approve addr's repo spec, or nil.
// Callers hold mu.
func (b *Broker) repoTask(addr string) *Task {
	for _, t := range b.sortedTasks() {
		if t.Status == wire.TaskAwaitingApproval && t.Admin != nil && t.Admin.Method == methodApproveRepo && t.From == addr {
			return t
		}
	}
	return nil
}

// askRepoLocked makes the task asking the user to approve what s's repo
// spec asks for. Callers hold mu.
func (b *Broker) askRepoLocked(addr string, s *spec.Spec) *Task {
	raw, _ := json.Marshal(wire.AgentParams{Agent: addr})
	return b.newHeldLocked(addr, methodApproveRepo, raw, spec.AskIDs(s.Hold.Changes),
		"Approve what "+addr+"'s "+specFile(s)+" asks for? "+addr+" can write that file itself. Until you approve it, "+addr+" starts without it.\n\n"+
			spec.AskText(s.Hold.Changes, nil), "what "+addr+"'s "+specFile(s)+" asks for: "+strings.Join(s.Held, "; "))
}

// reviewOf is what a project's repo spec, as read into s, asks for beyond
// ok. Callers hold mu.
func (b *Broker) reviewOf(a *agent, hs *spec.Spec) spec.RepoReview {
	r := spec.RepoReview{Agent: a.addr, Running: !b.stoppedNow(a, b.clk.Now())}
	if hs.Hold != nil {
		r.File, r.Changes, r.TooMuch = specFile(hs), hs.Hold.Changes, spec.TooMuch(hs.Hold.Changes)
		r.Applies = hs.Hold.Layer
		r.Refused = a.deniedRepo.covers(spec.AskIDs(r.Changes))
	}
	return r
}

// repoNow is addr's agent and its spec, read now and held to what's
// approved.
func (b *Broker) repoNow(addr string) (a *agent, hs *spec.Spec, ok *repoOK, err error) {
	b.mu.Lock()
	a = b.agents[addr]
	b.mu.Unlock()
	if a == nil {
		return nil, nil, nil, fmt.Errorf("no local agent %s", addr)
	}
	if a.worker != nil || config.SubOf(addr) != "" { // its project's repo spec is what it runs on
		return a, &spec.Spec{}, nil, nil
	}
	s, err := b.cfg.Resolve(addr)
	if err != nil {
		return nil, nil, nil, err
	}
	hs, ok, err = b.holdRepo(b.mesh(), a, s)
	return a, hs, ok, err
}

// RepoReview is what addr's repo spec asks for now.
func (b *Broker) RepoReview(addr string) (spec.RepoReview, error) {
	a, hs, _, err := b.repoNow(addr)
	if err != nil {
		return spec.RepoReview{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reviewOf(a, hs), nil
}

// AnswerRepo is the user's yes or no to what they were shown of addr's repo
// spec: shown, the spec.RepoChange.ID of each. It's an answer to nothing
// else: when the file asks for more by now, nothing is recorded and the
// review says Changed.
func (b *Broker) AnswerRepo(addr string, allow bool, shown []string) (spec.RepoReview, error) {
	return b.answerRepo(addr, allow, shown, nil)
}

func (b *Broker) answerRepo(addr string, allow bool, shown []string, by *Task) (spec.RepoReview, error) {
	for {
		a, hs, ok, err := b.repoNow(addr)
		if err != nil {
			return spec.RepoReview{}, err
		}
		b.mu.Lock()
		if b.agents[addr] != a || a.okRepo != ok {
			b.mu.Unlock()
			continue // it was approved, or added again, meanwhile
		}
		r := b.reviewOf(a, hs)
		asks := spec.AskIDs(r.Changes)
		switch {
		case !covers(shown, asks):
			r.Changed = true
		case len(asks) == 0: // nothing waits
		case allow && r.TooMuch != "":
			b.mu.Unlock()
			return r, errors.New(r.TooMuch)
		default:
			b.answeredLocked(a, hs, allow, by)
		}
		b.mu.Unlock()
		if !r.Changed && len(asks) > 0 {
			b.Refresh() // what a start would run is another spec now
			b.publish()
			b.mu.Lock()
			if stale, known := a.stale(); known && stale {
				r.NewVM = a.newVM()
			}
			b.mu.Unlock()
		}
		return r, nil
	}
}

func (b *Broker) answeredLocked(a *agent, hs *spec.Spec, allow bool, by *Task) {
	t := b.repoTask(a.addr)
	if t == by {
		t = nil
	}
	if allow {
		a.okRepo, a.deniedRepo = &repoOK{Layer: hs.Hold.Yes, Dir: hs.Path}, nil
		b.audit(audit.Entry{Kind: "repo_spec_approved", Agent: a.addr, Detail: map[string]any{"approved": hs.Held}})
		b.note(a.addr, progress.OpState, progress.StepState, "you allowed what its "+specFile(hs)+" asks for: "+strings.Join(hs.Held, "; ")+". It applies from its next start or restart", map[string]any{"change": "repo_spec", "approved": hs.Held})
		if t != nil {
			t.Status, t.Summary, t.Updated = wire.TaskCompleted, "The user allowed it: it applies from your next start or restart.", b.clk.Now()
			b.taskEvent(t.From, t, progress.StepTaskReplied, progress.OK, t.ID+": you allowed it", nil, 0)
			t.closeWaiters()
			b.queueReply(t)
		}
	} else {
		a.deniedRepo = &repoNo{Asks: spec.AskIDs(hs.Hold.Changes)}
		b.audit(audit.Entry{Kind: "repo_spec_denied", Agent: a.addr, Detail: map[string]any{"denied": hs.Held}})
		if t != nil {
			b.failTask(t, deniedAdmin)
		}
	}
	b.persistLocked()
}

const deniedAdmin = "the user denied it: don't do it another way, and don't ask again unless they tell you to"

// approveRepo is an approved methodApproveRepo task: what it showed is
// approved, unless the file asks for more by now.
func (b *Broker) approveRepo(addr string, t *Task) (any, error) {
	r, err := b.answerRepo(addr, true, t.Admin.Asks, t)
	if err != nil {
		return nil, toolErr("%v", err)
	}
	if r.Changed {
		return nil, toolErr("%s's %s changed after this was asked, so nothing was approved: starting or restarting it shows what it asks for now", addr, r.File)
	}
	return wire.AdminResult{OK: true, Did: "what " + addr + "'s repo spec asks for is approved: it applies from its next start or restart (agentyard_restart)"}, nil
}

func specFile(s *spec.Spec) string {
	if s.SpecFile != "" {
		return s.SpecFile
	}
	return config.SpecFileName
}

// newHeldLocked makes a task for the user to approve: method with raw,
// from caller, run when they approve it. asks is what it shows of a repo
// spec, approved with it. Callers hold mu.
func (b *Broker) newHeldLocked(caller, method string, raw json.RawMessage, asks []string, msg, what string) *Task {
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
		Admin: &AdminRequest{Method: method, Params: raw, Asks: asks},
	}
	b.tasks[t.ID] = t
	b.traces[trace]++
	b.audit(audit.Entry{Kind: "task_created", Agent: caller, Task: t.ID, Trace: trace, Detail: map[string]any{
		"to": UserSender, "via": "agentyard", "method": method, "bytes": len(msg),
	}})
	b.taskEvent(caller, t, progress.StepTaskApproval, progress.Info, fmt.Sprintf("%s: %s asks you to approve: %s (agentyard approve %s, or agentyard deny %s)", t.ID, caller, what, t.ID, t.ID), map[string]any{"reason": "orchestrator"}, 0)
	return t
}

// addAsks is what the repo spec asks for in the folder an orchestrator's
// agentyard_add_agent names, on this machine (none: nothing, or it's on
// another, where nothing of it is approved).
func (b *Broker) addAsks(p wire.AddAgentParams) []spec.RepoChange {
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
	set := func(v string) config.Opt[string] { return config.Opt[string]{V: v, Set: v != ""} }
	entry := &config.Layer{Harness: set(p.Harness), Model: set(p.Model), Isolation: set(p.Isolation)}
	iso := p.Isolation
	if iso == "" {
		iso = b.mesh().Defaults.Isolation.V
	}
	return spec.HoldFolder(b.mesh(), &rs.Layer, entry, b.unisolated(&spec.Spec{Isolation: iso})).Changes
}

// preApprove is what the user approved of a repo spec with an
// orchestrator's agentyard_add_agent, for the agent it made: now if it's
// in the mesh, or once it is.
func (b *Broker) preApprove(addr string, asks []string) {
	if len(asks) == 0 {
		return
	}
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.preOK[addr] = asks
	}
	fresh := a != nil && a.spawned == nil // nothing ran on what it found
	b.mu.Unlock()
	if fresh {
		_, _ = b.AnswerRepo(addr, true, asks) // a changed file is asked about at its start
	}
}
