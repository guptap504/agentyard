package broker

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/checkpoint"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// The combined check (PLAN.md §3). An agent that asks others for changes
// gets each one's word that its part is done; whether the parts work together
// is for agentyard to find out. Once everything an agent asked for is done
// and it's at rest itself, agentyard runs the check: command of each project
// that changed, and of its own, where that project's agent runs. What fails
// goes back to the agent as a task; the result shows on the tasks.
//
// All of it is kept on the tasks, so it goes on after a restart: checkBy
// says for whom a finished task is still to be checked.

// CheckSender is who a task that tells of a failed check comes from.
const CheckSender = wire.CheckSender

const (
	checkTab    = "check"          // the label of the tab a check runs in
	checkRounds = 3                // how often one request's checks run before it's left to the user
	checkLimit  = 30 * time.Minute // for one project's
	checkPoll   = 2 * time.Second
	checkRest   = 3 * time.Second // how long an agent has done nothing by then
	// checkWaiting is that for one that waits for its own background work: a
	// dev server never ends, a build does.
	checkWaiting = 2 * time.Minute
	checkFarFor  = 10 * time.Minute // how long a machine out of reach is asked again
	checkLines   = 40               // of its output, and at most
	checkBytes   = 4 << 10
)

// tabCheck is one project's check: command running in a tab of its agent.
type tabCheck struct {
	addr, command, block string
	started, ended       time.Time
	changed              time.Time // its agent's last change of state before
	checkResult
}

// checkResult is how one project's check ended.
type checkResult struct {
	project string
	command string
	state   string // checkPassed, checkFailed, or checkNotRun
	why     string // "exit 1", or why it didn't run
	lines   []string
	unknown bool // it may have no check at all: that machine didn't say
}

const (
	checkRunning = wire.CheckRunning
	checkPassed  = wire.CheckPassed
	checkFailed  = wire.CheckFailed
	checkNotRun  = wire.CheckNotRun
)

// checkRun is one agent's checks under way.
type checkRun struct {
	id       string
	by       string
	tasks    []*Task // what it asked for, all done
	planned  bool
	changed  bool             // something did
	todo     []string         // the projects to check now
	rest     []string         // and, if anything changed, these: checked before the last fix, and its own
	asked    map[string]*Task // tasks whose machine says if they changed anything, by project
	cur      *tabCheck
	farSince time.Time // asked in vain since
	results  []checkResult
	stepping bool
	next     time.Time
}

// FarCheck asks another machine for a project's check: that of the task it did
// for this one (its id there), if that changed anything, or of an agent. Run
// names the asking, so the same one again says how it goes.
type FarCheck struct {
	Run   string `json:"run"`
	Task  string `json:"task,omitempty"`
	Agent string `json:"agent,omitempty"`
}

// FarChecked is its answer: State is one of wire.Check…, "busy" while the
// agent works, or "" if there's nothing to check. Changed says whether the
// task changed anything.
type FarChecked struct {
	State   string   `json:"state"`
	Changed bool     `json:"changed,omitempty"`
	Command string   `json:"command,omitempty"`
	Why     string   `json:"why,omitempty"`
	Lines   []string `json:"lines,omitempty"`
}

const checkBusy = "busy"

// ErrNoFarCheck: that machine can't be asked for a check at all.
var ErrNoFarCheck = errors.New("it can't be asked to run a check")

// checkLater notes a task that just completed, to be checked with whatever
// else its sender asked for. What its target asked of others on the way is
// part of it. Callers hold mu.
func (b *Broker) checkLater(t *Task) {
	by := t.From
	if by == CheckSender {
		by = t.To
	}
	if b.agents[by] == nil {
		return // from the user, or from another machine, which asks for it
	}
	if hostOf(t.To) == "" && !b.anyCheck() {
		return
	}
	t.checkBy = by
	if by == t.To {
		return
	}
	for _, o := range b.tasks {
		if o.checkBy == t.To && b.checks[t.To] == nil {
			o.checkBy = by
		}
	}
}

func (b *Broker) anyCheck() bool {
	for _, a := range b.agents {
		if b.checkOf(a) != "" {
			return true
		}
	}
	return false
}

// checkOf is the agent's check: command, or "" for none. A worker has its own
// clone for one task, and an ephemeral project no agent to run it in.
func (b *Broker) checkOf(a *agent) string {
	if a == nil || a.removed || a.worker != nil || b.dispatches(a) {
		return ""
	}
	if p := a.policy(); p != nil {
		return strings.TrimSpace(p.Check)
	}
	return ""
}

// atRest reports whether nothing changes the agent's project now, as far as
// anyone can tell. Callers hold mu.
func (a *agent) atRest(now time.Time) bool {
	if a.spawning || a.relaunch || len(a.queue) > 0 || a.inflight != nil || a.current != "" {
		return false
	}
	if a.block.ID == "" {
		return true
	}
	still := now.Sub(a.m.Changed())
	return a.m.StableIdle(now) && still >= checkRest || a.m.Free(now) && still >= checkWaiting
}

// checking reports whether the agent has to stay up for a check. Callers
// hold mu.
func (b *Broker) checking(a *agent) bool {
	if a.check != nil {
		return true
	}
	for _, r := range b.checks {
		if r.by == a.addr || slices.Contains(r.todo, a.addr) || slices.Contains(r.rest, a.addr) {
			return true
		}
	}
	return false
}

// checkTick starts the checks that are due and moves those under way on.
// Called from tick without the lock.
func (b *Broker) checkTick() {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clk.Now()
	for _, by := range slices.Sorted(maps.Keys(b.checks)) {
		if r := b.checks[by]; !r.stepping && !now.Before(r.next) {
			r.stepping, r.next = true, now.Add(checkPoll)
			b.clk.AfterFunc(0, func() { b.checkStep(r) })
		}
	}
	maps.DeleteFunc(b.farChecks, func(_ string, c *tabCheck) bool {
		if c.ended.IsZero() && now.Sub(c.started) > checkLimit+checkFarFor { // whoever asked never came back for it
			b.endCheck(c)
			b.clk.AfterFunc(0, func() { b.closeCheckTabs(c.addr) })
		}
		return !c.ended.IsZero() && now.Sub(c.ended) > checkFarFor
	})
	if now.Before(b.checkAt) {
		return
	}
	b.checkAt = now.Add(time.Second)
	due, open := map[string][]*Task{}, map[string]bool{}
	for _, t := range b.tasks {
		if t.checkBy != "" {
			due[t.checkBy] = append(due[t.checkBy], t)
		}
		if t.open() {
			open[t.From] = true
		}
	}
	for _, by := range slices.Sorted(maps.Keys(due)) {
		a, ts := b.agents[by], due[by]
		if a == nil || a.removed || a.worker != nil {
			for _, t := range ts {
				if a == nil || a.removed || a.current == "" { // a worker's go to who asked it, with its reply
					t.checkBy = ""
				}
			}
			continue
		}
		held := b.pausedAll || slices.ContainsFunc(ts, func(t *Task) bool { return b.pausedTrace(t.Trace) })
		if held || b.checks[by] != nil || open[by] || !a.atRest(now) {
			continue
		}
		if slices.ContainsFunc(ts, func(t *Task) bool { o := b.agents[t.To]; return b.checkOf(o) != "" && !o.atRest(now) }) {
			continue
		}
		slices.SortFunc(ts, func(x, y *Task) int { return x.Created.Compare(y.Created) })
		b.nCheck++
		b.checks[by] = &checkRun{id: fmt.Sprintf("%d-%d", now.UnixNano(), b.nCheck), by: by, tasks: ts, asked: map[string]*Task{}}
	}
}

// checkStep moves one agent's checks on. Called without the lock.
func (b *Broker) checkStep(r *checkRun) {
	if !r.planned {
		b.planChecks(r)
	} else if len(r.todo) > 0 {
		b.checkNext(r)
	}
	b.mu.Lock()
	r.stepping = false
	if b.closed || b.checks[r.by] != r {
		b.mu.Unlock()
		return
	}
	if len(r.todo) == 0 && r.changed {
		r.todo, r.rest = slices.DeleteFunc(r.rest, func(p string) bool {
			return slices.ContainsFunc(r.results, func(x checkResult) bool { return x.project == p })
		}), nil
	}
	var fix *Task
	dirs := map[string]string{} // of the projects it ran in here, but the asker's, which has its own checkpoint
	if len(r.todo) == 0 {
		delete(b.checks, r.by)
		if fix = b.endChecks(r); fix != nil {
			dirs = b.dirsOf(fix)
		}
	}
	b.persistLocked()
	b.mu.Unlock()
	for _, dir := range dirs { // to see whether anything changes after it's told
		_, _ = b.cfg.Checkpoints.Checkpoint(b.ctx, dir, fix.ID)
	}
	b.publish()
}

// dirsOf are the folders of the projects a failed check ran in, but its
// agent's own. Callers hold mu.
func (b *Broker) dirsOf(fix *Task) map[string]string {
	out := map[string]string{}
	for _, p := range fix.checked {
		if a := b.agents[p]; a != nil && a.spec != nil && a.spec.Path != "" && p != fix.To {
			out[p] = a.spec.Path
		}
	}
	return out
}

// planChecks works out which projects to check: those the tasks changed, then
// those that were checked before the last fix and the asker's own.
func (b *Broker) planChecks(r *checkRun) {
	type look struct {
		dir, base string
		others    map[string]string
		changed   bool
	}
	looks := make([]look, len(r.tasks))
	b.mu.Lock()
	for i, t := range r.tasks {
		looks[i].base = t.Checkpoint
		if a := b.agents[t.To]; a != nil && a.worker == nil && a.spec != nil {
			looks[i].dir = a.spec.Path
		}
		looks[i].others = b.dirsOf(t)
	}
	b.mu.Unlock()
	for i, t := range r.tasks {
		if hostOf(t.To) == "" {
			looks[i].changed = b.taskChanged(t, looks[i].dir, looks[i].base)
		}
		for _, dir := range looks[i].others { // an agent without a sandbox may fix a peer's itself
			if changed, err := b.cfg.Checkpoints.Changed(b.ctx, dir, checkpoint.Ref(t.ID)); err == nil && changed {
				looks[i].changed = true
			}
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	r.planned = true
	add := func(to *[]string, p string) {
		if !slices.Contains(*to, p) && (hostOf(p) != "" || b.checkOf(b.agents[p]) != "") {
			*to = append(*to, p)
		}
	}
	for i, t := range r.tasks {
		for _, p := range t.checked {
			add(&r.rest, p)
		}
		if hostOf(t.To) != "" && t.RemoteID != "" {
			r.asked[t.To] = t
			add(&r.todo, t.To)
		}
		if looks[i].changed {
			b.partChanged(r, t)
			if t.To != r.by {
				add(&r.todo, t.To)
			}
		}
	}
	r.rest = slices.DeleteFunc(r.rest, func(p string) bool { return p == r.by })
	add(&r.rest, r.by) // last: it's what uses the others
}

// partChanged notes that t changed its project. Callers hold mu.
func (b *Broker) partChanged(r *checkRun, t *Task) {
	r.changed = true
	if t.From != CheckSender {
		t.check, t.checkNote = checkRunning, ""
	}
}

// taskChanged reports whether the project's files differ from before the
// task. Where git can't say, the agent's reply does.
func (b *Broker) taskChanged(t *Task, dir, base string) bool {
	if dir != "" && base != "" {
		if changed, err := b.cfg.Checkpoints.Changed(b.ctx, dir, base); err == nil {
			return changed
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return t.Artifact != nil && (t.Artifact.Commit != "" || t.Artifact.Branch != "" || len(t.Artifact.Files) > 0)
}

// checkNext starts or follows the check of the first project still to do.
func (b *Broker) checkNext(r *checkRun) {
	p := r.todo[0]
	var res *checkResult
	if host := hostOf(p); host != "" {
		res = b.checkFar(r, p, host)
	} else if r.cur == nil {
		r.cur, res = b.startCheck(p)
	} else if again := b.followCheck(r.cur); again {
		r.cur = nil // its agent went to work meanwhile: once more after that
	} else if !r.cur.ended.IsZero() {
		res, r.cur = &r.cur.checkResult, nil
	}
	if res == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	r.todo = r.todo[1:]
	delete(r.asked, p)
	if res.state != "" {
		r.results = append(r.results, *res)
	}
}

// checkFar asks host for the check of p, one of its agents: nil while it's
// under way.
func (b *Broker) checkFar(r *checkRun, p, host string) *checkResult {
	ask, t := FarCheck{Run: r.id, Agent: strings.TrimSuffix(p, "@"+host)}, r.asked[p]
	if t != nil {
		ask.Task, ask.Agent = t.RemoteID, ""
	}
	got, err := FarChecked{}, ErrNoFarCheck
	if b.cfg.CheckFar != nil {
		got, err = b.cfg.CheckFar(b.ctx, host, ask)
	}
	if now := b.clk.Now(); err != nil && !errors.Is(err, ErrNoFarCheck) {
		if r.farSince.IsZero() {
			r.farSince = now
		}
		if now.Sub(r.farSince) < checkFarFor {
			return nil
		}
	}
	r.farSince = time.Time{}
	if err != nil {
		got = FarChecked{State: checkNotRun, Why: err.Error(), Changed: t != nil && b.taskChanged(t, "", "")}
	}
	if t != nil && got.Changed {
		b.mu.Lock()
		b.partChanged(r, t)
		b.mu.Unlock()
	}
	if got.State == checkBusy || got.State == checkRunning {
		return nil
	}
	return &checkResult{project: p, command: got.Command, state: got.State, why: got.Why, lines: got.Lines, unknown: err != nil}
}

// CheckForHost is a check another machine asks for (FarCheck).
func (b *Broker) CheckForHost(host string, ask FarCheck) (FarChecked, error) {
	b.mu.Lock()
	id := host + " " + ask.Run + " " + ask.Task + " " + ask.Agent
	c := b.farChecks[id]
	if c == nil {
		addr, base := ask.Agent, ""
		var t *Task
		if ask.Task != "" {
			if t = b.tasks[ask.Task]; t == nil || t.RemoteHost != host {
				b.mu.Unlock()
				return FarChecked{}, nil // forgotten: nobody can say what it changed
			}
			addr, base = t.To, t.Checkpoint
		}
		a := b.agents[addr]
		if a == nil {
			b.mu.Unlock()
			return FarChecked{}, nil
		}
		dir, rest, has := a.spec.Path, a.atRest(b.clk.Now()) && a.check == nil, b.checkOf(a) != ""
		if a.worker != nil {
			dir = "" // its clone may be gone: its reply says
		}
		b.mu.Unlock()
		if !rest && has {
			return FarChecked{State: checkBusy}, nil
		}
		changed := t != nil && b.taskChanged(t, dir, base)
		if !has || t != nil && !changed {
			return FarChecked{Changed: changed}, nil
		}
		started, res := b.startCheck(addr)
		switch {
		case res != nil:
			return FarChecked{State: res.state, Changed: changed, Command: res.command, Why: res.why}, nil
		case started == nil:
			return FarChecked{State: checkBusy}, nil
		}
		b.mu.Lock()
		b.farChecks[id] = started
		b.mu.Unlock()
		return FarChecked{State: checkRunning, Changed: changed, Command: started.command}, nil
	}
	b.mu.Unlock()
	if c.ended.IsZero() && b.followCheck(c) {
		b.mu.Lock()
		delete(b.farChecks, id)
		b.mu.Unlock()
		return FarChecked{State: checkBusy}, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.ended.IsZero() {
		return FarChecked{State: checkRunning, Command: c.command}, nil
	}
	return FarChecked{State: c.state, Command: c.command, Why: c.why, Lines: c.lines}, nil
}

// checkArgv is how a tab runs the check: as it is if it's only words, else in
// a shell.
func checkArgv(line string, windows bool) []string {
	if windows {
		return []string{"cmd.exe", "/d", "/s", "/c", line}
	}
	words := strings.Fields(line)
	const plain = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@+=:,./-"
	for i, w := range words {
		if strings.Trim(w, plain) != "" || w[0] == '=' || i == 0 && strings.Contains(w, "=") {
			return []string{"/bin/sh", "-c", line}
		}
	}
	return words
}

// startCheck runs addr's check in a tab of its session. Without either result
// it can't yet: another one is running there, or its agent works.
func (b *Broker) startCheck(addr string) (*tabCheck, *checkResult) {
	b.mu.Lock()
	a := b.agents[addr]
	command := b.checkOf(a)
	if command == "" { // taken out meanwhile
		b.mu.Unlock()
		return nil, &checkResult{}
	}
	not := func(why string) (*tabCheck, *checkResult) {
		return nil, &checkResult{project: addr, command: command, state: checkNotRun, why: why}
	}
	now := b.clk.Now()
	switch {
	case a.check != nil || !a.atRest(now):
		b.mu.Unlock()
		return nil, nil
	case a.block.ID == "":
		b.mu.Unlock()
		return not("it isn't running")
	}
	c := &tabCheck{addr: addr, command: command, started: now, changed: a.m.Changed(), checkResult: checkResult{project: addr, command: command}}
	a.check = c
	windows := runtime.GOOS == "windows" && b.unisolated(a.spec)
	b.mu.Unlock()

	b.closeCheckTabs(addr)
	o, err := b.OpenWindow(addr, WindowSpec{Label: checkTab, Command: checkArgv(command, windows), By: CheckSender})
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		a.check = nil
		return not(err.Error())
	}
	c.block = o.Block.ID
	b.note(addr, progress.OpTabs, progress.StepCheck, "running "+command+", to check what "+addr+"'s part does with the others", map[string]any{"command": command})
	return c, nil
}

// closeCheckTabs closes the tabs earlier checks ran in.
func (b *Broker) closeCheckTabs(addr string) {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return
	}
	rex, sid := b.rexOf(a), a.block.SessionID
	var old []string
	for blk, by := range a.opened {
		if by == CheckSender {
			old = append(old, blk)
		}
	}
	b.mu.Unlock()
	for _, blk := range old {
		_ = rex.CloseBlock(b.ctx, sid, blk)
	}
	b.mu.Lock()
	for _, blk := range old {
		delete(a.tabs, blk)
		delete(a.opened, blk)
		delete(a.tabCmd, blk)
	}
	b.mu.Unlock()
}

// endCheck lets go of c's agent. Callers hold mu.
func (b *Broker) endCheck(c *tabCheck) {
	c.ended = b.clk.Now()
	if a := b.agents[c.addr]; a != nil && a.check == c {
		a.check = nil
	}
}

// followCheck looks at a running check: c.ended is set once it's over. again
// says it failed while its agent was at work on the same files, which says
// nothing.
func (b *Broker) followCheck(c *tabCheck) (again bool) {
	b.mu.Lock()
	a := b.agents[c.addr]
	var rex driver.Rex
	sid := ""
	if a != nil {
		rex, sid = b.rexOf(a), a.block.SessionID
	}
	b.mu.Unlock()
	end := func(state, why string, lines []string) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if now := b.clk.Now(); state == checkFailed && (!a.atRest(now) || !a.m.Changed().Equal(c.changed)) {
			again = true
		}
		c.state, c.why, c.lines = state, why, lines
		b.endCheck(c)
	}
	if a == nil || sid == "" {
		end(checkNotRun, "it was stopped meanwhile", nil)
		return false
	}
	p, err := rex.Process(b.ctx, sid, c.block)
	late := b.clk.Now().Sub(c.started) > checkLimit
	switch {
	case errors.Is(err, driver.ErrNoBlock):
		end(checkNotRun, "its tab was closed", nil)
	case (err != nil || !p.Exited) && !late:
	case err != nil:
		end(checkNotRun, err.Error(), nil)
	case !p.Exited:
		lines := b.checkOutput(rex, sid, c.block)
		b.closeCheckTabs(c.addr)
		end(checkFailed, "it still ran after "+waitText(checkLimit), lines)
	case p.Code == 0:
		b.closeCheckTabs(c.addr)
		end(checkPassed, "", nil)
	default:
		end(checkFailed, fmt.Sprintf("exit %d", p.Code), b.checkOutput(rex, sid, c.block))
	}
	return again
}

// checkOutput is the end of what a check printed.
func (b *Broker) checkOutput(rex driver.Rex, sid, block string) []string {
	lines, _, err := rex.Text(b.ctx, sid, block, checkLines*2)
	if err != nil {
		return nil
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	lines = lines[max(0, len(lines)-checkLines):]
	n := 0
	for i := len(lines) - 1; i >= 0; i-- {
		lines[i] = strings.TrimRight(clean(lines[i]), " ")
		if n += len(lines[i]) + 1; n > checkBytes {
			return slices.Clone(lines[i+1:])
		}
	}
	return slices.Clone(lines)
}

// said is one line on how a project's check went.
func (r checkResult) said() string {
	switch r.state {
	case checkPassed:
		return fmt.Sprintf("%s: %s passed", r.project, r.command)
	case checkFailed:
		return fmt.Sprintf("%s: %s failed (%s)", r.project, r.command, r.why)
	}
	return fmt.Sprintf("%s: %s didn't run: %s", r.project, cmp.Or(r.command, "its check"), r.why)
}

// endChecks says how an agent's checks went: on its tasks, and to the agent
// if something failed and there's a point in telling it again: the task that
// does. Callers hold mu.
func (b *Broker) endChecks(r *checkRun) *Task {
	round, fix := 0, (*Task)(nil)
	about := map[string]bool{} // the tasks it's about
	for _, t := range r.tasks {
		t.checkBy = ""
		if t.From == CheckSender {
			round, fix = max(round, t.round), t
			for _, id := range append(t.checkOf, t.ID) {
				about[id] = true
			}
		} else if t.check != "" {
			about[t.ID] = true
		}
	}
	count := map[string]int{}
	var said, ran []string
	for _, x := range r.results {
		said = append(said, x.said())
		if !x.unknown {
			count[x.state]++
		}
		if x.state != checkNotRun {
			ran = append(ran, x.project)
		}
	}
	verdict, note := "", strings.Join(said, "\n")
	switch {
	case count[checkFailed] > 0 && round+1 < checkRounds:
		verdict = wire.CheckFixing
	case count[checkFailed] > 0:
		verdict = checkFailed
	case count[checkPassed] > 0:
		verdict = checkPassed
	case count[checkNotRun] > 0:
		verdict = checkNotRun
	case fix != nil && !r.changed:
		verdict, note = checkFailed, fix.checkNote+"\nNothing was changed after that."
	}
	if verdict == "" {
		note = ""
	}
	for id := range about {
		if t := b.tasks[id]; t != nil {
			t.check, t.checkNote = verdict, note
		}
	}
	if verdict == "" {
		return nil
	}
	status := progress.Fail
	switch verdict {
	case checkPassed:
		status = progress.OK
	case checkNotRun:
		status = progress.Info
	}
	b.sink().Emit(progress.Event{Time: b.clk.Now(), Agent: r.by, Op: progress.OpTask, Step: progress.StepCheck, Status: status,
		Msg: "checked together: " + strings.ReplaceAll(note, "\n", "; "), Detail: map[string]any{"result": verdict, "round": round + 1}})
	b.audit(audit.Entry{Kind: "checked", Agent: r.by, Detail: map[string]any{"result": verdict, "round": round + 1, "projects": ran}})
	a := b.agents[r.by]
	if verdict != wire.CheckFixing || a == nil || a.removed {
		return nil
	}
	var w strings.Builder
	w.WriteString("Every part you asked for is done, but together they don't pass the user's checks.\n")
	for _, x := range r.results {
		w.WriteString("\n" + x.said() + "\n")
		if x.state == checkFailed && len(x.lines) > 0 {
			w.WriteString("The end of what it printed:\n" + strings.Join(x.lines, "\n") + "\n")
		}
	}
	t := b.newTask(CheckSender, r.by, strings.TrimSpace(w.String()))
	t.round, t.checked, t.check, t.checkNote = round+1, ran, verdict, note
	t.checkOf = slices.Sorted(maps.Keys(about))
	b.enqueue(a, b.taskDelivery(t, ""), false)
	b.kick(a)
	return t
}

// checkTrailer is what a failed check's task asks for.
func checkTrailer(id string) string {
	return fmt.Sprintf("(agentyard: task %s, from the checks agentyard ran itself. Find out why and get it fixed: in your own project yourself, in a peer's by a2a_send_task to it. If it has nothing to do with this work, change nothing. When done, call a2a_reply once with task_id %q and what you found; if anything changed, the checks run again.)", id, id)
}
