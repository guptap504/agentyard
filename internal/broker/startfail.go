package broker

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/sys"
)

// Failed starts (D3). A failure that trying again can't fix (no disk
// space, a bad spec, a template build that failed) is deterministic: the
// agent shows error and isn't started again until something changes (its
// spec or template inputs, its template appearing, free space coming
// back) or a person asks (agentyard up, open, restart). Anything else is
// transient (smolvm busy, Rex unreachable, a boot timeout) and is retried
// with backoff. Queued tasks stay queued either way, and their senders
// hear why.

// spawnBackoff is how long a transiently failed start waits before the
// next try, by consecutive failure; the last one repeats.
var spawnBackoff = []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}

// spaceEvery is how often a start that failed for want of disk space
// looks at the free space again.
const spaceEvery = 15 * time.Second

// folderEvery is the same for a project folder that's gone.
const folderEvery = 3 * time.Second

// startFail is why the agent's last start failed. Guarded by Broker.mu.
type startFail struct {
	msg       string
	step      string
	permanent bool         // deterministic: not retried until something changes
	reason    state.Reason // start_failed or no_disk_space (permanent only)
	attempts  int          // consecutive transient failures
	retryIn   time.Duration
	hint      string
	short     string // what a waiting sender is told: "out of disk space (…)"

	// What retries a permanent failure by itself.
	print    string             // the plan's fingerprint then: a different one now retries
	specErr  string             // the spec error then
	template *spec.TemplatePlan // a build failed: the template existing now retries
	room     func() bool        // free space is back
	memory   func() bool        // so is memory
	freed    func() bool        // a same-named VM that wasn't ours is gone (D2)
	folder   func() bool        // the project's folder is back
	login    *spec.Plan         // no login: Retry, once the daemon finds one (WaitingLogin)
	need     *signin.Need       // … and what's wrong
	shared   bool               // it waits for its main agent's restart (errSharedBox)
	hung     bool               // nothing moved in it (hungError)
	checked  time.Time
}

func backoff(n int) time.Duration {
	return spawnBackoff[min(max(n, 1), len(spawnBackoff))-1]
}

// errNoFolder: the project's folder isn't where mesh.yaml says.
var errNoFolder = errors.New("its project folder isn't there")

// networkMarks are what programs say when the network is away, or a proxy or
// a server on it is.
var networkMarks = []string{"no such host", "dial tcp", "network is unreachable", "network is down", "no route to host", "could not resolve host", "temporary failure in name resolution", "tls handshake", "bad gateway", "service unavailable", "gateway time",
	"enotfound", "econnrefused", "econnreset", "etimedout", "eai_again", "enetunreach", "fetch failed"} // Node's

func ofNetwork(err error) bool {
	msg := strings.ToLower(err.Error())
	return slices.ContainsFunc(networkMarks, func(m string) bool { return strings.Contains(msg, m) })
}

// unreachable are the ways programs name what they couldn't reach, the
// surest first.
var unreachable = []*regexp.Regexp{
	regexp.MustCompile(`https?://([A-Za-z0-9.-]+)`),
	regexp.MustCompile(`lookup ([A-Za-z0-9.-]+)`),
	regexp.MustCompile(`(?i)resolve host:? '?([A-Za-z0-9.-]+)`),
	regexp.MustCompile(`dial tcp ([A-Za-z0-9.-]+):`),
}

// networkError is err in the user's words when it's the network's: programs
// tell that in a screenful. The log keeps the whole.
func networkError(err error) error {
	if !ofNetwork(err) {
		return err
	}
	for _, re := range unreachable {
		if m := re.FindStringSubmatch(err.Error()); m != nil {
			return errors.New("couldn't reach " + strings.Trim(m[1], ".") + ": is this computer's network up?")
		}
	}
	return errors.New("couldn't reach the network: is it up?")
}

// transientMarks are failures that go away by themselves.
var transientMarks = []string{"busy", "locked", "timed out", "timeout", "deadline exceeded", "temporarily", "try again", "connection refused", "connection reset", "broken pipe"}

// classify sorts a start failure at step into deterministic (permanent)
// or transient.
func classify(step string, err error) (permanent bool, reason state.Reason) {
	if disk.IsNoSpace(err) {
		return true, state.ReasonNoDiskSpace
	}
	if _, ok := errors.AsType[*signin.Error](err); ok {
		return true, state.ReasonNoLogin // until there is one
	}
	if errors.Is(err, spec.ErrNeedsSandbox) || errors.Is(err, spec.ErrTooManyFolders) {
		return true, state.ReasonStartFailed // its spec or this machine must change first
	}
	if _, ok := errors.AsType[*sys.ErrNoMemory](err); ok {
		return true, state.ReasonStartFailed // until there's room
	}
	if _, ok := errors.AsType[*foreignVMError](err); ok {
		return true, state.ReasonStartFailed // until that VM goes, or the project is renamed
	}
	if errors.Is(err, errSharedBox) {
		return true, state.ReasonStartFailed // until its main agent restarts
	}
	if errors.Is(err, errNoFolder) {
		return true, state.ReasonNoFolder
	}
	msg := strings.ToLower(err.Error())
	transient := false
	for _, m := range transientMarks {
		transient = transient || strings.Contains(msg, m)
	}
	if ofNetwork(err) {
		return false, "" // at whatever step
	}
	switch step {
	case progress.StepSpec, progress.StepWorkspace:
		return true, state.ReasonStartFailed // a bad spec, no adapter for its harness, or a worker's clone that can't be made
	case progress.StepTemplate, progress.StepTemplateStep, progress.StepTemplateOutput:
		// init failed, pack failed, the marker is missing: the same
		// minute-long build would fail the same way.
		if !transient {
			return true, state.ReasonStartFailed
		}
	}
	return false, ""
}

// failStart records a failed start and decides when it's tried again.
// Callers hold mu.
func (b *Broker) failStart(a *agent, d *delivery, rep *progress.Reporter, err error, p *spec.Plan) {
	now := b.clk.Now()
	whole := err
	a.m.Apply(state.ChildExited{At: now}) // back to stopped, out of building
	a.failure = startFailed + err.Error()
	a.ready, a.launched = nil, false
	step := rep.Current()
	if step == "" {
		step = progress.StepSpec
	}
	f := &startFail{msg: err.Error(), step: step, print: a.startPrint, specErr: a.specErr, checked: now, shared: errors.Is(err, errSharedBox)}
	if f.permanent, f.reason = classify(step, err); !f.permanent {
		err = networkError(err)
		f.msg, a.failure = err.Error(), startFailed+err.Error()
	}
	if _, f.hung = errors.AsType[*hungError](err); f.hung {
		// What hangs works the next time as a rule; twice in a row, and it's
		// the user's to look at.
		f.permanent, f.reason = false, ""
		if prev := a.startFail; prev != nil && prev.hung {
			f.permanent, f.reason = true, state.ReasonStartFailed
		}
	}
	to, said := b.otherLayer(a, f, err, p), ""
	if to != "" {
		said = notStarting(a, err.Error(), "", to)
	} else if t := b.otherTool(a, f, whole); t.Version != "" {
		to, said = t.Version, t.Name+" "+versionIn(a.tools, t.Name)+" can't start its sandbox here ("+oneLine(err.Error(), 200)+"): agents go back to "+t.Version+", and it's started again with that"
	}
	if to != "" {
		f.permanent, f.reason = false, ""
		err = errors.New(said)
		whole = err
		f.msg, a.failure = err.Error(), startFailed+err.Error()
	}
	if p != nil {
		if strings.HasPrefix(step, progress.StepTemplate) {
			t := p.Template
			f.template = &t
		}
	}
	s := a.spec
	if s == nil {
		s = b.specOf(a.addr)
	}
	f.hint = failHint(s, step, a.addr, b.inVM(s), err)
	var ns *disk.ErrNoSpace
	var nm *sys.ErrNoMemory
	var fe *foreignVMError
	var nl *signin.Error
	detail := map[string]any{}
	switch {
	case errors.As(err, &nl):
		f.login, f.need = p, nl.Need
		f.hint = nl.Need.Hint(a.addr)
		f.short = "it needs a login: " + nl.Need.Title()
		detail["no_login"] = nl.Need.Harness
	case errors.As(err, &fe):
		f.freed = b.vmFreed(fe.vm)
		f.hint = fe.fix + "; " + a.addr + " starts by itself once that VM is gone"
		f.short = "a VM named " + fe.vm + " " + fe.why
		detail["vm"], detail["foreign"] = fe.vm, true
	case errors.As(err, &ns):
		f.room = ns.Enough
		f.hint = ns.Hint() + "; " + a.addr + " starts by itself once there's room"
		f.short = fmt.Sprintf("out of disk space (%s free, needs about %s)", disk.Human(ns.Free), disk.Human(ns.Need))
		if ns.Frees > 0 {
			f.short += "; agentyard clean frees " + disk.Human(ns.Frees)
		}
		detail["free_bytes"], detail["need_bytes"], detail["clean_frees_bytes"] = ns.Free, ns.Need, ns.Frees
	case errors.As(err, &nm):
		f.memory = nm.Enough
		f.hint = nm.Hint() + "; " + a.addr + " starts by itself once there's room"
		f.short = fmt.Sprintf("too little memory (%d MB free, needs %d MB)", max(nm.Room.Free, 0)>>20, nm.Need>>20)
		detail["free_memory_bytes"], detail["need_memory_bytes"] = nm.Room.Free, nm.Need
	case f.reason == state.ReasonNoDiskSpace:
		need := int64(disk.GB)
		if strings.HasPrefix(step, progress.StepTemplate) {
			need = 3 * disk.GB
		}
		dir := b.cfg.Dir
		f.room = func() bool { free, err := disk.Free(dir); return err == nil && free >= need }
		f.hint = "free some disk space (agentyard clean shows what agentyard can remove); " + a.addr + " starts by itself once there's room"
		f.short = "out of disk space"
	case f.reason == state.ReasonNoFolder:
		f.hint, f.short = "", err.Error()
		if s != nil {
			dir := s.Path
			f.folder = func() bool { fi, err := os.Stat(dir); return err == nil && fi.IsDir() }
		}
	case f.hung:
		f.hint = "agentyard up " + a.addr + " tries again; agentyard log --agent " + a.addr + " shows how far it got"
		f.short = err.Error() + ", twice (agentyard up " + a.addr + " tries again)"
	case f.permanent && step == progress.StepSpec:
		f.short = "its spec doesn't resolve (agentyard spec " + a.addr + ")"
	case f.permanent:
		f.short = "its template build failed (agentyard build " + a.addr + " -v)"
	}
	if f.permanent {
		a.retryAfter = time.Time{}
		detail["retry"], detail["reason"] = false, string(f.reason)
		rep.Fail(step, "start failed, not retried until that's fixed: "+err.Error(), err, f.hint, detail)
	} else {
		if err != whole {
			f.hint = "check this computer's network; it tries again by itself"
		}
		f.attempts = 1
		if prev := a.startFail; prev != nil && !prev.permanent {
			f.attempts = prev.attempts + 1
		}
		f.retryIn = backoff(f.attempts)
		if to != "" {
			f.retryIn = time.Second // with the other version
		}
		a.retryAfter = now.Add(f.retryIn)
		f.short = "its start failed (" + oneLine(err.Error(), 120) + "); retrying in " + waitText(f.retryIn)
		detail["retry_in_ms"], detail["attempt"] = f.retryIn.Milliseconds(), f.attempts
		rep.Fail(step, fmt.Sprintf("start failed (retrying in %s): %v", waitText(f.retryIn), err), whole, f.hint, detail)
	}
	a.startFail, a.lastFail = f, f
	if d != nil && a.inflight == d {
		a.inflight = nil
		b.enqueue(a, d, true)
	}
	b.audit(audit.Entry{Kind: "spawn_failed", Agent: a.addr, Detail: map[string]any{"error": err.Error(), "step": step, "retry": !f.permanent, "reason": string(f.reason)}})
	// The senders of tasks waiting on this start hear why.
	for _, q := range a.queue {
		if q.kind != kindTask || q.task == nil || !q.task.open() {
			continue
		}
		t := q.task
		b.taskEvent(a.addr, t, progress.StepTaskQueued, progress.Info, fmt.Sprintf("%s from %s waits: %s can't start: %s", t.ID, t.From, a.addr, f.short),
			map[string]any{"reason": string(f.reason), progress.DetailState: string(state.Error), "retry": !f.permanent, progress.DetailHint: f.hint}, 0)
	}
}

// otherLayer is otherVersion for a start whose sandbox couldn't get its
// harness's layer, for a reason that trying again doesn't change.
func (b *Broker) otherLayer(a *agent, f *startFail, err error, p *spec.Plan) string {
	if !f.permanent || f.reason != state.ReasonStartFailed || !strings.HasPrefix(f.step, progress.StepTemplate) || p == nil || errors.As(err, new(*sys.ErrNoMemory)) {
		return ""
	}
	if tpl, layers := p.Template.Missing(); tpl || len(layers) == 0 || layers[0] != p.Template.Layers[0].Title {
		return ""
	}
	return b.otherVersion(a, err.Error())
}

// smolvmTool is smolvm's name where versions are looked after (setup.Smolvm).
const smolvmTool = "smolvm"

// madeContainer says that what makes dev containers works: it made a's, and
// has no part in what comes after.
func (b *Broker) madeContainer(a *agent) {
	b.mu.Lock()
	tools := a.tools
	a.tools = nil
	b.mu.Unlock()
	if b.cfg.Versions == nil {
		return
	}
	for _, t := range tools {
		b.cfg.Versions.Started(t.Name, t.Version)
	}
}

// otherTool says that what runs a's sandbox couldn't make or start it twice
// in a row, and returns the tool whose version agents use instead now: none
// if the reason isn't a version's (the network, the disk, the memory), or
// there's no other. Callers hold mu.
func (b *Broker) otherTool(a *agent, f *startFail, err error) Tool {
	prev := a.startFail
	if b.cfg.Versions == nil || f.permanent || f.step != progress.StepVM || prev == nil || prev.step != f.step ||
		ofNetwork(err) || disk.IsNoSpace(err) {
		return Tool{}
	}
	for _, t := range a.tools {
		if to := b.cfg.Versions.StartFailed(t.Name, t.Version, err.Error()); to != "" {
			return Tool{t.Name, to}
		}
	}
	return Tool{}
}

func versionIn(tools []Tool, name string) string {
	for _, t := range tools {
		if t.Name == name {
			return t.Version
		}
	}
	return ""
}

// loginRefused reports whether the agent's launch ended because the login
// it reuses was refused. Callers hold mu.
func (a *agent) loginRefused() bool {
	ad := adapterOf(a.spec)
	if ad == nil || a.ownLogin || a.spec.Auth.Mode == spec.AuthLogin {
		return false
	}
	h := ad.Auth().Host
	return h != nil && h.Refused != nil && h.Refused(a.launchErr)
}

// startOK forgets a failed start once one succeeds. Callers hold mu.
func (a *agent) startOK() { a.startFail, a.secondTry = nil, false }

// startBlocked is the failed start the agent waits on, if it isn't
// retried by itself: the agent shows error, with nothing running.
func (a *agent) startBlocked() *startFail {
	if f := a.startFail; f != nil && f.permanent {
		return f
	}
	return nil
}

// forgetFailure clears a failed start: a person asked for a start (up,
// open, restart), so it's tried now. Callers hold mu.
func (a *agent) forgetFailure() {
	a.startFail, a.retryAfter = nil, time.Time{}
}

// mayStart reports whether the agent may be started now: no failed start
// holds it back. A deterministic failure is let go here once something
// that could fix it has changed. Callers hold mu.
func (b *Broker) mayStart(a *agent, now time.Time) bool {
	f := a.startFail
	if f == nil || !f.permanent {
		return !now.Before(a.retryAfter)
	}
	why := ""
	switch {
	case f.specErr != a.specErr || (f.print != "" && a.wantPrint != "" && f.print != a.wantPrint):
		why = "its spec changed"
	case f.template != nil:
		if have, err := b.templatesOf(&spec.Plan{Isolation: b.isolationOf(a.spec)}).Have(b.ctx, *f.template); err == nil && have {
			why = "its template " + f.template.Hash + " exists now"
		}
	}
	if why == "" && (f.room != nil || f.memory != nil || f.freed != nil) && now.Sub(f.checked) >= spaceEvery {
		f.checked = now
		switch {
		case f.room != nil && f.room():
			why = "there's enough disk space now"
		case f.memory != nil && f.memory():
			why = "there's enough memory now"
		case f.freed != nil && f.freed():
			why = "the VM in its way is gone"
		}
	}
	if why == "" && f.folder != nil && now.Sub(f.checked) >= folderEvery {
		if f.checked = now; f.folder() {
			why = "its project folder is back"
		}
	}
	if why == "" {
		return false
	}
	a.forgetFailure()
	b.note(a.addr, progress.OpRecover, progress.StepRecover, "its last start failed ("+oneLine(f.msg, 120)+"), but "+why+": it can start again", map[string]any{"why": why})
	b.audit(audit.Entry{Kind: "spawn_unblocked", Agent: a.addr, Detail: map[string]any{"why": why}})
	return true
}

// Waiting is an agent whose start waits for a login of its harness.
type Waiting struct {
	Agent string
	Spec  *spec.Spec
	Plan  *spec.Plan
	Need  *signin.Need
}

// WaitingLogin are the agents whose start waits for a login.
func (b *Broker) WaitingLogin() []Waiting {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Waiting
	for _, a := range b.agents {
		if f := a.startBlocked(); f != nil && f.login != nil && !a.spawning && !a.removed {
			s := a.spec
			if s == nil {
				s = b.specOf(a.addr)
			}
			out = append(out, Waiting{a.addr, s, f.login, f.need})
		}
	}
	slices.SortFunc(out, func(x, y Waiting) int { return strings.Compare(x.Agent, y.Agent) })
	return out
}

// LoginFound lets the agents named start again, whose login is there now:
// those whose start still waits, as the user asked for it.
func (b *Broker) LoginFound(agents []string, what string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, addr := range agents {
		a := b.agents[addr]
		if a == nil || a.spawning {
			continue
		}
		if f := a.startBlocked(); f == nil || f.login == nil {
			continue
		}
		a.forgetFailure()
		b.note(addr, progress.OpRecover, progress.StepRecover, "there's a login now ("+what+"): it starts", map[string]any{"why": "login"})
		b.audit(audit.Entry{Kind: "spawn_unblocked", Agent: addr, Detail: map[string]any{"why": "login"}})
		b.kick(a)
	}
}

// SetOwnLogin says whether agent holds a login made in its own window
// while it's set to reuse its machine's (registry.Live.OwnLogin), and how to
// sign in to one that lacks its own ("" for any other: Live.SignIn).
func (b *Broker) SetOwnLogin(agent string, on bool, signIn string) {
	b.mu.Lock()
	a := b.agents[agent]
	changed := a != nil && (a.ownLogin != on || a.signIn != signIn)
	if changed {
		a.ownLogin, a.signIn = on, signIn
	}
	b.mu.Unlock()
	if changed {
		b.publish()
	}
}

// SignedIn says that agent, which began at its sign-in screen, holds its own
// login now: what's queued for it goes in.
func (b *Broker) SignedIn(agent string) {
	b.mu.Lock()
	a := b.agents[agent]
	changed := a != nil && a.atSignIn && !a.signedIn
	if changed {
		a.signedIn = true
	}
	b.mu.Unlock()
	if changed {
		b.kick(a)
		b.publish()
	}
}

// SetLoginEnded says that the login which harness's agents here reuse is
// machine's and has ended ("": it hasn't): registry.Live.LoginEnded.
func (b *Broker) SetLoginEnded(harness, machine string) {
	changed := false
	b.mu.Lock()
	for _, a := range b.agentList() {
		ended := machine
		if a.spec == nil || a.spec.Harness != harness {
			continue
		}
		if a.spec.Auth.Mode != spec.AuthReuse || a.ownLogin {
			ended = ""
		}
		changed = changed || a.loginEnded != ended
		a.loginEnded = ended
	}
	b.mu.Unlock()
	if changed {
		b.publish()
	}
}

// startNote is what a waiting sender's progress says about a target whose
// start failed ("" if none did). Callers hold mu.
func (a *agent) startNote(now time.Time) string {
	f := a.startFail
	switch {
	case f == nil || a.spawning:
		return ""
	case f.permanent:
		return "can't start: " + f.short
	case now.Before(a.retryAfter):
		return "its start failed (" + oneLine(f.msg, 120) + "); retrying in " + waitText(a.retryAfter.Sub(now).Round(time.Second))
	}
	return ""
}

// retryText says when a failed start is tried again, for agentyard open.
func (b *Broker) RetryText(addr string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[addr]
	if a == nil {
		return ""
	}
	f := a.startFail
	if f == nil { // let go since (mayStart)
		if f = a.lastFail; f == nil || f.hint == "" {
			return "it tries again now"
		}
		return "it tries again now: " + f.hint
	}
	switch {
	case f.step == progress.StepReady: // its harness ended at launch
		return f.hint
	case f.permanent && f.hint == "":
		return "it isn't retried until that's fixed"
	case f.permanent:
		return "it isn't retried until that's fixed: " + f.hint
	}
	return "it tries again in " + waitText(f.retryIn) + "; agentyard log --agent " + addr
}

// waitText is a backoff for people: 30s, 1m, 2m30s.
func waitText(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	m, s := int(d.Minutes()), int(d.Seconds())%60
	if s == 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dm%02ds", m, s)
}

// PlanOf is the plan a start of s would have now.
func (b *Broker) PlanOf(s *spec.Spec) (*spec.Plan, error) { return spec.PlanSpawn(s, b.planEnv()) }
