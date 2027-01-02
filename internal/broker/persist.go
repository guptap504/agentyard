package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// Store keeps the broker's state across restarts (PLAN "Broker rules":
// tasks, traces, id counters and block ids live in the audit database).
// Put must not block on I/O: the broker calls it under its lock. A nil
// value deletes the key.
type Store interface {
	Put(key string, value []byte)
	Load(prefix string) (map[string][]byte, error)
	// Flush returns once what was Put is written, or can't be for now.
	Flush()
}

// Keys.
const (
	keyCounters = "broker/counters"
	keyTask     = "broker/task/"
	keyAgent    = "broker/agent/"
	keyPaused   = "broker/paused"
)

type countersRecord struct {
	Task  int `json:"task"`
	Trace int `json:"trace"`
}

// taskRecord is a Task as stored.
type taskRecord struct {
	ID           string          `json:"id"`
	From         string          `json:"from"`
	To           string          `json:"to"`
	Message      string          `json:"message"`
	Trace        string          `json:"trace"`
	Hop          int             `json:"hop"`
	Status       string          `json:"status"`
	Summary      string          `json:"summary,omitempty"`
	Artifacts    *wire.Artifacts `json:"artifacts,omitempty"`
	Error        string          `json:"error,omitempty"`
	Created      time.Time       `json:"created"`
	Updated      time.Time       `json:"updated"`
	ToolUseID    string          `json:"tool_use_id,omitempty"`
	Checkpoint   string          `json:"checkpoint,omitempty"`
	Checkpointed bool            `json:"checkpointed,omitempty"`
	Reminded     bool            `json:"reminded,omitempty"`
	Turns        int             `json:"turns,omitempty"`
	Approved     bool            `json:"approved,omitempty"`
	ReplyVia     string          `json:"reply_via,omitempty"`
	Seen         bool            `json:"seen,omitempty"`
	Read         bool            `json:"read,omitempty"`
	RemoteHost   string          `json:"remote_host,omitempty"`
	RemoteID     string          `json:"remote_id,omitempty"`
	RemoteDone   bool            `json:"remote_done,omitempty"`
	Admin        *AdminRequest   `json:"admin,omitempty"`
	CheckBy      string          `json:"check_by,omitempty"`
	Check        string          `json:"check,omitempty"`
	CheckNote    string          `json:"check_note,omitempty"`
	Round        int             `json:"round,omitempty"`
	Checked      string          `json:"checked,omitempty"`  // with spaces between: records are compared
	CheckOf      string          `json:"check_of,omitempty"` // as Checked
}

// agentRecord is what an agent needs after a restart: its Rex block (with
// the server instance it was launched under) and its current task.
type agentRecord struct {
	Block driver.Block `json:"block"`
	// Server is the Rex server (rex -S address) the block is on, but under
	// rex: vm: Servers.Own, or another server's for a block an older daemon
	// started there. A record from before agentyard had its own server has
	// none (Servers.Unrecorded: your default server).
	Server        string `json:"server,omitempty"`
	Current       string `json:"current,omitempty"`
	StoppedByUser bool   `json:"stopped_by_user,omitempty"`
	Starting      bool   `json:"starting,omitempty"` // a start was under way
	Again         bool   `json:"again,omitempty"`    // it's the second, after one that was cut short
	// Back: it isn't up, but is to be started: it waited its turn, or for a
	// failed start's next try, or the daemon ended in order while starting it.
	Back bool `json:"back,omitempty"`
	// Under is the instance of the daemon's Rex server it ran under, as the
	// daemon ended or just before (comeback.go).
	Under string `json:"under,omitempty"`
	// What the running instance was started from: its plan's fingerprint
	// (stale detection), its spec (to say what changed), and its
	// agentyard.create label (the startup sweep: only VMs this home made).
	Print   string       `json:"print,omitempty"`
	Spawned *specSummary `json:"spawned,omitempty"`
	Create  string       `json:"create,omitempty"`
	Offers  []string     `json:"offers,omitempty"` // the tools its session has
	Made    *madeFor     `json:"made,omitempty"`   // the host logins it can be given
	// Isolation is what that instance runs in: mesh.yaml may say another
	// since, and its sandbox still has to go.
	Isolation string `json:"isolation,omitempty"`
	// As is what it runs as, kept while it runs: mesh.yaml may not have it
	// by the next start of the daemon (removed, or renamed), and it runs
	// until it's stopped all the same.
	As *runsAs `json:"as,omitempty"`
	// The other tabs in its session (tabs.go), and under rex: vm the agent
	// block a VM stop cut off, closed at the next start.
	Tabs   map[string]string `json:"tabs,omitempty"`
	Opened map[string]string `json:"opened,omitempty"`  // which of them an agent opened, and who
	TabCmd map[string]string `json:"tab_cmd,omitempty"` // what they were opened to run
	// SavedTabs is its session's tabs as they last were while it ran,
	// reopened at its next start (savedtabs.go).
	SavedTabs *savedTabs    `json:"saved_tabs,omitempty"`
	CutOff    *driver.Block `json:"cut_off,omitempty"`
	// idle_timeout: started for a message, and touched by a person since.
	ForMessage bool `json:"for_message,omitempty"`
	Touched    bool `json:"touched,omitempty"`
	// Reserved are the files it's changing (files.go).
	Reserved []registry.Reserved `json:"reserved,omitempty"`
	// Worker: an ephemeral project's worker (worker.go).
	Worker *workerRecord `json:"worker,omitempty"`
	// ApprovedRepo is its repo spec as the user approved it (repohold.go);
	// DeniedRepo what they said no to.
	ApprovedRepo *repoOK `json:"approved_repo,omitempty"`
	DeniedRepo   *repoNo `json:"denied_repo,omitempty"`
	// Conversation is where its conversation is, for a start that can't just
	// continue the last one.
	Conversation *hn.Conversation `json:"conversation,omitempty"`
	// Last is what its hooks said last, taken out as the next daemon starts
	// (takeLast).
	// Close alone writes it: a daemon that was killed leaves none, as it may
	// have heard more than it wrote. For a harness known by its hooks alone
	// it's written before each hook is answered (keepLast).
	Last *state.Last `json:"last,omitempty"`
}

// runsAs is what's needed of a running agent's spec to follow and stop it,
// never to start it again.
type runsAs struct {
	Name        string             `json:"name"`
	Sub         string             `json:"sub,omitempty"`
	VMPrefix    string             `json:"vm_prefix,omitempty"`
	Kind        spec.Kind          `json:"kind"`
	Path        string             `json:"path,omitempty"`
	Harness     string             `json:"harness"`
	Script      string             `json:"script,omitempty"`
	Model       string             `json:"model,omitempty"`
	Permissions config.Permissions `json:"permissions"`
	Session     string             `json:"session,omitempty"`
	Rex         string             `json:"rex,omitempty"`
	Tabs        string             `json:"tabs,omitempty"`
	Lifecycle   string             `json:"lifecycle,omitempty"`
}

func runsAsOf(s *spec.Spec) *runsAs {
	return &runsAs{Name: s.Name, Sub: s.Sub, VMPrefix: s.VMPrefix, Kind: s.Kind, Path: s.Path, Harness: s.Harness, Script: s.Script, Model: s.Model, Permissions: s.Permissions,
		Session: s.Session, Rex: s.Rex, Tabs: s.Tabs, Lifecycle: s.Lifecycle}
}

// restoreRemoved makes the agents that ran when the daemon ended and that
// mesh.yaml has no more: they run until they're stopped, and their sandbox
// goes then, as if the daemon had never restarted. Callers hold mu.
func (b *Broker) restoreRemoved(recs map[string]agentRecord) {
	for addr, r := range recs {
		x := r.As
		if x == nil || r.Block.ID == "" || r.Worker != nil || b.agents[addr] != nil {
			continue
		}
		s := &spec.Spec{Name: x.Name, Sub: x.Sub, VMPrefix: x.VMPrefix, Kind: x.Kind, Path: x.Path, Harness: x.Harness, Script: x.Script, Model: x.Model, Permissions: x.Permissions,
			Session: x.Session, Rex: x.Rex, Tabs: x.Tabs, Lifecycle: x.Lifecycle, Isolation: r.Isolation}
		if s.Address() != addr {
			continue
		}
		if s.Sub != "" {
			main := *s
			main.Sub, s.Main = "", &main
		}
		b.agents[addr] = &agent{addr: addr, spec: s, want: s, m: state.New(), tabs: map[string]string{}, removed: true}
	}
}

// pausedRecord is what agentyard pause holds.
type pausedRecord struct {
	All    bool     `json:"all"`
	Traces []string `json:"traces"`
}

func (t *Task) record() taskRecord {
	return taskRecord{
		ID: t.ID, From: t.From, To: t.To, Message: t.Message, Trace: t.Trace, Hop: t.Hop, Status: t.Status,
		Summary: t.Summary, Artifacts: t.Artifact, Error: t.Error, Created: t.Created, Updated: t.Updated,
		ToolUseID: t.ToolUseID, Checkpoint: t.Checkpoint, Checkpointed: t.checkpointed, Reminded: t.reminded, Turns: t.Turns,
		Approved: t.approved, ReplyVia: t.ReplyVia, Seen: t.seen, Read: t.read,
		RemoteHost: t.RemoteHost, RemoteID: t.RemoteID, RemoteDone: t.remoteDone, Admin: t.Admin,
		CheckBy: t.checkBy, Check: t.check, CheckNote: t.checkNote, Round: t.round, Checked: strings.Join(t.checked, " "), CheckOf: strings.Join(t.checkOf, " "),
	}
}

func (r taskRecord) task() *Task {
	return &Task{
		ID: r.ID, From: r.From, To: r.To, Message: r.Message, Trace: r.Trace, Hop: r.Hop, Status: r.Status,
		Summary: r.Summary, Artifact: r.Artifacts, Error: r.Error, Created: r.Created, Updated: r.Updated,
		ToolUseID: r.ToolUseID, Checkpoint: r.Checkpoint, checkpointed: r.Checkpointed, reminded: r.Reminded, Turns: r.Turns,
		approved: r.Approved, ReplyVia: r.ReplyVia, seen: r.Seen, read: r.Read, done: make(chan struct{}),
		RemoteHost: r.RemoteHost, RemoteID: r.RemoteID, remoteDone: r.RemoteDone, nudge: make(chan struct{}, 1),
		Admin: r.Admin, checkBy: r.CheckBy, check: r.Check, checkNote: r.CheckNote, round: r.Round, checked: strings.Fields(r.Checked), checkOf: strings.Fields(r.CheckOf),
	}
}

// putLocked writes v under key, unless that's what is there. Callers hold mu.
func (b *Broker) putLocked(key string, v any) {
	raw, err := json.Marshal(v)
	if err != nil || b.saved[key] == string(raw) {
		return
	}
	b.saved[key] = string(raw)
	b.cfg.Store.Put(key, raw)
}

// persistLocked writes whatever changed since the last call to the Store.
// Marshalling happens here, under the lock; the Store queues the writes.
// Callers hold mu.
func (b *Broker) persistLocked() {
	if b.cfg.Store == nil {
		return
	}
	// Counters first: an id is never reused, even if the task's row is lost.
	b.putLocked(keyCounters, countersRecord{Task: b.nTask, Trace: b.nTrace})
	b.putLocked(keyPaused, pausedRecord{All: b.pausedAll, Traces: b.pausedList()})
	for _, t := range b.tasks {
		if r := t.record(); b.savedTasks[t.ID] != r { // most haven't changed, of what may be thousands
			b.savedTasks[t.ID] = r
			b.putLocked(keyTask+t.ID, r)
		}
	}
	for _, a := range b.agents {
		b.putLocked(keyAgent+a.addr, b.recordLocked(a))
	}
}

// recordLocked is a's record as it stands. Callers hold mu.
func (b *Broker) recordLocked(a *agent) agentRecord {
	if rec, ok := b.unmatched[a.addr]; ok { // a knows nothing of its window yet
		if statusOf(a.spec).HooksOnly() {
			if last := a.m.Last(true); last != nil {
				rec.Last = last
			}
		}
		rec.Reserved = a.reserved
		return rec
	}
	rec := agentRecord{Block: a.block, Server: b.serverOfLocked(a), Current: a.current, StoppedByUser: a.stoppedByUser, Starting: a.spawning || a.cutShort, Again: a.secondTry, Under: b.ranUnder(a), Print: a.spawnPrint, Spawned: a.spawned, Create: a.createdAs, Offers: a.offers, Made: a.made, Isolation: a.ranIn, Tabs: a.tabs, Opened: a.opened, TabCmd: a.tabCmd, SavedTabs: a.saved,
		ForMessage: a.forMessage, Touched: a.touched, ApprovedRepo: a.okRepo, DeniedRepo: a.deniedRepo, Reserved: a.reserved}
	if a.worker == nil && !a.stoppedByUser {
		rec.Back = a.relaunch && !a.spawning || a.spawning && b.closed && (a.cancelSpawn == "" || a.cancelSpawn == cancelRestart || a.cancelSpawn == cancelUp)
	}
	if a.cutOff.ID != "" {
		cut := a.cutOff
		rec.CutOff = &cut
	}
	if a.conv != (hn.Conversation{}) {
		conv := a.conv
		rec.Conversation = &conv
	}
	if a.worker != nil {
		rec.Worker = a.worker.record()
	} else if a.block.ID != "" {
		rec.As = runsAsOf(a.spec)
	}
	if only := statusOf(a.spec).HooksOnly(); (b.closed || only) && a.block.ID != "" {
		rec.Last = a.m.Last(only)
	}
	return rec
}

// flushWait bounds how long a hook's answer waits for the database: the
// guest gives a hook up after 400 ms (guest.DefaultHookLimits).
const flushWait = 200 * time.Millisecond

// keepLast has what a's hooks say now written before the hook that said it
// is answered, for a harness that nothing else tells of (HooksOnly). A
// daemon that's killed then leaves the next one the truth: each hook was
// either written here, or not answered, and waits in the agent's spool
// (noHookMissed). was is the machine's Last before the hook. It returns what
// to call without the lock. Callers hold mu.
func (b *Broker) keepLast(a *agent, was *state.Last) (written func()) {
	only := statusOf(a.spec).HooksOnly()
	if b.cfg.Store == nil || !only || a.m.Last(only).Same(was) {
		return func() {}
	}
	b.putLocked(keyAgent+a.addr, b.recordLocked(a))
	return func() {
		done := make(chan struct{})
		go func() { b.cfg.Store.Flush(); close(done) }()
		select {
		case <-done:
		case <-time.After(flushWait): // the disk is full, or the database held
		}
	}
}

// recall takes in what the last daemon left, once. It comes before any agent
// can say a word: a hook or a task that did would be written over it.
func (b *Broker) recall() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.recs != nil {
		return nil
	}
	recs, err := b.load()
	if err != nil {
		return fmt.Errorf("broker: loading state: %w", err)
	}
	b.restoreWorkers(recs)
	b.restoreRemoved(recs)
	b.recs, b.unmatched = recs, maps.Clone(recs)
	b.takeLast(recs)
	for addr, r := range recs {
		if a := b.agents[addr]; a != nil {
			a.reserved = r.Reserved
		}
	}
	return nil
}

// load reads the persisted tasks, counters and agent records. Callers hold
// mu; Store.Load is the only blocking call, made before anything else runs.
func (b *Broker) load() (map[string]agentRecord, error) {
	recs := map[string]agentRecord{}
	if b.cfg.Store == nil {
		return recs, nil
	}
	rows, err := b.cfg.Store.Load("broker/")
	if err != nil {
		return nil, err
	}
	for k, v := range rows {
		b.saved[k] = string(v)
		switch {
		case k == keyCounters:
			var c countersRecord
			if err := json.Unmarshal(v, &c); err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			b.nTask, b.nTrace = max(b.nTask, c.Task), max(b.nTrace, c.Trace)
		case k == keyPaused:
			var p pausedRecord
			if err := json.Unmarshal(v, &p); err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			b.pausedAll = p.All
			for _, tr := range p.Traces {
				b.pausedTraces[tr] = true
			}
		case strings.HasPrefix(k, keyTask):
			if len(v) == 0 {
				continue
			}
			var r taskRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			t := r.task()
			if t.Admin != nil && t.Status == wire.TaskWorking {
				// Approved, and cut off by the restart: it may or may not
				// have happened, so its orchestrator checks.
				t.Status, t.Error = wire.TaskFailed, "agentyard restarted while doing it: check with agentyard_status whether it happened"
			}
			b.tasks[t.ID] = t
			b.traces[t.Trace]++
			b.nTask = max(b.nTask, taskNum(t.ID))
			var tr int
			fmt.Sscanf(t.Trace, "tr-%d", &tr)
			b.nTrace = max(b.nTrace, tr)
		case strings.HasPrefix(k, keyAgent):
			var r agentRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			recs[strings.TrimPrefix(k, keyAgent)] = r
		}
	}
	return recs, nil
}

// takeLast takes the agents' last states out of the store: they hold for
// this start only, as this daemon may be killed having heard more. Not
// where each hook is written as it comes (keepLast): what's there is true
// until the next, so a daemon killed as it starts leaves it to the one
// after. Callers hold mu.
func (b *Broker) takeLast(recs map[string]agentRecord) {
	for addr, r := range recs {
		if a := b.agents[addr]; r.Last == nil || a != nil && statusOf(a.spec).HooksOnly() {
			continue
		}
		r.Last = nil // in the store; recs keeps it
		b.unmatched[addr] = r
		b.putLocked(keyAgent+addr, r)
	}
}

// noHookMissed reports whether the agent's hooks all reached a daemon: one
// that doesn't goes to the spool in its state dir, and that's empty. The
// first hook makes the file.
func (b *Broker) noHookMissed(a *agent) bool {
	spool := filepath.Join(a.spec.StateDir(b.cfg.Dir), wire.SpoolName)
	fi, err := os.Lstat(spool)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != 0 {
		return false
	}
	late, err := os.ReadDir(spool + wire.SpoolLate)
	return (err == nil || errors.Is(err, fs.ErrNotExist)) && len(late) == 0
}

// missedWithin is when the hooks that no daemon took are looked for again:
// longer than one tries.
const missedWithin = 5 * time.Second

// hearMissed has an agent that was just adopted be in the state that its
// missed hooks say, such as that of its start: they come by themselves only
// with its next one, which may be when somebody types to it. They stay where
// they are, and come then too. It reports whether there were any.
func (b *Broker) hearMissed(a *agent) bool {
	spool := filepath.Join(a.spec.StateDir(b.cfg.Dir), wire.SpoolName)
	files := []string{spool}
	late, _ := os.ReadDir(spool + wire.SpoolLate) // by name: the oldest first
	for _, f := range late {
		if strings.HasSuffix(f.Name(), ".jsonl") {
			files = append(files, filepath.Join(spool+wire.SpoolLate, f.Name()))
		}
	}
	var evs []hn.Event
	for _, f := range files {
		if fi, err := os.Lstat(f); err != nil || !fi.Mode().IsRegular() || fi.Size() > maxMissed {
			continue
		}
		text, _ := os.ReadFile(f)
		for line := range bytes.Lines(text) {
			var p wire.HookParams
			switch err := json.Unmarshal(line, &p); {
			case err != nil:
			case len(p.Events) == 0:
				evs = append(evs, hn.OldDialect(p.Event, p.Input)...)
			default:
				evs = append(evs, p.Events...)
			}
		}
	}
	evs = slices.DeleteFunc(evs, func(e hn.Event) bool { return e.Kind == hn.SessionEnd }) // it runs
	if len(evs) == 0 {
		return false
	}
	b.mu.Lock()
	now := b.clk.Now()
	for _, e := range evs {
		a.m.Apply(state.Event{Event: e, At: now})
	}
	st := a.m.State(now)
	b.note(a.addr, progress.OpRecover, progress.StepRecover, "its hooks that no daemon took say "+string(st), map[string]any{"state": st, "hooks": len(evs)})
	b.mu.Unlock()
	b.kick(a)
	return true
}

// maxMissed is more than a guest keeps of them.
const maxMissed = 16 << 20

// machineTimeout is how long a sandbox may take to be found while the daemon
// starts, which answers nobody until every agent is matched.
var machineTimeout = 5 * time.Second

// machineAtStart is s's sandbox as its driver tells it. A driver that hung
// for one agent isn't asked for the next. Called without the lock, by Start.
func (b *Broker) machineAtStart(s *spec.Spec) (driver.Machine, error) {
	vm := b.vmOf(s)
	if b.hung[vm] {
		return driver.Machine{}, errSandboxHangs
	}
	ctx, cancel := context.WithTimeout(b.ctx, machineTimeout)
	defer cancel()
	m, err := vm.Machine(ctx, vmName(s))
	if err != nil && ctx.Err() != nil && b.ctx.Err() == nil {
		if b.hung == nil {
			b.hung = map[driver.VM]bool{}
		}
		b.hung[vm] = true
		return m, errSandboxHangs
	}
	return m, err
}

var errSandboxHangs = errors.New("what runs its sandbox doesn't answer")

// reconcile matches one agent's persisted record with what's running now.
// Called without the lock.
//   - its block is from an older Rex instance (Rex restarted): the block is
//     a plain shell now; close it and relaunch with --continue.
//   - its block is alive under this instance: adopt it and follow its
//     session; the agent is what its last hook said, if the daemon before
//     ended in order and no hook came since, else unknown (broker_restart)
//     until its status or a hook says.
//   - it had a block that's gone (exited, closed, or its VM stopped) while
//     the daemon was down and Rex wasn't: stopped, as if a person stopped it ("Stops and
//     restarts"). The task it was working on fails back; nothing restarts
//     it except a new task.
//   - it ran until the computer or the Rex server went down, or it was
//     still to be started: started again, in its turn (comeback.go).
//   - no block: stopped.
//
// A stopped agent's VM that still runs is stopped (the startup sweep), but
// only if it's labelled as this home's: agentyard.agent is the agent and
// agentyard.create is one this home made (the create args hold the home's
// paths, so another home's VM never matches).
func (b *Broker) reconcile(a *agent, rec agentRecord, instance string) error {
	ctx := b.ctx
	blk := rec.Block
	m, err := b.machineAtStart(a.spec)
	if err != nil {
		if _, perr := spec.PlanSpawn(a.spec, b.planEnv()); perr != nil {
			// It can't run here (no engine, a blocked sandbox), so it has no
			// machine: it's stopped, and its start says why.
			b.note(a.addr, progress.OpRecover, progress.StepRecover, "it can't run on this machine, so it's stopped: "+perr.Error(), nil)
			m = driver.Machine{Name: vmName(a.spec)}
		} else {
			// What runs sandboxes is broken or hangs. That's no reason to
			// keep every agent from running: Rex knows whether this one's
			// window is there, and nothing is swept without its labels.
			b.note(a.addr, progress.OpRecover, progress.StepRecover, "can't tell whether its sandbox runs, so only its window counts: "+err.Error(), nil)
			m = driver.Machine{Name: vmName(a.spec), Exists: blk.ID != "", Running: blk.ID != ""}
		}
	}
	if b.unisolated(a.spec) {
		// No VM: the host always "runs", so only a recorded block says the
		// agent might, and nothing is swept.
		m = driver.Machine{Name: m.Name, Exists: blk.ID != "", Running: blk.ID != ""}
	}
	how := "stopped"
	rex := b.cfg.Rex
	// The Rex server it ran under is gone, and with it all that ran: most
	// often the computer was restarted. A record from before there was Under
	// has its block's instance, if that was on the daemon's server.
	under := rec.Under
	if _, other := b.otherServer(rec); under == "" && !other && !a.spec.RexInVM() {
		under = blk.Instance
	}
	wentDown := under != "" && instance != "" && under != instance
	vmDown := false // rex: vm: the VM runs, but its Rex server doesn't answer
	// Its block may be on another server than the daemon's (an older
	// agentyard's: elsewhere.go); otherDown: that server doesn't answer.
	var other driver.Rex
	otherAddr, otherDown := "", false
	if blk.ID != "" && !a.spec.RexInVM() {
		if addr, ok := b.otherServer(rec); ok {
			other, otherAddr = b.cfg.Servers.Dial(addr), addr
			if inst, ierr := other.Instance(ctx); ierr == nil {
				rex, instance = other, inst
			} else {
				otherDown = true
			}
		}
	}
	if a.spec.RexInVM() && m.Running && b.cfg.VMRex != nil {
		// Its session lives on the VM's own server.
		r := b.cfg.VMRex(spec.RexServerAddr(b.cfg.Dir, a.spec.Name))
		if inst, ierr := r.Instance(ctx); ierr == nil {
			rex, instance = r, inst
			b.mu.Lock()
			a.vmRex = r
			b.mu.Unlock()
		} else {
			vmDown = true
		}
	}
	switch {
	case !m.Running && blk.ID != "":
		how = "vanished"
	case !m.Running:
	case vmDown && blk.ID != "":
		how = "vanished"
	case vmDown:
	case otherDown:
		how = "vanished" // its server is gone, and the harness with it
	case blk.ID == "" && b.cfg.Store == nil:
		how = "unknown" // no record to go by: wait for a hook, as before persistence
	case blk.ID == "":
	case blk.Instance != "" && instance != "" && blk.Instance != instance:
		how = "stale"
		if err := rex.CloseBlock(ctx, blk.SessionID, blk.ID); err != nil {
			b.mu.Lock()
			b.audit(audit.Entry{Kind: "rex_close_failed", Agent: a.addr, Detail: map[string]any{"block": blk.ID, "error": err.Error()}})
			b.mu.Unlock()
		}
	default:
		rex.Adopt(blk)
		c, err := rex.Capture(ctx, blk.ID)
		switch {
		case errors.Is(err, driver.ErrNoBlock):
			how = "vanished"
		case err != nil:
			return fmt.Errorf("broker: %s: capture %s: %w", a.addr, blk.ID, err)
		case !c.Exited:
			how = "adopted"
		default:
			how = "vanished"
		}
	}
	// A start that was cut short is made once more, and no more than that: it
	// may be what ended the daemon.
	cut := rec.Starting && !rec.Back && !rec.Again
	switch {
	case a.worker != nil || rec.StoppedByUser:
	case a.removed:
		if how == "stale" {
			how = "vanished" // it isn't started again
		}
	case how == "vanished" && wentDown, how == "stopped" && (rec.Back || cut || wentDown && !rec.Starting):
		how = "back"
		if blk.ID != "" && !a.spec.RexInVM() && !otherDown {
			_ = rex.CloseBlock(ctx, blk.SessionID, blk.ID) // a plain shell now, if it's there
		}
	}
	if how == "vanished" && a.worker != nil {
		// A worker's window went while the daemon was down: its task goes
		// on (P10), re-delivered with --continue in a new window.
		how = "stopped"
	}
	sweep := (how == "stopped" || how == "vanished") && m.Running && b.ours(a, m, rec)

	b.mu.Lock()
	delete(b.unmatched, a.addr)
	for _, o := range b.crew(a) { // one of its crew runs in it, or may: that one's turn is still to come
		sweep = sweep && o.block.ID == "" && b.unmatched[o.addr].Block.ID == ""
	}
	now := b.clk.Now()
	a.stoppedByUser, a.secondTry = rec.StoppedByUser, rec.Again
	a.spawnPrint, a.spawned, a.createdAs, a.offers, a.ranIn = rec.Print, rec.Spawned, rec.Create, rec.Offers, rec.Isolation
	a.made = rec.Made
	if sp := rec.Spawned; sp != nil && sp.Harness == a.spec.Harness && blk.ID != "" {
		run := *a.spec // it goes on with the plugin it was started with
		run.Script, a.script = sp.Script, sp.Script
		a.spec = &run
	}
	a.forMessage, a.touched = rec.ForMessage, rec.Touched
	maps.Copy(a.tabs, rec.Tabs)
	if len(rec.Opened) > 0 {
		if a.opened == nil {
			a.opened = map[string]string{}
		}
		maps.Copy(a.opened, rec.Opened)
	}
	if len(rec.TabCmd) > 0 {
		a.tabCmd = maps.Clone(rec.TabCmd)
	}
	a.saved = rec.SavedTabs
	if rec.Conversation != nil {
		a.conv = *rec.Conversation
	}
	if rec.CutOff != nil {
		a.cutOff = *rec.CutOff
	}
	if t := b.tasks[rec.Current]; t != nil && t.open() && t.To == a.addr {
		a.current = t.ID
	}
	switch how {
	case "adopted":
		if other != nil {
			a.otherRex, a.otherAddr = other, otherAddr
			b.note(a.addr, progress.OpRecover, progress.StepRecover, "adopted the running agent (block "+shortID(blk.ID)+") on "+serverName(otherAddr)+", where an older agentyard started it: it's followed there until it stops, and its next start is on agentyard's own Rex server", map[string]any{"block": blk.ID, "server": otherAddr})
		} else {
			b.note(a.addr, progress.OpRecover, progress.StepRecover, "adopted the running agent (block "+shortID(blk.ID)+")", map[string]any{"block": blk.ID})
		}
		a.block, a.used, a.heard = blk, true, now
		b.byBlock[blk.ID] = a
		if t := b.tasks[a.current]; t != nil {
			a.turn = b.taskDelivery(t, a.policy().Land) // re-delivered if it dies mid-turn
		}
	case "stale":
		a.m.Apply(state.ChildExited{At: now})
		a.comeBack()
		b.note(a.addr, progress.OpRecover, progress.StepRecover, "its window is from before a Rex restart (a plain shell now): closed it; relaunching it to continue its conversation", map[string]any{"block": blk.ID})
	case "back":
		a.m.Apply(state.ChildExited{At: now})
		a.comeBack()
		if a.spec.RexInVM() && blk.ID != "" {
			a.cutOff, a.restartVM = blk, vmDown // as vmServerGone does
		}
		why := "it ran when this computer, or agentyard's Rex server, went down"
		switch {
		case cut:
			a.secondTry = true
			why = "agentyard ended while it was starting it"
		case !wentDown:
			why = "agentyard ended before it was started"
		}
		b.note(a.addr, progress.OpRecover, progress.StepRecover, why+": starting it again, continuing its conversation", map[string]any{"block": blk.ID})
	case "unknown":
		b.note(a.addr, progress.OpRecover, progress.StepRecover, "its VM is running: unknown until its next hook", nil)
	case "vanished":
		a.m.Apply(state.ChildExited{At: now})
		a.stoppedByUser, a.stopWhy, a.current, a.spawnPrint = true, "vanished", "", ""
		var failed []string
		for _, t := range b.sortedTasks() {
			if t.To == a.addr && t.open() && t.Status == wire.TaskWorking {
				b.failTask(t, "stopped: "+a.addr+"'s window closed while the agentyard daemon was down")
				failed = append(failed, t.ID)
			}
		}
		msg := "its window closed while the daemon was down: it counts as stopped, and only a new task or agentyard up starts it"
		if len(failed) > 0 {
			msg += "; " + strings.Join(failed, ", ") + " failed back to the sender"
		}
		b.note(a.addr, progress.OpRecover, progress.StepRecover, msg, map[string]any{"block": blk.ID, "failed": failed})
	case "stopped":
		a.m.Apply(state.ChildExited{At: now})
		a.spawnPrint = ""
		if rec.Starting && !rec.StoppedByUser && a.worker == nil {
			a.cutShort = true
			b.closeLeftSoon(a)
			b.note(a.addr, progress.OpRecover, progress.StepRecover, cutShort, nil)
		}
	}
	if sweep {
		if how == "stopped" {
			a.stopWhy = "sweep"
		}
		b.note(a.addr, progress.OpRecover, progress.StepRecover, "its VM "+m.Name+" is running with no agent in it: stopping it", map[string]any{"vm": m.Name})
	}
	if how != "stopped" || sweep { // stopped and still stopped: nothing to say
		b.audit(audit.Entry{Kind: "reconciled", Agent: a.addr, Detail: map[string]any{"block": blk.ID, "as": how, "vm_running": m.Running, "sweep": sweep}})
	}
	b.mu.Unlock()
	if how == "adopted" {
		if other != nil {
			b.followOther(a, other)
		} else if rex != b.cfg.Rex {
			if stop, err := rex.WatchServer(b.ctx, func(ev driver.Event) { b.onVMServerEvent(a, rex, ev) }); err == nil {
				b.mu.Lock()
				a.stopVMWatch = stop
				b.mu.Unlock()
			}
		}
		b.watch(a, blk.SessionID)
		if rec.Last != nil && b.noHookMissed(a) {
			b.mu.Lock()
			a.m.Restore(*rec.Last)
			b.note(a.addr, progress.OpRecover, progress.StepRecover, "its last hook said "+string(rec.Last.State)+", and it has sent none since", map[string]any{"state": rec.Last.State})
			b.mu.Unlock()
			b.kick(a)
		} else if !b.hearMissed(a) {
			// One that was just being sent goes there once it isn't answered.
			b.clk.AfterFunc(missedWithin, func() {
				b.mu.Lock()
				waits := a.block == blk && a.m.Reason(b.clk.Now()) == state.ReasonBrokerRestart
				b.mu.Unlock()
				if waits {
					b.hearMissed(a)
				}
			})
		}
		b.adoptStatus(a, rex, blk)
	}
	if sweep {
		_ = b.finishStop(a.addr, m.Name, "") // reported and audited there
	}
	return nil
}

// cutShort is why an agent isn't up whose start never ended, twice in a row.
// It isn't started again by itself: the start may be what ended the daemon.
const cutShort = "agentyard ended twice while it was starting it (stopped, restarted, or out of memory): start it again"

// adoptStatus reads the harness's status as it stands, for an agent just
// adopted: no hook has come since the restart, and its own status says
// whether it's idle, working or blocked until one does (§3 rule 3). If it
// can't be read the agent stays unknown until its next hook or status.
func (b *Broker) adoptStatus(a *agent, rex driver.Rex, blk driver.Block) {
	recs, err := rex.ProgramStatus(b.ctx, blk.SessionID, blk.ID)
	if err != nil {
		return
	}
	b.mu.Lock()
	inTitle := statusOf(a.spec).Title != nil
	b.mu.Unlock()
	title := ""
	if inTitle {
		title, _ = rex.Title(b.ctx, blk.SessionID, blk.ID)
	}
	b.mu.Lock()
	found := inTitle && b.applyTitle(a, title, b.clk.Now())
	if found {
		b.note(a.addr, progress.OpRecover, progress.StepRecover, "its window title says "+a.titleState+" (until its next hook)", map[string]any{"osc": a.titleState})
	}
	for _, st := range recs {
		if ownStatus(a.spec, st) {
			b.applyOSC(a, st, b.clk.Now())
			b.note(a.addr, progress.OpRecover, progress.StepRecover, "its status says "+st.State+" (the harness's own, until its next hook)", map[string]any{"osc": st.State})
			found = true
		}
	}
	b.mu.Unlock()
	if found {
		b.kick(a)
	}
}

// ours reports whether a running VM is this home's instance of the agent:
// labelled for it, from a create this home recorded or would run now.
func (b *Broker) ours(a *agent, m driver.Machine, rec agentRecord) bool {
	if m.Labels[spec.LabelAgent] != a.spec.Name {
		return false
	}
	create := m.Labels[spec.LabelCreate]
	if create == "" {
		return false
	}
	if create == rec.Create {
		return true
	}
	p, err := spec.PlanSpawn(a.spec, b.planEnv())
	return err == nil && p.Instance.Labels[spec.LabelCreate] == create
}

// requeue rebuilds the delivery queues from the loaded tasks: tasks not
// yet delivered go to their targets, tasks cut off with their agent are
// re-delivered, and closed tasks' unseen replies go to their senders.
// Callers hold mu.
func (b *Broker) requeue() {
	for _, t := range b.sortedTasks() {
		switch {
		case t.open():
			a := b.agents[t.To]
			if a == nil {
				continue
			}
			switch {
			case t.Status == wire.TaskSubmitted || t.Status == wire.TaskAwaitingApproval:
				d := b.taskDelivery(t, a.policy().Land)
				d.own = config.FirstOf(t.To) != t.To
				b.enqueue(a, d, false)
			case a.block.ID == "": // working, but its agent is gone: recovery
				d := b.taskDelivery(t, a.policy().Land)
				d.redeliver, d.own = true, true
				b.enqueue(a, d, false)
			}
		case replyPending(t):
			b.queueReply(t)
		}
	}
}
