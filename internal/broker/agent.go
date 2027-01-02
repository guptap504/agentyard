package broker

import (
	"cmp"
	"context"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// agent is one local agent as the broker sees it. Guarded by Broker.mu.
type agent struct {
	interrupted time.Time // when the user last had it end what it does (Interrupt)
	addr        string
	// spec is what the agent runs: the spec it was last started from (or,
	// while it's stopped, the current one). want is the current spec, as
	// mesh.yaml and the repo say now; its policy (inbound, approval, land)
	// applies at once, the rest at the next start (§2 lifecycle).
	spec *spec.Spec
	want *spec.Spec
	m    *state.Machine
	// wantPrint fingerprints want's spawn plan; spawnPrint the plan the
	// running instance was started from ("" if unknown, e.g. adopted from
	// a daemon that didn't record it). They differ: stale (spec changed).
	wantPrint  string
	offers     []string // the agentyard tools the running session has (nil: it's from before this was kept)
	failedAt   time.Time
	failedN    int    // failed tool calls logged since failedAt
	startPrint string // wantPrint as its last start began: what a failed one is compared with
	spawnPrint string
	// wantVM: the template and create-args labels of want's plan, to say
	// whether applying it takes a new VM (newVM).
	wantVM  wanted
	spawned *specSummary // what it was started from, to say what changed
	ranIn   string       // the isolation of its last start ("" if not known): its spec may ask for another by now
	// made is which host logins the running instance can be given, given and
	// has those it has now (reloginLocked); relogging: it's being given
	// them. After reloginAfter, reloginFor is tried again.
	made         *madeFor
	given        string
	has          []string
	relogging    bool
	reloginFor   string
	reloginAfter time.Time
	createdAs    string // the agentyard.create label of the instance it started, for the startup sweep
	// removed: its project left mesh.yaml while it ran. It runs on until
	// stopped, gets no new tasks, and is forgotten once stopped.
	removed bool
	// harnessErr is what its harness last said went wrong (its service
	// refused it, a limit reached), until the next prompt.
	harnessErr string
	// errSince is when it was first seen in a failed turn's error, for its
	// task (turnFailed); zero otherwise.
	errSince time.Time
	// over: its turn ended by itself, and no other began. byHand: a person
	// began the last one (unreplied.go).
	over, byHand bool
	specErr      string // the current spec doesn't resolve (a broken .agentyard.yaml); want is the last good one

	block     driver.Block // the agent's Rex block; ID "" when none
	watching  string       // the Rex session ID we follow
	stopWatch func()

	queue    []*delivery // waiting to be typed (or to start the agent)
	inflight *delivery   // typed or launched, waiting for its UserPromptSubmit
	relaunch bool        // start it again with no message (after a Rex restart)
	spawning bool
	spawns   int // starts begun since the broker started
	// spawnCancel cancels the start in progress (nil when none, and in
	// Restart's own stop phase). cancelSpawn is what a person asked for
	// meanwhile, the last of it, done once the start has ended
	// (afterCancel, which clears both): a stop's how ("user", "down", …),
	// cancelRestart or cancelUp.
	spawnCancel context.CancelFunc
	cancelSpawn string
	// An instance of a subagent (instances.go). used: its conversation has
	// begun; renew: it's to begin a new one; alone: you stop just this one.
	used, renew, alone bool

	current string    // the open inbound task it's working on: trace stamping, turns
	turn    *delivery // the delivery that started the current turn: re-delivered if the agent dies

	// lastKey is when you last typed in the agent's own window, as the
	// app or agentyard attach reports it (Keys); unsent says those keys
	// ended with no Enter, typed while it wasn't blocked: text left in its
	// input box, which a delivery mustn't type into.
	lastKey time.Time
	unsent  bool
	// menu: what its status says it's blocked on is one you opened (/model),
	// while it was idle.
	menu    bool
	badge   string // the badge last written (an OSC 7501 sequence); "" = none
	failure string // a delivery failure to badge until the next success
	tty     string // the harness's pty, from its SessionStart hook; "" until then (cleared at every spawn)
	exiting bool   // SessionEnd prompt_input_exit (/exit): a child_exited 0 next is a stop, not a crash
	// briefed is the brief the session last got: when the mesh changes
	// under it (a peer linked or unlinked, a peer's description), the next
	// prompt's hook adds the new one to its context.
	briefed string
	// stoppedByUser: a person stopped it (agentyard stop, closing its window,
	// /exit). Only Up, Restart or a new task starts it again; replies wait.
	stoppedByUser bool
	// ended: its harness was up and ended with nobody stopping it, and
	// nothing starts it again by itself (state.ReasonEnded).
	ended   bool
	endedAt time.Time
	// waiting: it comes back by itself, once it's its turn (comeback.go);
	// taken, that its turn is there and its start is about to begin.
	waiting, taken bool

	// Progress: op is why the next spawn happens (set by Up, Restart and
	// the recovery paths; kept across retries); rep, if set, is the
	// reporter Up or Restart started for it. ready is the started spawn's
	// reporter until its ready event; launched says the harness launch
	// returned, and sessionAt is a SessionStart that came before that.
	op         progress.Op
	rep        *progress.Reporter
	ready      *progress.Reporter
	readyFirst string // what the launch's first prompt is ("task t-1"), for ready
	// lateWarned: the pending start was reported late (its harness took
	// longer than its start timeout); it may still come up.
	lateWarned bool
	launched   bool
	sessionAt  time.Time

	retryAfter time.Time   // after a failed start, don't try again before this
	atSignIn   bool        // what was started begins at its harness's sign-in screen (Config.AtSignIn)
	signedIn   bool        // since then it has signed in, or been used (signInFirst)
	ownLogin   bool        // registry.Live.OwnLogin (SetOwnLogin)
	signIn     string      // registry.Live.SignIn (SetOwnLogin)
	loginEnded string      // registry.Live.LoginEnded (SetLoginEnded)
	startFail  *startFail  // why the last start failed (startfail.go); nil after a success
	watch      *startWatch // of the start under way (watchstart.go); the start's own
	lastFail   *startFail  // it too, kept when that's let go: for who asks just then
	pumping    bool
	again      bool

	// Progress events about state (Op state): the state last reported and
	// the task last reported as being worked on.
	reported  string
	workingOn string
	stopWhy   string // how it last stopped, for the stopped state event

	// idle_timeout (idle.go): forMessage says agentyard started it for a
	// message (not up, open or restart); touched, that a person has since
	// focused it or typed into it, which exempts it until it's stopped.
	// idleSince is when it last had anything to do; lookedAt, when its
	// focus was last sampled; idleFor, the timeout it was stopped after.
	forMessage bool
	roomSince  time.Time // a subagent: since when its first message waits for others to be done (subroom.go)
	touched    bool
	idleSince  time.Time
	lookedAt   time.Time
	idleFor    time.Duration
	// lastHuman is when a person was last seen at the pane (focused, or a
	// prompt they typed): a deferred delivery waits until they've been
	// away for a while.
	lastHuman time.Time
	// killed is the trace agentyard kill cancelled under it: its sends are
	// refused until its turn ends, so it can't start the work again in a
	// fresh trace.
	killed string

	// Tabs other than the agent's in its session (tabs.go): block ID →
	// tabVM, tabHost or tabOwn. opening counts windows agentyard is opening
	// (their block_created can come first); checking, the blocks being
	// looked at.
	tabs   map[string]string
	opened map[string]string // block ID → the agent that opened it (agentyard_open_tab), or CheckSender
	check  *tabCheck         // the check that runs in one of them (check.go)
	tabCmd map[string]string // block ID → what it was opened to run, if anything
	// saved is its tabs as they last were while it ran, to reopen at its
	// next start (savedtabs.go); restoring counts reopenings under way.
	saved     *savedTabs
	restoring int
	saveCue   Timer // saveTabsSoon's, on its way
	saving    bool  // captureTabs reads the tabs now
	saveAgain bool  // and something changed meanwhile
	// What captureTabs read of each tab, by block, and how many changes of
	// the tab were told of: only what changed is read again.
	tabRead    map[string]tabRead
	tabChanges map[string]int
	opening    int
	checking   map[string]bool
	// tabsCue is the "tabs changed" cue on its way (tabsChanged), and
	// stateCue the tab state's (tabstate.go). sandboxPorts are what
	// listens in its sandbox, as its relay last said.
	tabsCue      Timer
	stateCue     Timer
	sandboxPorts []driver.ListenPort

	// rex: vm (P8): the driver for the VM's own Rex server, its server-level
	// subscription, and the agent block a VM stop cut off (it comes back as
	// a plain shell at the next VM start, and is closed then).
	vmRex       driver.Rex
	stopVMWatch func()
	cutOff      driver.Block
	// otherRex is the driver for another Rex server than the daemon's that
	// its running block is on (an older agentyard started it on your
	// default server: elsewhere.go), otherAddr that server ("" your
	// default one), stopOtherWatch its server-level subscription. Its next
	// start is on the daemon's server.
	otherRex       driver.Rex
	otherAddr      string
	stopOtherWatch func()
	restartVM      bool // its server died with the VM up: the next start restarts the VM
	// launchErr is what the agent's window said when its harness died
	// before SessionStart (the last lines, such as smolvm's error), until
	// the next start or SessionStart. vmReset says this start already
	// restarted the VM once to get past a broken exec.
	launchErr string
	cutShort  bool      // the daemons before this one ended while they were starting it; until its next start
	heard     time.Time // its harness's last word, whatever it was (silent.go)
	inTool    string    // the tool it's in, as its harness calls it
	// reserved are the files it's changing (files.go), and rested since when
	// it has done nothing, if it has any.
	reserved   []registry.Reserved
	rested     time.Time
	secondTry  bool   // this start, or the one to come, is the second try of one that was cut short
	launchExit string // how it ended, after "exited": " (code 1)"; "" if it didn't, or that isn't known
	// asks: it was launched, and a question of its own is on its window
	// before it's up: a first run's, or its update's (state.ReasonAsks).
	asks        bool
	vmReset     bool
	version     string // of its harness, that the last start runs
	script      string // and which of its plugins (spec.Spec.Script)
	tools       []Tool // what the last start ran its sandbox with (none: a dev container that was there, or once it's made)
	launchFails int    // launches in a row that died before SessionStart
	continued   bool   // the last launch passed --continue
	// fresh: the next launch starts a new conversation (no --continue),
	// because continuing the last one died at launch; freshTried: this
	// start already tried that. Both clear at SessionStart.
	fresh, freshTried bool
	// conv is where its conversation is, as its hooks said. reopen: the next
	// launch takes it up from there, as continuing found it open in the
	// harness's background; until SessionStart.
	conv       hn.Conversation
	reopen     bool
	upAt       time.Time             // when its harness last came up
	closeAll   bool                  // the next stop closes its terminals too: it's being removed (StopAndClose)
	deadLaunch driver.Block          // the window a dead launch left (its error on it): closed at the next start
	heldOSC    *driver.ProgramStatus // a start's blocked status, held until nothing follows it (Status.StartFlash)
	titleState string                // the status the harness's window title last said (Status.Title)
	winMu      sync.Mutex            // one OpenWindows at a time (spawn and open both call it)

	// worker: an ephemeral project's worker for one task (worker.go); nil
	// for every other agent.
	worker *workerState

	// The repo spec (repohold.go): okRepo is the version the user approved
	// (nil: none of any), deniedRepo what they said no to, toldRepo the
	// changes last told. userStart: the start Up or Restart began is the
	// user's.
	okRepo     *repoOK
	deniedRepo *repoNo
	toldRepo   string
	userStart  bool
}

// policy is the spec whose personal policy applies now: inbound,
// approval_required, land.
func (a *agent) policy() *spec.Spec {
	if a.want != nil {
		return a.want
	}
	return a.spec
}

// stale says whether the running instance's plan differs from the current
// spec's, and whether that's known.
func (a *agent) setWant(s *spec.Spec, w wanted) {
	a.want, a.wantPrint, a.wantVM = s, w.print, w
}

// newVM says why applying the spec it would start with now takes a new VM
// ("" if its VM can stay: only the harness restarts). It's only known for
// an agent this daemon (or one that recorded it) started.
func (a *agent) newVM() string {
	if a.wantVM.template == "" || a.spawned == nil || a.ranIn == config.IsolationNone { // there's none to replace
		return ""
	}
	if a.createdAs == "" {
		return "it may: the daemon that started it didn't record how its VM was made"
	}
	switch {
	case a.spawned.Template != "" && a.spawned.Template != a.wantVM.template:
		return templateChanged
	case a.createdAs != a.wantVM.create:
		return vmArgsChanged
	}
	return ""
}

// templateChanged and vmArgsChanged are why a VM is replaced: what it's
// made from, or how (its create args).
const templateChanged = "its template changed (image, setup commands, MCP packages or harness version)"

// vmArgsChanged: see templateChanged.
const vmArgsChanged = "its VM's settings changed (folders, network, logins, ports, tool layers, CPUs or memory)"

func (a *agent) stale() (stale, known bool) {
	if a.removed {
		return true, true
	}
	if a.spawnPrint == "" || a.wantPrint == "" {
		return false, false
	}
	added, _ := a.loginChanges()
	return a.spawnPrint != a.wantPrint || a.update() != "" || len(added) > 0, true
}

// update is the version of its harness that its next start would run ("":
// the one that runs, or not known). One without a sandbox may run the
// user's own, newer than agentyard's.
func (a *agent) update() string {
	if a.spawned == nil || a.spawned.Version == "" || a.want == nil || a.want.Harness != a.spawned.Harness {
		return ""
	}
	v := hn.Plain(a.want.Toolchain.HarnessVersion)
	if a.ranIn == config.IsolationNone {
		if ad := adapterOf(a.want); ad != nil {
			v = hn.Plain(hn.VersionOf(ad))
		}
		if !hn.Older(a.spawned.Version, v) {
			return ""
		}
	}
	if v == a.spawned.Version {
		return ""
	}
	return v
}

// changes is what its next start would have different, in short words.
func (a *agent) changes() []string {
	want := summarize(a.want)
	if a.spawned != nil && want != nil {
		want.Version = cmp.Or(a.update(), a.spawned.Version)
	}
	out := changes(a.spawned, want)
	if a.spawned != nil {
		out = append(out, loginWords(a.loginChanges())...)
	}
	return out
}

// inbox counts what's waiting for the agent (§8.1 inbox column).
func (a *agent) inbox() *registry.Inbox {
	in := &registry.Inbox{}
	for _, d := range a.queue {
		switch {
		case d.task == nil || d.kind == kindRemind: // a brief: not a message
		case d.kind == kindTask && d.task.Status == wire.TaskAwaitingApproval:
			in.AwaitingApproval++
		case d.asked && !d.accepted:
			in.AwaitingAccept++
		default:
			in.Queued++
		}
	}
	return in
}

// delivery kinds: what the envelope header says.
const (
	kindTask   = "a2a"             // a new task for the agent
	kindReply  = "a2a reply"       // a reply (or failure notice) for a task the agent sent
	kindCancel = "a2a cancel"      // the sender cancelled a task the agent has
	kindRemind = "a2a reminder"    // a task the agent has was left without a reply
	kindBrief  = "agentyard brief" // the brief, typed after a replayed SessionStart (no task)
)

// delivery is one message to type into an agent (§3).
type delivery struct {
	kind     string
	task     *Task
	from     string
	header   string // "[a2a · from frontend · task t-1]": what confirms it
	text     string // the full envelope
	summary  string // one line, for badges
	queued   time.Time
	attempts int  // sends so far (a launch counts)
	accepted bool // agentyard accept
	asked    bool // an ask badge is up for it
	// deferred: agentyard defer put it back until the agent is idle and
	// nobody has been at its pane for Options.DeferQuiet.
	deferred   bool
	deferredAt time.Time
	// forced: you pressed Send now. behind: it was typed during a turn, so
	// the harness may only say it took it once that's over.
	forced, behind bool
	redeliver      bool // re-delivery after the agent died mid-turn: start with --continue
	// own: a task that this instance has, and not any of its subagent's;
	// here: it goes into the conversation that runs (instances.go).
	own, here bool
	launch    bool // it went in as a launch's first prompt, not typed

	// Progress: the hold last reported (task.held / task.queued) and when
	// the current one began.
	heldWhy   string
	heldSince time.Time
	heldShown bool

	sentAt  time.Time
	confirm Timer
}

// taskID and trace are the delivery's task's, or "" for a brief.
func (d *delivery) taskID() string {
	if d.task == nil {
		return ""
	}
	return d.task.ID
}

func (d *delivery) trace() string {
	if d.task == nil {
		return ""
	}
	return d.task.Trace
}

// Task is one delegated task. The broker owns it, not the call that waits
// on it (§4.2).
type Task struct {
	ID       string
	From, To string
	Message  string
	Trace    string
	Hop      int
	Status   string // wire.Task* statuses
	Summary  string
	Artifact *wire.Artifacts
	Error    string

	Created, Updated time.Time
	ToolUseID        string
	Checkpoint       string // the checkpoint commit, once taken
	checkpointed     bool   // a checkpoint was attempted
	reminded         bool   // the target was told that it owes the reply
	Turns            int    // the target's turns while on this task
	approved         bool
	// Admin is an orchestrator's agentyard_* call waiting for the user
	// (To is UserSender): approving the task runs it (admin.go).
	Admin *AdminRequest

	// The reply: ReplyVia is tool_result, typed or read. seen means the
	// sender has it, so a queued typed copy is dropped (§3 guard 8); read
	// means it read it through a tool, so check_inbox stops listing it.
	ReplyVia string
	seen     bool
	read     bool

	waiters int
	done    chan struct{} // closed when the task closes

	// Across hosts (remote.go). On the host that owns the task, RemoteHost
	// is the host it came from and RemoteID that host's id for it; on the
	// sending host RemoteID is the owner's id (from its ack). remoteDone:
	// its end went back over the link. remoteNote: the owner's last
	// progress (sender) or the last one sent (owner). nudge wakes a waiting
	// call to send progress now.
	RemoteHost string
	RemoteID   string
	// The combined check (check.go). checkBy: the agent it's to be checked
	// for, with whatever else that one asked for. check, checkNote: how that
	// went (wire.Check…). On a task that tells of a failed one: which it is
	// (round), the projects it ran in, and the tasks it's about.
	checkBy          string
	check, checkNote string
	round            int
	checked, checkOf []string
	remoteDone       bool
	remoteErr        string // why the link didn't take its end, last
	remoteNote       string
	nudge            chan struct{}
}

func (t *Task) open() bool {
	return t.Status != wire.TaskCompleted && t.Status != wire.TaskCanceled && t.Status != wire.TaskFailed
}

// closeWaiters wakes every waiting call. Callers hold mu.
func (t *Task) closeWaiters() {
	select {
	case <-t.done:
	default:
		close(t.done)
	}
}

func (t *Task) view() wire.Task {
	which := 0
	if t.To != config.FirstOf(t.To) {
		which = config.Instance(t.To)
	}
	return wire.Task{
		TaskID: t.ID, Status: t.Status, From: t.From, To: config.FirstOf(t.To), Instance: which, Message: t.Message,
		Summary: t.Summary, Artifacts: t.Artifact, Error: t.Error, Trace: t.Trace, Hop: t.Hop,
		RepoAsks: t.Admin != nil && len(t.Admin.Asks) > 0, Check: t.check, CheckNote: t.checkNote,
	}
}

// briefQueued reports whether a typed brief is already waiting.
func (a *agent) briefQueued() bool {
	for _, d := range a.queue {
		if d.kind == kindBrief {
			return true
		}
	}
	return a.inflight != nil && a.inflight.kind == kindBrief
}

// signInFirst reports whether a, in state st, still has to be signed in to in
// its window. Some show an input box all the same: a prompt typed there would be
// lost, or answered with an error. Callers hold mu.
func (a *agent) signInFirst(st state.State) bool {
	return a.atSignIn && !a.signedIn && a.block.ID != "" && !a.spawning && (st == state.Idle || st == state.Waiting)
}
