// Package progress is agentyard's step-by-step account of bringing an agent
// up: resolving its spec, the template (cached or built), credentials, the
// VM, the rendered config, the Rex session, the harness and readiness.
//
// The daemon emits Events from where the work happens (the broker's spawn
// and recovery paths, the template builder, the credential projector); a
// Hub fans them out to control-socket subscribers (`agentyard up`, `open`,
// `restart`, `events`) and to the daemon log. A Renderer prints them for
// people (colour on a terminal, plain in a pipe) or as JSON Lines.
//
// Event's JSON field names are a contract: consumers of `--json` depend on
// them. Fields and step ids are only ever added, never renamed.
package progress

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"sync"
	"time"
)

// Op is why the work is being done.
type Op string

const (
	OpUp        Op = "up"             // agentyard up
	OpOpen      Op = "open"           // agentyard open started it
	OpRestart   Op = "restart"        // agentyard restart
	OpTask      Op = "spawn-for-task" // a message arrived for a stopped agent
	OpRecover   Op = "recover"        // the harness, its VM or Rex died; or the daemon restarted
	OpBuild     Op = "build"          // agentyard build
	OpStop      Op = "stop"           // the agent was stopped: agentyard stop or down, its window or session closed, /exit
	OpTasks     Op = "task"           // a delegated task's life: created, held, delivered, replied, returned, failed
	OpState     Op = "state"          // the agent's state changed (idle, working, blocked, waiting, stopped)
	OpTabs      Op = "tabs"           // a tab in the agent's session: opened (shell, windows:), or a plain tab replaced with a VM shell
	OpWorker    Op = "worker"         // an ephemeral project's worker: its commits landed as agentyard/<task>, kept, or removed
	OpSetup     Op = "setup"          // agentyard setup: smolvm and Rex, installed as the user
	OpGit       Op = "git"            // the project's .git changed in a way that can run a command on the host (git.guard)
	OpSSH       Op = "ssh"            // a sandboxed agent used (or was refused) one of the user's SSH keys
	OpCanvas    Op = "canvas"         // the agent drew on its canvas (canvas_write)
	OpConnector Op = "connector"      // the agent changed something at a service the user connected
	OpSchedule  Op = "schedule"       // a scheduled task changed, or ran
	OpResult    Op = "result"         // the agent published a result (result_publish), or one was seen or deleted
	OpBrowser   Op = "browser"        // the agent opened a page in its browser (browser_open)
	OpTool      Op = "tool"           // a tool of agentyard's failed for the agent
	OpPorts     Op = "ports"          // a port the agent's programs listen on opened or closed, or a forward to it
)

// Status is what an event says about its step.
type Status string

const (
	Start Status = "start" // the step began
	OK    Status = "ok"    // the step finished
	Fail  Status = "fail"  // the step failed: Detail has DetailError and DetailHint
	Info  Status = "info"  // something worth knowing, mid-step
	Skip  Status = "skip"  // nothing to do
	Warn  Status = "warn"  // something to look at; nothing was stopped (git.guard)
)

// Step ids. Stable: consumers match on them. Sub-steps are dotted.
const (
	StepSpec           = "spec"            // the resolved spec: harness, model, template hash
	StepTemplate       = "template"        // the template: cached, or built (about a minute)
	StepTemplateStep   = "template.step"   // one build step, i of n
	StepTemplateOutput = "template.output" // a line a build step printed (verbose)
	StepCreds          = "creds"           // which credentials the agent gets (kinds and expiry only)
	StepVM             = "vm"              // the instance: running, started, created or recreated, and why
	StepRender         = "render"          // the harness config, rendered on the host
	StepRex            = "rex"             // the Rex session and the agent's window
	StepHarness        = "harness"         // the harness launched; SessionStart
	StepReady          = "ready"           // ready (idle or working), or blocked or error
	StepStop           = "stop"            // restart: the old harness and VM stopped
	StepRecover        = "recover"         // what recovery decided (relaunch, re-deliver, adopt)
	StepOpen           = "open"            // agentyard open: the session and its windows
	StepTabs           = "tabs"            // a window opened in the VM or on the Mac, or a plain tab replaced (Detail "action")
	// StepTabsChanged (op tabs) is a cue: the agent's session gained or
	// lost a window, whoever did it (agentyard, an agent's
	// agentyard_open_tab, a person in Rex.app, rex window new). The app
	// lists the session's tabs again. It's verbose: it tells a person
	// nothing StepTabs doesn't, and isn't kept.
	StepTabsChanged = "tabs.changed"
	// StepTabState (op tabs) is a cue: what shows on the agent's tabs
	// changed (the program in front of one, its progress, a bell, the
	// ports its programs listen on, or the sandbox's). The app reads the
	// agent's tab state again. Verbose, like StepTabsChanged.
	StepTabState = "tabs.state"
	// StepPortsChanged (op ports) is a cue from the daemon the app talks
	// to: the agent's ports or this machine's forwards to them changed.
	// Verbose, and never sent over a link.
	StepPortsChanged = "ports.changed"
	// Op ports: a port opened (Info) or closed (Info), or a forward to it
	// opened (OK), ended or failed (Warn). Detail has "port", "process",
	// "tab" and, for a forward, "local".
	StepPort    = "port"
	StepForward = "forward"

	// Op task: one task's life, reported under its target agent (task.returned
	// under its sender). Detail always has DetailTask, "from", "to", "trace".
	StepTaskCreated    = "task.created"    // a2a_send_task made it: from → to, a preview of the message
	StepTaskHeld       = "task.held"       // the inbound policy, agentyard defer or pause holds it, and why
	StepTaskApproval   = "task.approval"   // approval_required: it waits for agentyard approve (Info), was approved (OK) or denied (Fail)
	StepTaskQueued     = "task.queued"     // it waits for the target: working, stopped, starting…
	StepTaskCheckpoint = "task.checkpoint" // the target's folder was checkpointed (short sha)
	StepTaskDelivered  = "task.delivered"  // typed into the target's pane, or its first prompt (latency)
	StepTaskWorking    = "task.working"    // the target is working on it
	StepTaskReminded   = "task.reminded"   // the target ended its turn without a reply, and is reminded once
	StepTaskReplied    = "task.replied"    // a2a_reply: elapsed, commit, breaking/deviations
	StepTaskReturned   = "task.returned"   // the result reached the sender: the waiting call, typed in, or read
	StepTaskWaitEnded  = "task.wait_ended" // the sender's waiting call ended first (timeout or it left); the reply will be typed in
	StepTaskCancelled  = "task.cancelled"  // the sender cancelled it
	StepCheck          = "task.check"      // the combined check of what an agent asked for: a command started, or how it all went ("result")
	StepTaskFailed     = "task.failed"     // it failed (stopped, denied, undeliverable, max turns)

	// Op state: the agent's state changed. Detail has DetailState and,
	// if any, "reason" and DetailTask.
	StepState = "state"
	// Op state, idle_timeout: a person touched an agent it applied to, so
	// it no longer does (the stop itself is op stop).
	StepIdle = "idle"
	// Op stop: the agent stopped, and how its VM and session were left.
	StepStopped = "stopped"
	// A worker's spawn: its git clone --shared of the project.
	StepWorkspace = "workspace"
	// Op worker: its commits bundled in the VM and fetched into the
	// project as agentyard/<task> (land), and the worker kept or removed
	// (cleanup).
	StepLand    = "land"
	StepCleanup = "cleanup"
	// Op git: the project's .git now has a config key or hook that runs a
	// command, different from what was accepted (Warn); back to it, or
	// accepted with agentyard git accept (OK). Detail has "changes" (names
	// only), "summary" and "path".
	StepGitGuard = "git.guard"
	// StepSSH: one signature with the user's key (or a refusal), and at a
	// start which keys and hosts the agent gets.
	StepSSH = "ssh"
	// StepEnv: at SessionStart, the login shell's environment the harness
	// started with (Info), or why it started without it (Warn). Detail
	// has "shell", "hooks", "changed", "took_ms" or "error".
	StepEnv = "env"
	// Op canvas: the agent changed its canvas. Detail has "version",
	// "added", "updated" and "deleted" (counts).
	StepCanvas = "canvas"
	// Op result: StepResult is a result an agent published, its id in
	// Detail; StepResults only that the list changed otherwise (verbose).
	StepConnector   = "connector" // op connector
	StepResult      = "result"
	StepResults     = "results.changed"
	StepScheduleOff = "schedule.paused"  // op schedule: one failed again and again, and doesn't run any more
	StepSchedule    = "schedule.changed" // op schedule: one changed, or ran (verbose)
	StepTool        = "tool"             // op tool
	// StepBrowser is a page an agent opened: its url in Detail.
	StepBrowser = "browser"
)

// Well-known Detail keys.
const (
	DetailError = "error" // the error, on a fail
	DetailHint  = "hint"  // the next command to run, on a fail
	DetailState = "state" // the agent state, on ready
	DetailTask  = "task"  // the task id, on task events
	// DetailFull is Msg with every item listed, where Msg shortens a long
	// list ("and 2 more"); renderers show it with -v.
	DetailFull = "full"
)

// Event is one step's news.
type Event struct {
	Time   time.Time      // when it happened (host clock; JSON in UTC)
	Agent  string         // the agent's address
	Op     Op             // why
	Step   string         // a Step* id
	Status Status         // start, ok, fail, info or skip
	Msg    string         // one sentence for people
	Detail map[string]any // machine-readable facts; never a secret
	// Elapsed is how long the step took (ok and fail), or, for the ready
	// step, the whole start. Zero when not measured.
	Elapsed time.Duration
	// Bytes is a download's progress, on the Info events a Counter emits
	// as it goes (nil on every other event).
	Bytes *Bytes
}

// Bytes is how far a download (or copy) is: Done of Total bytes. Total is
// 0 when its size isn't known: an indeterminate bar, never a guessed
// percentage. Consumers work out the rate and what's left from the
// events' times.
type Bytes struct {
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
}

// Percent is Done as a whole percentage of Total (ok false when Total
// isn't known).
func (b Bytes) Percent() (int, bool) {
	if b.Total <= 0 {
		return 0, false
	}
	return int(min(b.Done, b.Total) * 100 / b.Total), true
}

// eventJSON is Event on the wire. Absent values are null, never omitted
// (as in `agentyard list --json`).
type eventJSON struct {
	Time      time.Time      `json:"time"`
	Agent     string         `json:"agent"`
	Op        Op             `json:"op"`
	Step      string         `json:"step"`
	Status    Status         `json:"status"`
	Msg       string         `json:"msg"`
	Detail    map[string]any `json:"detail"`
	ElapsedMS *int64         `json:"elapsed_ms"`
	// Bytes came later: it's left out where it's nil, so every other
	// event's line is what it always was, and older readers ignore it.
	Bytes *Bytes `json:"bytes,omitempty"`
}

func (e Event) MarshalJSON() ([]byte, error) {
	j := eventJSON{Time: e.Time.UTC(), Agent: e.Agent, Op: e.Op, Step: e.Step, Status: e.Status, Msg: e.Msg, Detail: e.Detail, Bytes: e.Bytes}
	if e.Elapsed > 0 {
		ms := e.Elapsed.Milliseconds()
		j.ElapsedMS = &ms
	}
	return json.Marshal(j)
}

func (e *Event) UnmarshalJSON(b []byte) error {
	var j eventJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	*e = Event{Time: j.Time, Agent: j.Agent, Op: j.Op, Step: j.Step, Status: j.Status, Msg: j.Msg, Detail: j.Detail, Bytes: j.Bytes}
	if j.ElapsedMS != nil {
		e.Elapsed = time.Duration(*j.ElapsedMS) * time.Millisecond
	}
	return nil
}

// Final reports whether the event ends a start: ready (ok or fail), or
// any failed step. Task, state, stop, tabs and ssh events never end a start.
func (e Event) Final() bool {
	if !e.Spawn() {
		return false
	}
	return e.Status == Fail || (e.Step == StepReady && e.Status == OK)
}

// Spawn reports whether the event is part of bringing an agent up (or
// building its template), rather than news about tasks, state, a stop,
// its tabs, its use of SSH keys, its canvas, its results or its ports.
func (e Event) Spawn() bool {
	return e.Op != OpTasks && e.Op != OpState && e.Op != OpStop && e.Op != OpTabs && e.Op != OpSSH && e.Op != OpCanvas && e.Op != OpResult && e.Op != OpSchedule && e.Op != OpConnector && e.Op != OpBrowser && e.Op != OpTool && e.Op != OpPorts
}

// Involves reports whether the event concerns agent: it's the event's
// agent, or a task event's sender or target.
func (e Event) Involves(agent string) bool {
	if e.Agent == agent {
		return true
	}
	if e.Op == OpTasks {
		return e.Str("from") == agent || e.Str("to") == agent
	}
	return false
}

// Verbose reports whether the event is only shown with -v: build output,
// and the cues that an agent's tabs, their state or its ports changed.
func (e Event) Verbose() bool {
	return e.Step == StepTemplateOutput || e.Step == StepTabsChanged || e.Step == StepTabState || e.Step == StepPortsChanged || e.Step == StepResults || e.Step == StepSchedule
}

// Tick reports whether the event is a download's progress: an Info a
// Counter emits, many a second at most. Text output draws it on one
// line that updates (a terminal) or leaves it out (a pipe); the hub
// doesn't keep it for replay.
func (e Event) Tick() bool { return e.Bytes != nil && e.Status == Info }

// Str returns a string Detail value ("" if missing).
func (e Event) Str(key string) string {
	s, _ := e.Detail[key].(string)
	return s
}

// Sink takes events. Emit must not block or call back into its caller: the
// broker emits while holding its lock.
type Sink interface {
	Emit(Event)
}

// SinkFunc is a func as a Sink.
type SinkFunc func(Event)

func (f SinkFunc) Emit(e Event) { f(e) }

// Discard drops every event.
var Discard Sink = SinkFunc(func(Event) {})

// Reporter emits one agent's events for one op, timing each step. A nil
// *Reporter is valid and drops everything, so drivers can report through
// From(ctx) without checking. It is safe for concurrent use.
type Reporter struct {
	sink  Sink
	agent string
	op    Op
	now   func() time.Time

	mu      sync.Mutex
	began   time.Time
	steps   map[string]time.Time
	current string
	failed  bool
	moved   int64
}

// NewReporter starts reporting for agent. now is the clock (nil: time.Now).
func NewReporter(sink Sink, agent string, op Op, now func() time.Time) *Reporter {
	if sink == nil {
		sink = Discard
	}
	if now == nil {
		now = time.Now
	}
	return &Reporter{sink: sink, agent: agent, op: op, now: now, began: now(), steps: map[string]time.Time{}}
}

// Agent and Op are what the reporter reports for.
func (r *Reporter) Agent() string {
	if r == nil {
		return ""
	}
	return r.agent
}

func (r *Reporter) Op() Op {
	if r == nil {
		return ""
	}
	return r.op
}

// Total is the time since the reporter was made.
func (r *Reporter) Total() time.Duration {
	if r == nil {
		return 0
	}
	return r.now().Sub(r.began)
}

// Current is the step last started ("" if none).
func (r *Reporter) Current() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.current
}

// Failed reports whether a fail was emitted.
func (r *Reporter) Failed() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failed
}

func (r *Reporter) emit(step string, st Status, msg string, detail map[string]any, elapsed time.Duration) {
	r.emitBytes(step, st, msg, detail, elapsed, nil)
}

func (r *Reporter) emitBytes(step string, st Status, msg string, detail map[string]any, elapsed time.Duration, b *Bytes) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.moved++
	r.mu.Unlock()
	r.sink.Emit(Event{Time: r.now(), Agent: r.agent, Op: r.op, Step: step, Status: st, Msg: msg, Detail: detail, Elapsed: elapsed, Bytes: b})
}

// Begin marks step as started without emitting anything (for quick steps
// that report only their outcome).
func (r *Reporter) Begin(step string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.steps[step] = r.now()
	r.current = step
	r.moved++
	r.mu.Unlock()
}

// Moved is another number each time a step begins or something is said of one.
func (r *Reporter) Moved() int64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.moved
}

// Start emits a start and times the step from now.
func (r *Reporter) Start(step, msg string, detail map[string]any) {
	r.Begin(step)
	r.emit(step, Start, msg, detail, 0)
}

func (r *Reporter) since(step string) time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.steps[step]; ok {
		return r.now().Sub(t)
	}
	return 0
}

// OK emits the step's success, with its time since Begin or Start.
func (r *Reporter) OK(step, msg string, detail map[string]any) {
	if r == nil {
		return
	}
	r.emit(step, OK, msg, detail, r.since(step))
}

// Done emits the step's success with an explicit duration.
func (r *Reporter) Done(step, msg string, detail map[string]any, elapsed time.Duration) {
	r.emit(step, OK, msg, detail, elapsed)
}

// Info emits a note within a step.
func (r *Reporter) Info(step, msg string, detail map[string]any) { r.emit(step, Info, msg, detail, 0) }

// Skip emits that the step had nothing to do.
func (r *Reporter) Skip(step, msg string, detail map[string]any) { r.emit(step, Skip, msg, detail, 0) }

// Warn emits something to look at; nothing was stopped.
func (r *Reporter) Warn(step, msg string, detail map[string]any) { r.emit(step, Warn, msg, detail, 0) }

// Relay passes on an event another reporter made (another machine's
// setup, say) as this reporter's: its agent and op, its step, status,
// message and detail.
func (r *Reporter) Relay(e Event) {
	if r == nil {
		return
	}
	if e.Status == Fail {
		r.mu.Lock()
		r.failed = true
		r.mu.Unlock()
	}
	r.emitBytes(e.Step, e.Status, e.Msg, e.Detail, e.Elapsed, e.Bytes)
}

// Fail emits the step's failure. detail may be nil; the error and hint
// are added to it.
func (r *Reporter) Fail(step, msg string, err error, hint string, detail map[string]any) {
	if r == nil {
		return
	}
	d := map[string]any{}
	maps.Copy(d, detail)
	if err != nil {
		d[DetailError] = err.Error()
		if msg == "" {
			msg = err.Error()
		}
	}
	if hint != "" {
		d[DetailHint] = hint
	}
	r.mu.Lock()
	r.failed = true
	r.mu.Unlock()
	r.emit(step, Fail, msg, d, r.since(step))
}

// FinalFail emits a fail whose Elapsed is the whole start (the ready step).
func (r *Reporter) FinalFail(step, msg, hint string, detail map[string]any) {
	if r == nil {
		return
	}
	d := map[string]any{}
	maps.Copy(d, detail)
	if hint != "" {
		d[DetailHint] = hint
	}
	r.mu.Lock()
	r.failed = true
	r.mu.Unlock()
	r.emit(step, Fail, msg, d, r.Total())
}

type ctxKey struct{}

// With returns ctx carrying r, for drivers to report through.
func With(ctx context.Context, r *Reporter) context.Context {
	return context.WithValue(ctx, ctxKey{}, r)
}

// From returns the Reporter in ctx, or nil (which drops everything).
func From(ctx context.Context) *Reporter {
	r, _ := ctx.Value(ctxKey{}).(*Reporter)
	return r
}

// ErrUnsupported is returned by a daemon that can't stream progress (an
// older one): callers fall back to polling state.
var ErrUnsupported = errors.New("this daemon doesn't stream progress")
