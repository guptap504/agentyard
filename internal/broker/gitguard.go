package broker

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/gitguard"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

// The .git watch (PLAN.md §11 decision 8, spikes/11-git-ro). An agent
// writes its project's .git, so it can plant a config key or hook that
// runs a command the next time the user runs git in that folder on the
// Mac. agentyard's own git turns those off (checkpoint/safe.go); for the
// user's, the broker keeps an accepted snapshot of each project's
// command-running config and hooks (package gitguard), taken when the
// agent first starts, and compares it at every turn end, task end and
// stop, and every Options.GitPoll while the agent runs. A difference is a
// warning (a progress event, an audit entry, a status line) until the user
// runs agentyard git accept. It never holds up a task: agents may add hooks
// because they were asked to.

const keyGitGuard = "broker/gitguard/"

// gitRecord is one project's watch, as persisted.
type gitRecord struct {
	Baseline   *gitguard.State `json:"baseline"`
	Accepted   bool            `json:"accepted,omitempty"`   // a person accepted it (else: taken at the agent's first start)
	AcceptedAt time.Time       `json:"accepted_at,omitzero"` // when
	Pending    *gitguard.State `json:"pending,omitempty"`    // the differing snapshot last warned about
	Since      time.Time       `json:"since,omitzero"`       // when the difference was first seen
}

// gitGuard is the watch's state. recs, changes and reviewed are guarded
// by Broker.mu; last and queued by mu.
type gitGuard struct {
	check    sync.Mutex // one snapshot at a time (they run without Broker.mu)
	cache    *gitguard.Cache
	recs     map[string]*gitRecord
	changes  map[string][]gitguard.Change // Diff(Baseline, Pending), full values
	reviewed map[string]string            // the fingerprint agentyard git review last showed

	mu     sync.Mutex
	last   map[string]registry.Live // the live state last seen, for turn and task ends
	queued map[string]bool
}

// startGitGuard loads the accepted snapshots, takes one for every project
// that has none, compares the rest (the agent may have run while the
// daemon was down), and starts the poll.
func (b *Broker) startGitGuard() {
	if b.cfg.Options.GitPoll < 0 {
		return
	}
	gg := &gitGuard{
		cache: gitguard.NewCache(),
		recs:  map[string]*gitRecord{}, changes: map[string][]gitguard.Change{}, reviewed: map[string]string{},
		last: map[string]registry.Live{}, queued: map[string]bool{},
	}
	if b.cfg.Store != nil {
		rows, err := b.cfg.Store.Load(keyGitGuard)
		if err == nil {
			for k, v := range rows {
				var r gitRecord
				if json.Unmarshal(v, &r) == nil && r.Baseline != nil {
					addr := strings.TrimPrefix(k, keyGitGuard)
					gg.recs[addr] = &r
					if r.Pending != nil {
						gg.changes[addr] = gitguard.Diff(r.Baseline, r.Pending)
					}
				}
			}
		}
	}
	b.mu.Lock()
	b.gg = gg
	agents := b.agentList()
	for addr, l := range b.live {
		gg.last[addr] = l
	}
	b.mu.Unlock()
	for _, a := range agents {
		b.gitCheck(a.addr, "daemon start")
	}
	b.Subscribe(b.gitLive)
	b.clk.AfterFunc(b.cfg.Options.GitPoll, b.gitPoll)
}

// gitFolder is the project folder the agent mounts at /workspace, or ""
// for agents with none (orchestrators, workers on their own clone,
// projects on other hosts). Callers hold mu.
func gitFolder(a *agent) string {
	if a == nil || a.spec == nil || a.removed || a.spec.Kind != spec.KindProject || !a.spec.Local() {
		return ""
	}
	return a.spec.Path
}

// gitLive is the watch's subscriber: a turn or task ends, or the agent
// stops, so its .git is compared now; an agent starting with no accepted
// snapshot gets one. Runs without mu.
func (b *Broker) gitLive(addr string, l registry.Live) {
	gg := b.gg
	gg.mu.Lock()
	old, seen := gg.last[addr]
	gg.last[addr] = l
	gg.mu.Unlock()
	if !seen {
		return
	}
	why := ""
	switch {
	case old.Task != nil && l.Task == nil:
		why = "task end"
	case old.State == state.Working && l.State == state.Idle:
		why = "turn end"
	case old.State != state.Stopped && l.State == state.Stopped:
		why = "stopped"
	case old.State == state.Stopped && l.State != state.Stopped:
		b.mu.Lock()
		missing := gg.recs[addr] == nil
		b.mu.Unlock()
		if missing {
			why = "agent start"
		}
	}
	if why != "" {
		b.gitSoon(addr, why)
	}
}

// gitSoon runs a check for addr outside the caller (one queued at a time).
func (b *Broker) gitSoon(addr, why string) {
	gg := b.gg
	gg.mu.Lock()
	if gg.queued[addr] {
		gg.mu.Unlock()
		return
	}
	gg.queued[addr] = true
	gg.mu.Unlock()
	b.clk.AfterFunc(0, func() {
		gg.mu.Lock()
		delete(gg.queued, addr)
		gg.mu.Unlock()
		b.gitCheck(addr, why)
	})
}

// gitPoll checks every running project, and every one with a warning up
// (so an undo clears it), then comes back in Options.GitPoll.
func (b *Broker) gitPoll() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	var due []string
	for _, a := range b.agentList() {
		if gitFolder(a) == "" {
			continue
		}
		running := b.live[a.addr].State != state.Stopped && b.live[a.addr].State != ""
		if running || b.gg.recs[a.addr] == nil || b.gg.recs[a.addr].Pending != nil {
			due = append(due, a.addr)
		}
	}
	b.mu.Unlock()
	for _, addr := range due {
		b.gitCheck(addr, "poll")
	}
	b.clk.AfterFunc(b.cfg.Options.GitPoll, b.gitPoll)
}

// gitCheck snapshots addr's .git and compares it with the accepted one.
func (b *Broker) gitCheck(addr, why string) {
	_, _, _ = b.gitCheckNow(addr, why)
}

var errNoGitWatch = errors.New("the .git watch is off in this daemon")

// gitCheckNow is gitCheck, returning the snapshot, the diff from the
// accepted one and the folder. The first snapshot of a project becomes
// its accepted one. A new difference is reported once (event, audit);
// going back to the accepted state clears it.
func (b *Broker) gitCheckNow(addr, why string) (*gitguard.State, []gitguard.Change, error) {
	gg := b.gg
	if gg == nil {
		return nil, nil, errNoGitWatch
	}
	gg.check.Lock()
	defer gg.check.Unlock()
	b.mu.Lock()
	a := b.agents[addr]
	dir, closed := gitFolder(a), b.closed
	b.mu.Unlock()
	if a == nil {
		return nil, nil, fmt.Errorf("no agent %q on this host", addr)
	}
	if dir == "" {
		return nil, nil, fmt.Errorf("%s has no project folder on this host: only a project's .git is watched", addr)
	}
	if closed {
		return nil, nil, errors.New("the daemon is stopping")
	}
	snap, err := gitguard.SnapshotWith(b.ctx, dir, gitguard.Options{Now: b.clk.Now(), Cache: gg.cache})
	if err != nil {
		return nil, nil, fmt.Errorf("%s: reading %s/.git: %w", addr, dir, err)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	rec := gg.recs[addr]
	if rec == nil {
		gg.recs[addr] = &gitRecord{Baseline: snap}
		b.putGit(addr)
		return snap, nil, nil
	}
	changes := gitguard.Diff(rec.Baseline, snap)
	now := b.clk.Now()
	if len(changes) == 0 {
		if rec.Pending != nil {
			old := gg.changes[addr]
			rec.Pending, rec.Since = nil, time.Time{}
			delete(gg.changes, addr)
			b.putGit(addr)
			b.audit(audit.Entry{Kind: "git_config_restored", Agent: addr, Detail: map[string]any{"path": dir, "why": why, "changes": gitguard.Names(old)}})
			b.gitEvent(addr, progress.OK, addr+"'s .git is back to the accepted state", map[string]any{"path": dir, "changes": gitguard.Names(old), "why": why})
		}
		return snap, nil, nil
	}
	fp := snap.Fingerprint()
	if rec.Pending != nil && rec.Pending.Fingerprint() == fp {
		return snap, changes, nil // already reported
	}
	if rec.Pending == nil {
		rec.Since = now
	}
	rec.Pending = snap
	gg.changes[addr] = changes
	b.putGit(addr)
	summary := gitguard.Summary(changes, 3)
	b.audit(audit.Entry{Kind: "git_config_changed", Agent: addr, Detail: map[string]any{
		"path": dir, "why": why, "summary": summary, "fingerprint": fp, "changes": gitguard.Cut(changes),
	}})
	home, _ := os.UserHomeDir()
	b.gitEvent(addr, progress.Warn, gitguard.WarningText(addr, dir, summary, home), map[string]any{
		"path": dir, "why": why, "summary": summary, "changes": gitguard.Names(changes), "fingerprint": fp,
		progress.DetailHint: "agentyard git review " + addr,
	})
	return snap, changes, nil
}

// gitEvent is a git.guard progress event. Callers hold mu.
func (b *Broker) gitEvent(addr string, st progress.Status, msg string, detail map[string]any) {
	b.sink().Emit(progress.Event{Time: b.clk.Now(), Agent: addr, Op: progress.OpGit, Step: progress.StepGitGuard, Status: st, Msg: msg, Detail: detail})
}

// putGit persists addr's record. Callers hold mu.
func (b *Broker) putGit(addr string) {
	if b.cfg.Store == nil {
		return
	}
	if raw, err := json.Marshal(b.gg.recs[addr]); err == nil {
		b.cfg.Store.Put(keyGitGuard+addr, raw)
	}
}

// GitWarnings is every project whose .git differs from what was accepted,
// for agentyard status: changes named, values cut.
func (b *Broker) GitWarnings() []gitguard.Warning {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []gitguard.Warning{}
	if b.gg == nil {
		return out
	}
	for addr, rec := range b.gg.recs {
		if rec.Pending == nil {
			continue
		}
		cs := b.gg.changes[addr]
		out = append(out, gitguard.Warning{
			Agent: addr, Path: rec.Pending.Dir, Since: rec.Since, Summary: gitguard.Summary(cs, 3),
			Changes: gitguard.Cut(cs), Fingerprint: rec.Pending.Fingerprint(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Agent < out[j].Agent })
	return out
}

// GitReview is agentyard git review: a fresh snapshot of the project's .git
// and every change from the accepted one, values in full. What it shows is
// what agentyard git accept will take.
func (b *Broker) GitReview(addr string) (gitguard.Review, error) {
	snap, changes, err := b.gitCheckNow(addr, "review")
	if err != nil {
		return gitguard.Review{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(changes) > 0 {
		b.gg.reviewed[addr] = snap.Fingerprint()
	} else {
		delete(b.gg.reviewed, addr)
	}
	return b.review(addr, snap, changes), nil
}

// GitAccept is agentyard git accept: the project's current .git becomes
// the accepted one, but only if it's exactly what agentyard git review last
// showed (an agent may have changed it since).
func (b *Broker) GitAccept(addr string) (gitguard.Review, error) {
	snap, changes, err := b.gitCheckNow(addr, "accept")
	if err != nil {
		return gitguard.Review{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	gg := b.gg
	rev := b.review(addr, snap, changes)
	if len(changes) == 0 {
		delete(gg.reviewed, addr)
		return rev, nil // nothing to accept
	}
	fp := snap.Fingerprint()
	switch shown := gg.reviewed[addr]; {
	case shown == "":
		return gitguard.Review{}, fmt.Errorf("run agentyard git review %s first: accept takes exactly what review showed you", addr)
	case shown != fp:
		delete(gg.reviewed, addr)
		return gitguard.Review{}, fmt.Errorf("%s's .git changed since agentyard git review showed it: look again (agentyard git review %s)", addr, addr)
	}
	rec := gg.recs[addr]
	now := b.clk.Now()
	rec.Baseline, rec.Accepted, rec.AcceptedAt, rec.Pending, rec.Since = snap, true, now, nil, time.Time{}
	delete(gg.changes, addr)
	delete(gg.reviewed, addr)
	b.putGit(addr)
	b.audit(audit.Entry{Kind: "git_config_accepted", Agent: addr, Detail: map[string]any{
		"path": snap.Dir, "fingerprint": fp, "summary": gitguard.Summary(changes, 3), "changes": gitguard.Cut(changes),
	}})
	b.gitEvent(addr, progress.OK, fmt.Sprintf("accepted %s's .git as it is now (%s)", addr, gitguard.Summary(changes, 3)), map[string]any{
		"path": snap.Dir, "changes": gitguard.Names(changes), "fingerprint": fp,
	})
	return rev, nil
}

// review builds a Review. Callers hold mu.
func (b *Broker) review(addr string, snap *gitguard.State, changes []gitguard.Change) gitguard.Review {
	rec := b.gg.recs[addr]
	r := gitguard.Review{
		Agent: addr, Path: snap.Dir, Taken: snap.Taken, Fingerprint: snap.Fingerprint(), Count: snap.Count(),
		Changes: changes, Previews: gitguard.Previews(snap, changes), Notes: snap.Notes,
	}
	if r.Changes == nil {
		r.Changes = []gitguard.Change{}
	}
	if rec != nil {
		r.Baseline, r.Accepted = rec.Baseline.Taken, rec.Accepted
		if rec.Accepted {
			r.Baseline = rec.AcceptedAt
		}
	}
	return r
}
