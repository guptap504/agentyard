// Package broker is agentyard's daemon core (PLAN.md §3, §4): the registry
// and ACL, tasks and inboxes, the delivery state machine with its guards,
// spawning stopped agents, recovery, trace stamping and guardrails,
// approvals, checkpoints and the audit trail.
//
// It reaches the world only through package driver (smolvm, Rex, the
// harness adapter), a Checkpointer and a Recorder, and reads time only from
// a Clock, so every rule runs in tests against fakes on a fake clock.
//
// Concurrency: one mutex guards all state. Driver calls (I/O) are never
// made while holding it. Each agent has at most one delivery pump running;
// pumps run on clock timers, so on the fake clock they run inside Advance.
package broker

import (
	"context"
	"errors"
	"fmt"
	hostdrv "github.com/guptap504/agentyard/internal/driver/host"
	"maps"
	"net"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/checkpoint"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/driver"
	harnesses "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/results"
	"github.com/guptap504/agentyard/internal/schedule"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// Checkpointer records a project folder before an inbound task (§4.2).
type Checkpointer interface {
	Checkpoint(ctx context.Context, dir, task string) (sha string, err error)
	// Changed reports whether dir's files differ from a checkpoint's.
	Changed(ctx context.Context, dir, sha string) (bool, error)
}

// Recorder is the audit trail.
type Recorder interface {
	Record(audit.Entry) error
}

// Options are the delivery timings. Zero values take the defaults.
type Options struct {
	PollEvery      time.Duration // how often held deliveries are re-checked (250 ms)
	ConfirmTimeout time.Duration // how long to wait for the UserPromptSubmit that confirms a send (5 s)
	ProgressEvery  time.Duration // progress on a waiting a2a_send_task (30 s)
	DefaultWait    time.Duration // a2a_send_task's default timeout (30 min)
	MaxWait        time.Duration // and its cap (60 min)
	TypingQuiet    time.Duration // human active: you typed in the agent's window this recently (5 s)
	UnsentFor      time.Duration // keys typed with no Enter after them count as unsent input this long (5 min)
	MaxInline      int           // envelopes longer than this are pasted as a notice (16 KiB)
	DeferQuiet     time.Duration // agentyard defer: how long nobody must be at the pane before it's typed (1 min)
	GitPoll        time.Duration // how often a running project's .git is compared with the accepted one (60 s; < 0: never, no git watch)
}

func (o *Options) defaults() {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&o.PollEvery, 250*time.Millisecond)
	def(&o.ConfirmTimeout, 5*time.Second)
	def(&o.ProgressEvery, 30*time.Second)
	def(&o.DefaultWait, 30*time.Minute)
	def(&o.MaxWait, 60*time.Minute)
	def(&o.TypingQuiet, 5*time.Second)
	def(&o.UnsentFor, 5*time.Minute)
	def(&o.DeferQuiet, time.Minute)
	if o.GitPoll == 0 {
		o.GitPoll = time.Minute
	}
	if o.MaxInline <= 0 {
		o.MaxInline = 16 << 10
	}
}

// Tool is a program that sandboxes are run with, by its name where versions
// are looked after, and the version that ran.
type Tool struct{ Name, Version string }

// Versions keeps harnesses at their newest version that works on this
// machine (internal/versions). It's called with the broker's lock held but
// for First.
type Versions interface {
	// First is asked before the first start of a new agent.
	First(ctx context.Context, harness string, rep *progress.Reporter)
	// Started: an agent runs version. StartFailed: one couldn't, for a reason
	// that may be the version's; it returns what agents use instead from now
	// on ("": the same).
	Started(harness, version string)
	StartFailed(harness, version, why string) string
}

// Config is what a broker needs.
type Config struct {
	Dir  string       // agentyard home: agents/, state/, templates/
	Mesh *config.Mesh // the mesh at start; SetMesh replaces it
	TZ   string       // host time zone, passed to agents
	// Isolation is the best this machine has: spec.IsolationNone with no
	// sandbox (setup.SandboxNone), "" for smolvm. An agent's own
	// isolation: can lower it to none. Unisolated agents run on the host
	// as HostUser, their hooks and MCP server run HostExe, and their
	// harness keeps its conversations in UserHome; HostHarness renders
	// their config (nil: host.Harness).
	Isolation   string
	HostHarness driver.Harness
	// HostTool gets an unisolated agent's harness onto this machine
	// before its start (nil: it's there): a sandboxed machine has none
	// until an agent sets isolation: none.
	// It returns the version that runs.
	HostTool func(ctx context.Context, harness string, rep *progress.Reporter) (string, error)
	// Versions looks after the versions of harnesses (nil: nothing does).
	Versions Versions
	// Login says what's wrong with the login an agent is about to start
	// with (nil: nothing). It's asked once, before any driver, whatever the
	// agent's isolation. AtSignIn says whether what p starts begins at its
	// harness's own sign-in screen.
	Login    func(ctx context.Context, s *spec.Spec, p *spec.Plan) *signin.Need
	AtSignIn func(ctx context.Context, s *spec.Spec, p *spec.Plan) bool
	// LoginAgain has the plans look at this machine's logins again (nil:
	// nothing is kept): every start does first, as the plan depends on the
	// kind of login there is, and what it says is kept for a while.
	LoginAgain func()
	// VMTool gets smolvm onto this machine before an agent's first start
	// in a microVM (setup leaves it out until one does); nil: it's there.
	// It returns the version that runs.
	VMTool func(ctx context.Context, rep *progress.Reporter) (string, error)
	// ContainerTool gets what makes a dev container onto this machine, before
	// one is made, and returns the versions that make it (nil: Container has
	// it). One that's there already needs none.
	ContainerTool func(ctx context.Context, rep *progress.Reporter) ([]Tool, error)
	// GVisorTool gets the version of gVisor in use onto this machine before
	// an agent's sandbox starts (nil: it's there).
	GVisorTool func(ctx context.Context, rep *progress.Reporter) error
	// OwnLogin says whether this account has a login of the harness of
	// its own, which an unisolated agent uses itself (nil: it has).
	OwnLogin func(harness string) bool
	// HostLogins lists the non-secret part of every host login of a
	// harness that keeps one per account (spec.Env.HostLogins); nil: none.
	HostLogins func(harness string) ([]harnesses.LoginMeta, error)
	// Tools are the names of the tools an agent's MCP server has now (nil:
	// not known): an older session may lack some.
	Tools    func(orchestrator, sub bool) []string
	HostExe  string
	HostUser string
	HostWhy  string // why there's no sandbox, for the start's warning
	UserHome string
	// SSHAgent is the user's SSH agent, behind sandboxed agents' ssh
	// sockets (nil: sshagent.Source); SSHKnownHosts are where host keys
	// are read (nil: sshagent.KnownHostsFiles of UserHome).
	SSHAgent      func() string
	SSHKnownHosts []string

	// Browse has the user's app do an agent's browser tool (nil: none can).
	Browse func(ctx context.Context, c wire.BrowseCall) (wire.BrowseAnswer, error)

	VM  driver.VM
	Rex driver.Rex
	// Container runs isolation: devcontainer agents (nil: none can start):
	// its driver, template builder and harness, and the engine as plans
	// see it.
	Container          driver.VM
	ContainerTemplates driver.Templates
	ContainerHarness   driver.Harness
	ContainerEnv       *spec.ContainerEnv
	// GVisor runs isolation: gvisor agents (nil: none can start), with
	// its template builder; their harness is ContainerHarness's kind.
	GVisor          driver.VM
	GVisorTemplates driver.Templates
	GVisorEnv       *spec.GVisorEnv
	// VMRex makes the driver for a rex: vm agent's own Rex server, from its
	// address (spec.RexServerAddr). nil: rex: vm agents can't start.
	VMRex func(server string) driver.Rex
	// Servers says which Rex server each recorded block is on, so a block
	// an earlier daemon started on another server is followed there
	// (elsewhere.go). nil: every block is on Rex.
	Servers *Servers
	// LaunchArgv, if set, rewrites the agent window's rex argv before it
	// runs (integration tests run a shell in place of the harness).
	LaunchArgv  func(argv []string) []string
	Templates   driver.Templates
	Harness     driver.Harness
	Checkpoints Checkpointer // default checkpoint.Git{}
	// CheckFar asks another host for a project's check (check.go):
	// ErrNoFarCheck if it can't be asked at all. nil: none can.
	CheckFar func(ctx context.Context, host string, ask FarCheck) (FarChecked, error)
	Audit    Recorder // nil: no audit trail
	// Admin makes the changes an orchestrator asks for with the
	// agentyard_* tools (admin.go). nil: only agentyard_status, _pause
	// and _resume work.
	Admin Admin
	// LowMemory says whether this computer is short of memory for one more
	// subagent (subroom.go). nil: never.
	LowMemory func() bool
	// Reload takes up mesh.yaml as it is now, after Admin changed it. nil:
	// whoever runs the broker calls SetMesh.
	Reload func()
	Store  Store // nil: nothing survives a restart
	Clock  Clock // default RealClock{}
	// Resolve re-reads an agent's spec at each spawn ("spawning always
	// rebuilds it from the spec"). Default: spec.Resolve on the current
	// mesh (Mesh, or the last SetMesh).
	Resolve func(addr string) (*spec.Spec, error)
	// FreeSpace measures the free space on a path's volume, for the floor
	// under which no new ephemeral worker is made (default disk.Free).
	FreeSpace func(path string) (int64, error)
	// Progress gets the step-by-step account of every spawn and recovery
	// (nil: none). It is called with the broker's lock held: it must not
	// block or call back into the broker.
	Progress progress.Sink

	Options Options
}

// Broker is one host's daemon core.
type Broker struct {
	cfg Config
	clk Clock
	ctx context.Context // ends at Close; driver calls use it
	// helloWait is the constant's, less in a test.
	helloWait time.Duration
	// beforeAfterCancel, in a test, is what comes between a start's end and
	// what was asked while it ran.
	beforeAfterCancel func()
	cur               atomic.Pointer[config.Mesh] // the current mesh (SetMesh)

	schedules *schedule.Store // what agents are given again and again; its own lock
	results   *results.Store  // what agents published; it has its own lock
	// connectors are the services the user connected; they have their own.
	connectors *connectors.Set

	mu         sync.Mutex
	cancel     context.CancelFunc
	agents     map[string]*agent // local agents by address
	byBlock    map[string]*agent
	specs      []*spec.Spec // every agent in the mesh, remote ones too
	tasks      map[string]*Task
	traces     map[string]int // trace id → tasks in it
	nTask      int
	nTrace     int
	live       map[string]registry.Live // last published
	subs       map[int]func(string, registry.Live)
	nSub       int
	closed     bool
	boxes      map[string]chan struct{} // the lock of each sandbox (lockBox), by its main agent
	unmatched  map[string]agentRecord   // what Start has still to match
	matching   bool                     // Start is matching agents to their windows: a record written now would lack its own
	stopRex    func()
	instance   string            // of cfg.Rex, as last seen
	notice     string            // a mesh-wide notice badge (SetNotice)
	saved      map[string]string // what the Store holds, to write only changes
	savedTasks map[string]taskRecord
	hung       map[driver.VM]bool // what didn't answer while the daemon started: Start's alone
	// specErrs: agents whose spec didn't resolve at the last SetMesh, so
	// each error is reported once.
	specErrs map[string]string
	// The agent sockets (ListenAgents): the context they serve under, and
	// each agent's listener.
	listenCtx context.Context
	listeners map[string]net.Listener
	// closingLns is held while closeListeners closes sockets: a second
	// call (Close, and ListenAgents seeing the context end) waits for the
	// first, so neither returns before the files are gone.
	closingLns sync.Mutex
	// agentyard pause (emergency.go): all delivery, or these traces'.
	pausedAll    bool
	pausedTraces map[string]bool
	// rs is the multi-host link's state (remote.go); nil until SetRemote.
	rs *remoteState
	// gg is the .git watch (gitguard.go); nil until Start, and when off.
	gg *gitGuard
	// asks: starts and restarts an agent asked for, by address, not yet
	// begun (MarkAgentAsk). preOK: what the user approved of the repo
	// spec with an orchestrator's agentyard_add_agent, for the agent it
	// makes.
	asks  map[string]int
	preOK map[string][]string
	// tabInfo is what Rex said about each block's state, by session and
	// block (tabstate.go); tabSeeded, the sessions read once.
	tabInfo   map[string]map[string]*tabInfo
	tabSeeded map[string]bool
	// The combined checks (check.go): under way by who asked for the work,
	// those another host asked for, and when to look for more.
	checks    map[string]*checkRun
	farChecks map[string]*tabCheck
	checkAt   time.Time
	nCheck    int
}

// New makes a broker for the mesh's local agents. Every agent starts
// unknown (broker_restart) until Start finds out more.
func New(cfg Config) (*Broker, error) {
	if cfg.VM == nil || cfg.Rex == nil || cfg.Templates == nil || cfg.Harness == nil {
		return nil, errors.New("broker: VM, Rex, Templates and Harness drivers are required")
	}
	if cfg.Clock == nil {
		cfg.Clock = RealClock{}
	}
	if cfg.Checkpoints == nil {
		cfg.Checkpoints = checkpoint.Git{}
	}
	cfg.Options.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	b := &Broker{
		cfg: cfg, clk: cfg.Clock, ctx: ctx, cancel: cancel, helloWait: helloWait,
		agents: map[string]*agent{}, byBlock: map[string]*agent{}, tasks: map[string]*Task{},
		traces: map[string]int{}, live: map[string]registry.Live{}, subs: map[int]func(string, registry.Live){},
		saved: map[string]string{}, savedTasks: map[string]taskRecord{}, specErrs: map[string]string{}, pausedTraces: map[string]bool{},
		asks: map[string]int{}, preOK: map[string][]string{},
		checks: map[string]*checkRun{}, farChecks: map[string]*tabCheck{},
		schedules: schedule.Open(cfg.Dir, cfg.Clock.Now),
		results:   results.Open(cfg.Dir, cfg.Clock.Now), connectors: connectors.Open(cfg.Dir),
	}
	if b.cfg.Resolve == nil {
		b.cfg.Resolve = func(addr string) (*spec.Spec, error) { return spec.Resolve(b.mesh(), addr) }
	}
	b.cur.Store(cfg.Mesh)
	specs, err := spec.ResolveAll(cfg.Mesh)
	if err != nil {
		return nil, err
	}
	for i, s := range specs {
		if specs[i], err = b.holdTo(cfg.Mesh, s, nil); err != nil { // until Start loads what's approved
			return nil, err
		}
	}
	b.specs = specs
	for _, s := range specs {
		if !s.Local() {
			continue // its own host's daemon runs it (§7)
		}
		a := &agent{addr: s.Address(), spec: s, m: state.New(), tabs: map[string]string{}}
		a.setWant(s, b.wantOf(s))
		if s.RepoErr != "" {
			a.specErr, b.specErrs[s.Address()] = s.RepoErr, s.RepoErr
		}
		b.agents[s.Address()] = a
	}
	// An agent removed while agentyard was off leaves nothing to the next of
	// its name.
	if err := b.connectors.Keep(func(agent string) bool { return b.agents[agent] != nil }); err != nil {
		b.audit(audit.Entry{Kind: "connectors_kept", Detail: map[string]any{"error": err.Error()}})
	}
	// What listens in a sandbox, from its relay (tabstate.go).
	for _, d := range []driver.VM{cfg.VM, cfg.Container, cfg.GVisor} {
		if sp, ok := d.(driver.SandboxPorts); ok {
			sp.OnPorts(b.OnSandboxPorts)
		}
	}
	return b, nil
}

// mesh is the current mesh: the one the broker started with, or the last
// SetMesh. Safe without the lock.
func (b *Broker) mesh() *config.Mesh { return b.cur.Load() }

// Mesh is the mesh the broker runs now.
func (b *Broker) Mesh() *config.Mesh { return b.mesh() }

// Start loads the persisted tasks and blocks, subscribes to Rex, matches
// each agent with what's running (see reconcile), rebuilds the delivery
// queues and starts the delivery clock. Agents that are still running stay
// unknown until their next hook.
func (b *Broker) Start() error {
	b.mu.Lock()
	recs, err := b.load()
	if err == nil {
		b.restoreWorkers(recs)
		b.restoreRemoved(recs)
		b.takeLast(recs)
		b.matching = true
	}
	b.mu.Unlock()
	if err != nil {
		return fmt.Errorf("broker: loading state: %w", err)
	}
	stop, err := b.cfg.Rex.WatchServer(b.ctx, b.onServerEvent)
	if err != nil {
		return fmt.Errorf("broker: rex events: %w", err)
	}
	instance, err := b.cfg.Rex.Instance(b.ctx)
	if err != nil {
		stop()
		return fmt.Errorf("broker: rex server: %w", err)
	}
	b.mu.Lock()
	b.stopRex, b.instance = stop, instance
	agents := b.agentList()
	for _, a := range agents {
		a.okRepo, a.deniedRepo = recs[a.addr].ApprovedRepo, recs[a.addr].DeniedRepo
		if a.okRepo == nil || a.worker != nil {
			continue
		}
		hs, err := b.holdTo(b.mesh(), a.spec, a.okRepo)
		if err != nil {
			continue // held to nothing approved, as it is
		}
		for i, s := range b.specs {
			if s == a.spec {
				b.specs[i] = hs
			}
		}
		a.spec = hs
		a.setWant(hs, b.wantOf(hs))
		for _, o := range b.crew(a) { // its subagents run on the same
			if x := hs.Subagent(config.SubOf(o.addr)); x != nil && !o.removed {
				for i, s := range b.specs {
					if s == o.spec {
						b.specs[i] = x
					}
				}
				o.spec = x
				o.setWant(x, b.wantOf(x))
			}
		}
	}
	b.unmatched = maps.Clone(recs)
	b.mu.Unlock()
	for _, a := range agents {
		if a.removed { // not there yet as the others' sockets were opened
			if err := b.listenAgent(a.addr, a.spec.Name, true); err != nil {
				b.mu.Lock()
				b.audit(audit.Entry{Kind: "listen_failed", Agent: a.addr, Detail: map[string]any{"error": err.Error()}})
				b.mu.Unlock()
			}
		}
		if err := b.reconcile(a, recs[a.addr], instance); err != nil {
			return err
		}
	}
	b.sweepWorkers()
	b.mu.Lock()
	b.requeue()
	b.requeuedWorkers()
	b.matching = false
	b.pruneLocked() // one that mesh.yaml has no more, whose window went meanwhile
	b.persistLocked()
	b.mu.Unlock()
	b.clk.AfterFunc(b.cfg.Options.PollEvery, b.tick)
	b.publish()
	b.startGitGuard()
	return nil
}

// Close stops the broker, leaving every agent running. Waiting calls
// return (their tasks go on; replies are typed in after the next start).
// The state is persisted first.
func (b *Broker) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true // no hook is taken from here on
	b.persistLocked()
	stop := b.stopRex
	var watches []func()
	for _, a := range b.agents {
		if a.stopWatch != nil {
			watches = append(watches, a.stopWatch)
		}
	}
	for _, t := range b.tasks {
		t.closeWaiters()
	}
	b.mu.Unlock()
	b.cancel()
	b.closeListeners()
	if stop != nil {
		stop()
	}
	for _, f := range watches {
		f()
	}
}

// tick re-checks every agent: held deliveries, the start check, badges and
// time-driven state changes (the settle window, start timers).
func (b *Broker) tick() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.pruneLocked()
	agents := b.agentList()
	b.mu.Unlock()
	for _, a := range agents {
		b.idleCheck(a)
		b.mu.Lock()
		b.lapse(a, b.clk.Now())
		waiting := a.waiting
		b.mu.Unlock()
		if waiting {
			b.kick(a) // a start may take minutes, and the others' messages don't wait for it
			continue
		}
		b.pump(a)
	}
	b.workerTick()
	b.checkTick()
	b.scheduleTick()
	b.mu.Lock()
	b.persistLocked()
	b.remoteNudgeLocked()
	b.mu.Unlock()
	b.publish()
	b.clk.AfterFunc(b.cfg.Options.PollEvery, b.tick)
}

// kick runs the agent's pump soon, outside the caller's goroutine (a hook
// must be acked quickly: the harness waits for it).
func (b *Broker) kick(a *agent) {
	b.clk.AfterFunc(0, func() {
		b.pump(a)
		b.publish()
	})
}

// agentList returns agents sorted by address. Callers hold mu.
func (b *Broker) agentList() []*agent {
	out := make([]*agent, 0, len(b.agents))
	for _, a := range b.agents {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].addr < out[j].addr })
	return out
}

func (b *Broker) audit(e audit.Entry) {
	if b.cfg.Audit == nil {
		return
	}
	if e.At.IsZero() {
		e.At = b.clk.Now()
	}
	_ = b.cfg.Audit.Record(e) // the audit trail must never stop delivery
}

// --- registry.Source and registry.Watcher ---

// Live is every local agent's live state (registry.Source).
func (b *Broker) Live(context.Context) (map[string]registry.Live, error) {
	b.publish()
	b.mu.Lock()
	defer b.mu.Unlock()
	return maps.Clone(b.live), nil
}

// Subscribe calls fn with an agent's address and live state whenever it
// changes, until the returned func is called. fn runs without the broker's
// lock held.
func (b *Broker) Subscribe(fn func(addr string, l registry.Live)) (cancel func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nSub++
	k := b.nSub
	b.subs[k] = fn
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.subs, k)
	}
}

// Watch streams card changes until ctx ends (registry.Watcher).
func (b *Broker) Watch(ctx context.Context, cards []registry.Card, fn func(registry.Card) error) error {
	byAddr := map[string]registry.Card{}
	for _, c := range cards {
		byAddr[c.Address] = c
	}
	errc := make(chan error, 1)
	cancel := b.Subscribe(func(addr string, l registry.Live) {
		c, ok := byAddr[addr]
		if !ok && l.Worker != nil { // a worker made since the watch began
			b.mu.Lock()
			cs := registry.Build(nil, map[string]registry.Live{addr: l}, b.mesh().Home)
			b.mu.Unlock()
			c, ok = cs[0], len(cs) == 1
		}
		if !ok {
			return
		}
		if err := fn(c.WithLive(l)); err != nil {
			select {
			case errc <- err:
			default:
			}
		}
	})
	defer cancel()
	select {
	case <-ctx.Done():
		return nil
	case err := <-errc:
		return err
	case <-b.ctx.Done():
		return nil
	}
}

// publish recomputes every agent's live state and tells subscribers about
// changes.
func (b *Broker) publish() {
	var changes []liveChange
	b.mu.Lock()
	now := b.clk.Now()
	for _, a := range b.agentList() {
		l := b.liveOf(a, now)
		if b.turnFailed(a, l, now) {
			l = b.liveOf(a, now) // its task closed
		}
		if b.remind(a, l, now) {
			b.kick(a)
		}
		starting := a.ready != nil || a.spawning // its start reports these changes
		if a.ready != nil {
			task := ""
			if l.Task != nil {
				task = *l.Task
			}
			b.checkReady(a, stateView{st: l.State, why: l.StateReason, task: task})
		}
		old, seen := b.live[a.addr]
		if seen && sameLive(old, l) {
			continue
		}
		if seen {
			b.stateEvent(a, old, l, starting, now)
		}
		at := now
		l.UpdatedAt = &at
		b.live[a.addr] = l
		changes = append(changes, liveChange{a.addr, l})
	}
	changes = append(changes, b.remoteLivesLocked(now)...)
	subs := make([]func(string, registry.Live), 0, len(b.subs))
	for _, fn := range b.subs {
		subs = append(subs, fn)
	}
	b.mu.Unlock()
	for _, c := range changes {
		for _, fn := range subs {
			fn(c.addr, c.l)
		}
	}
}

// liveOf is one agent's live state. Callers hold mu.
func (b *Broker) liveOf(a *agent, now time.Time) registry.Live {
	st, why := a.m.State(now), a.m.Reason(now)
	if (a.spawning || a.waiting) && st == state.Stopped {
		st, why = state.Starting, state.ReasonNone
	}
	var startErr string
	if f := a.startBlocked(); f != nil && st == state.Stopped && !a.spawning {
		st, why, startErr = state.Error, f.reason, f.msg // a start that waits for a fix
	}
	if (a.launchErr != "" || a.launchExit != "") && startErr == "" && !a.spawning && !a.stoppedByUser && !a.relaunch {
		switch {
		case st == state.Stopped: // its harness died at launch: nothing starts it until asked
			st, why, startErr = state.Error, state.ReasonStartFailed, "the harness exited at launch"
			if a.launchErr != "" {
				startErr += ": " + a.launchErr
			} else {
				startErr += a.launchExit + ", and its window shows nothing"
			}
			if a.loginRefused() {
				why = state.ReasonLoginRefused
			}
		case st == state.Error && why == state.ReasonStartTimeout:
			startErr = "no SessionStart; its window shows: " + a.launchErr
		}
	}
	if f := a.startFail; f != nil && !f.permanent && st == state.Stopped && why == state.ReasonNone && !a.spawning && !a.stoppedByUser {
		startErr = f.msg // it's tried again by itself
	}
	if a.cutShort && st == state.Stopped && !a.stoppedByUser && !a.relaunch {
		st, why, startErr = state.Error, state.ReasonStartFailed, cutShort
	}
	if st == state.Stopped && why == state.ReasonNone && a.ended && !a.stoppedByUser {
		why = state.ReasonEnded
	}
	if st == state.Error && why == state.ReasonNone && startErr == "" {
		startErr = a.harnessErr
	}
	if a.atSignIn && a.block.ID != "" && !a.spawning && (st == state.Starting || st == state.Error && why == state.ReasonStartTimeout) {
		st, why, startErr = state.Blocked, state.ReasonSignIn, "" // up, and waiting for the user to sign in
	}
	if a.asks && a.block.ID != "" && !a.spawning && (st == state.Starting || st == state.Error && why == state.ReasonStartTimeout) {
		st, why, startErr = state.Blocked, state.ReasonAsks, "" // up, and waiting for the user's answer
	}
	if st == state.Blocked && why == state.ReasonNone && !a.atSignIn && !a.ownLogin && a.m.OSCKind() == "auth" {
		why = state.ReasonLoginRefused
	}
	in := a.inbox()
	if a.menu && st == state.Blocked && why == state.ReasonNone && in.Total() == 0 {
		st = state.Idle // in a menu of yours, which is no news until a task waits for it to close
	}
	awaits := 0
	if st == state.Idle && why == state.ReasonNone {
		if awaits = b.awaits(a); awaits > 0 {
			st, why = state.Waiting, state.ReasonSubagents // theirs to go on with, and then its own
		}
	}
	l := registry.Live{State: st, StateReason: why, Inbox: in, StartError: startErr, OwnLogin: a.ownLogin && st != state.Stopped, Awaits: awaits, Silent: b.silence(a, st, now), Reserved: a.reserved}
	if st != state.Stopped {
		l.SignIn, l.LoginEnded = a.signIn, a.loginEnded
	}
	if stale, known := a.stale(); st != state.Stopped && known {
		l.Stale = &stale
		if stale {
			l.Update, l.Changes, l.NewVM = a.update(), a.changes(), a.newVM()
		}
	}
	if a.want != nil {
		if l.Held = a.want.Held; len(l.Held) > 0 {
			l.As = &registry.RunsAs{Harness: a.want.Harness, Model: a.want.Model}
		}
	}
	if t := b.tasks[a.current]; t != nil && t.open() {
		id, tr := t.ID, t.Trace
		l.Task, l.Trace = &id, &tr
	}
	l.Worker = b.workerLive(a)
	return l
}

func sameLive(a, b registry.Live) bool {
	eq := func(x, y *string) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	eqb := func(x, y *bool) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	return a.State == b.State && a.StateReason == b.StateReason && a.Awaits == b.Awaits && (a.Silent == nil) == (b.Silent == nil) && slices.EqualFunc(a.Reserved, b.Reserved, sameReserved) && a.StartError == b.StartError && a.OwnLogin == b.OwnLogin && a.SignIn == b.SignIn && a.LoginEnded == b.LoginEnded && eqb(a.Stale, b.Stale) && a.Update == b.Update && slices.Equal(a.Held, b.Held) && (a.As == nil) == (b.As == nil) && (a.As == nil || *a.As == *b.As) &&
		*a.Inbox == *b.Inbox && eq(a.Task, b.Task) && eq(a.Trace, b.Trace) && workerSame(a.Worker, b.Worker)
}

func vmName(s *spec.Spec) string { return s.VMName() }

// HarnessVersions are the harnesses this machine's agents have, each with
// the versions that run now, and their plugins (harness.PluginOf) with theirs.
func (b *Broker) HarnessVersions() map[string][]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string][]string{}
	for _, a := range b.agentList() {
		if a.want != nil && !a.removed {
			out[a.want.Harness] = append(out[a.want.Harness], []string{}...)
		}
		if a.spawned != nil && a.block.ID != "" && a.spawned.Version != "" {
			out[a.spawned.Harness] = append(out[a.spawned.Harness], a.spawned.Version)
		}
		if a.spec != nil && a.block.ID != "" && a.spec.Script != "" {
			out[harnesses.PluginOf(a.spec.Harness)] = append(out[harnesses.PluginOf(a.spec.Harness)], a.spec.Script)
		}
		if a.spawning && a.want != nil && a.script != "" {
			out[harnesses.PluginOf(a.want.Harness)] = append(out[harnesses.PluginOf(a.want.Harness)], a.script)
		}
		if a.spawning && a.spec != nil && a.version != "" {
			out[a.spec.Harness] = append(out[a.spec.Harness], a.version)
		}
	}
	return out
}

// HarnessesOfAgents are the harnesses that the user's agents have: this
// machine's, and those of the machines it dials, as they last said.
func (b *Broker) HarnessesOfAgents() []string {
	all := map[string]bool{}
	for name := range b.HarnessVersions() {
		if _, plugin := harnesses.IsPlugin(name); !plugin {
			all[name] = true
		}
	}
	mesh := b.Mesh()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.rs != nil {
		for host, cards := range b.rs.cards {
			if h := mesh.Host(host); h == nil || h.URL == "" {
				continue
			}
			for _, c := range cards {
				if c.Harness != "" {
					all[c.Harness] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(all))
}

// RunsVMs reports whether an agent of this machine's runs in a microVM, or
// would.
func (b *Broker) RunsVMs() bool { return b.runs(b.inVM) }

// RunsGVisor is RunsVMs for a gVisor sandbox.
func (b *Broker) RunsGVisor() bool {
	return b.runs(func(s *spec.Spec) bool { return b.isolationOf(s) == spec.IsolationGVisor })
}

func (b *Broker) runs(in func(*spec.Spec) bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.ContainsFunc(b.agentList(), func(a *agent) bool { return a.want != nil && !a.removed && in(a.want) })
}

// RunsContainers reports whether an agent of this machine's runs in a dev
// container, or would.
func (b *Broker) RunsContainers() bool { return b.runs(b.inContainer) }

// planEnv is the spec.Env every plan of this broker's starts from.
func (b *Broker) planEnv() spec.Env {
	own := func(h string) bool { return b.cfg.OwnLogin == nil || b.cfg.OwnLogin(h) }
	return spec.Env{Dir: b.cfg.Dir, TZ: b.cfg.TZ, Isolation: b.cfg.Isolation, HostExe: b.cfg.HostExe, UserHome: b.cfg.UserHome, OwnLoginOf: own, HostLogins: b.cfg.HostLogins, Container: b.cfg.ContainerEnv, GVisor: b.cfg.GVisorEnv}
}

// unisolated reports whether s runs on the host, as the user: its own
// isolation: none, or a machine with no sandbox.
func (b *Broker) unisolated(s *spec.Spec) bool {
	if s == nil {
		return false
	}
	iso, err := s.IsolationOn(b.planEnv())
	return err == nil && iso == spec.IsolationNone
}

// isolationOf is s's isolation on this machine: spec.IsolationNone,
// spec.IsolationContainer, or "" for its VM.
func (b *Broker) isolationOf(s *spec.Spec) string {
	if s == nil {
		return ""
	}
	switch iso, err := s.IsolationOn(b.planEnv()); {
	case err != nil:
		return ""
	case iso == spec.IsolationNone, iso == spec.IsolationContainer, iso == spec.IsolationGVisor:
		return iso
	}
	return ""
}

// inVM reports whether s runs in a microVM.
func (b *Broker) inVM(s *spec.Spec) bool {
	iso, err := s.IsolationOn(b.planEnv())
	return err == nil && iso != spec.IsolationNone && iso != spec.IsolationContainer && iso != spec.IsolationGVisor
}

// IsolationOf is isolationOf, for the daemon.
func (b *Broker) IsolationOf(s *spec.Spec) string { return b.isolationOf(s) }

// inContainer reports whether s runs in a dev container.
func (b *Broker) inContainer(s *spec.Spec) bool { return b.isolationOf(s) == spec.IsolationContainer }

// vmOf is the driver that runs s: the host itself for an unisolated agent,
// the container engine for a dev container's.
func (b *Broker) vmOf(s *spec.Spec) driver.VM {
	switch {
	case b.unisolated(s):
		return hostdrv.VM{}
	case b.inContainer(s) && b.cfg.Container != nil:
		return b.cfg.Container
	case b.isolationOf(s) == spec.IsolationGVisor && b.cfg.GVisor != nil:
		return b.cfg.GVisor
	}
	if s != nil {
		// Its isolation can't run here (a dev container with no engine):
		// then nothing of it is here either, so it isn't the VM driver's.
		if _, err := s.IsolationOn(b.planEnv()); err != nil {
			return cantRun{err}
		}
		if s.Isolation == spec.IsolationContainer && b.cfg.Container == nil {
			return cantRun{spec.ErrNoContainers}
		}
	}
	return b.cfg.VM
}

// cantRun drives an agent whose isolation can't run on this machine:
// nothing of it exists here, so stopping or deleting it succeeds, and
// starting it says why.
type cantRun struct{ why error }

func (c cantRun) Machine(_ context.Context, name string) (driver.Machine, error) {
	return driver.Machine{Name: name}, nil
}
func (c cantRun) Create(context.Context, []string) error       { return c.why }
func (c cantRun) Start(context.Context, string) error          { return c.why }
func (c cantRun) Stop(context.Context, string) error           { return nil }
func (c cantRun) Delete(context.Context, string) error         { return nil }
func (c cantRun) Exec(context.Context, string, []string) error { return c.why }

// templatesOf builds p's template.
func (b *Broker) templatesOf(p *spec.Plan) driver.Templates {
	if p.Isolation == spec.IsolationContainer && b.cfg.ContainerTemplates != nil {
		return b.cfg.ContainerTemplates
	}
	if p.Isolation == spec.IsolationGVisor && b.cfg.GVisorTemplates != nil {
		return b.cfg.GVisorTemplates
	}
	return b.cfg.Templates
}

// shellExec is how a window runs argv for s (no argv: a login shell): in
// its VM or container, or on the host in its folder.
func (b *Broker) shellExec(s *spec.Spec, vm, tz, workdir string, argv []string) []string {
	if b.inContainer(s) && b.cfg.ContainerEnv != nil {
		return spec.ContainerExec(b.cfg.ContainerEnv.Engine, vm, tz, workdir, argv)
	}
	if b.isolationOf(s) == spec.IsolationGVisor && b.cfg.GVisorEnv != nil {
		return spec.GVisorExec(b.cfg.GVisorEnv, vm, tz, workdir, argv)
	}
	return spec.ShellExec(s, b.isolationOf(s), vm, tz, workdir, argv)
}

// tabExec is shellExec for a window's command: one a person or an agent
// gave runs in the account's login shell where the window runs, printed
// first (spec.LoginCommand; on this machine spec.HostTab, which knows
// Windows); agentyard's own (w.Raw) runs as it is.
func (b *Broker) tabExec(s *spec.Spec, vm, tz, workdir string, w WindowSpec) []string {
	switch {
	case w.Raw || len(w.Command) == 0:
		return b.shellExec(s, vm, tz, workdir, w.Command)
	case b.isolationOf(s) == spec.IsolationNone:
		return spec.HostTab(s.Path, w.Command)
	}
	return b.shellExec(s, vm, tz, workdir, spec.LoginCommand(w.Command))
}

// startTab is tabExec for an agent with start commands, of its latest
// settings: whatever the tab runs, its shell runs them first. One of an
// in-VM Rex server is there already.
func (b *Broker) startTab(s *spec.Spec, vm, tz, dir string, w WindowSpec) []string {
	argv, onHost := w.Command, ""
	if w.Note != "" {
		argv = nil // Command says it otherwise
	}
	if b.unisolated(s) {
		onHost = firstOf(dir, s.Path)
	}
	argv = s.StartTab(b.planEnv(), onHost, w.Note, argv)
	if onHost != "" || s.RexInVM() {
		return argv
	}
	return b.shellExec(s, vm, tz, firstOf(dir, s.Workdir()), argv)
}

// harnessOf renders p's harness config.
func (b *Broker) harnessOf(p *spec.Plan) driver.Harness {
	if (p.Isolation == spec.IsolationContainer || p.Isolation == spec.IsolationGVisor) && b.cfg.ContainerHarness != nil {
		return b.cfg.ContainerHarness
	}
	if p.Isolation != spec.IsolationNone {
		return b.cfg.Harness
	}
	if b.cfg.HostHarness != nil {
		return b.cfg.HostHarness
	}
	return hostdrv.Harness{}
}

// planEnvWith is planEnv with set's changes.
func (b *Broker) planEnvWith(set func(*spec.Env)) spec.Env {
	e := b.planEnv()
	set(&e)
	return e
}
