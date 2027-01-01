package state

import (
	"encoding/json"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// SettleWindow is how long a disagreement between the hook state and
// the harness's own OSC status is treated as a turn-boundary race rather than a real
// disagreement (PLAN §3: the two disagree for 5–20 ms at every boundary).
const SettleWindow = 250 * time.Millisecond

// StableIdleFor is how long an agent must have been idle before delivery may
// type into it (PLAN §3 guard 2). Not tunable to zero: a harness has been
// seen starting its own turn 26 ms after a Stop that listed no background tasks.
const StableIdleFor = 2 * time.Second

// ErrorFor is how long an agent stays in error after a failed turn: then it's
// idle at its prompt, and what waits for it is typed in. One harness says so
// itself after that long; the others say nothing, and are taken the same way.
const ErrorFor = time.Minute

// Start timers (PLAN.md §8 "Start timers are the broker's"): from Spawned,
// a SessionStart should arrive within the harness's start timeout
// (Spawned.Within; StartTimeout by default) or the start is late (a
// warning: it may still come up, on a loaded machine), and must arrive
// within StartGiveUp times it or the agent is in error. The state comes
// from the harness's own signals alone, its hooks and its status (OSC):
// agentyard never reads the screen, so a harness that says it's idle is
// idle, whatever it shows.
const (
	StartTimeout = 15 * time.Second // 10 s, and up to 5 for the login shell's environment (guest.LoginEnvTimeout)
	StartGiveUp  = 4                // a start this many times its timeout without SessionStart is an error
)

// Reason says why an agent is in its state, where that isn't obvious from
// the state alone. `list --json` shows it as state_reason.
type Reason string

const (
	ReasonNone            Reason = ""
	ReasonBrokerRestart   Reason = "broker_restart"   // unknown: no hook since the broker (re)started
	ReasonSignalsDisagree Reason = "signals_disagree" // unknown: hooks and the harness's status disagree past the settle window
	ReasonStartTimeout    Reason = "start_timeout"    // error: no SessionStart within StartGiveUp times the start timeout of the spawn
	// error, with nothing running: the last start failed in a way that
	// retrying won't fix, so it isn't retried until something changes
	// (the spec, the template, free space, or agentyard up/open/restart).
	ReasonStartFailed Reason = "start_failed"
	ReasonNoDiskSpace Reason = "no_disk_space" // start_failed, for want of disk space
	ReasonNoLogin     Reason = "no_login"      // start_failed, for want of a login of its harness
	ReasonNoFolder    Reason = "no_folder"     // start_failed: its project's folder was moved or deleted
	// blocked: it's up, at its harness's sign-in screen.
	ReasonSignIn Reason = "sign_in"
	// blocked: it was launched, and asks something in its window before it's
	// up: its first run's questions, a folder's trust, an update.
	ReasonAsks Reason = "asks"
	// blocked: its harness asks to sign in though it was given a login to
	// reuse, so its service turned that one away.
	ReasonLoginRefused Reason = "login_refused"
	// stopped: nobody stopped it; its harness ended, was quit in its window or
	// was killed.
	ReasonEnded Reason = "ended"
	// waiting: its turn is over, and its subagents work on what it gave them:
	// their replies start its next one (registry.Live.Awaits says how many).
	ReasonSubagents Reason = "subagents"
	// unknown, for an agent on another host (§7): the link to its host is
	// down, or up but that host doesn't share the agent with this one.
	ReasonLinkDown  Reason = "link_down"
	ReasonNotShared Reason = "not_shared"
)

// StartFailed reports whether r, of an agent in error, is a failed start's:
// nothing runs it, as if stopped.
func (r Reason) StartFailed() bool {
	return r == ReasonStartFailed || r == ReasonNoDiskSpace || r == ReasonNoLogin || r == ReasonLoginRefused || r == ReasonNoFolder
}

// Signal is one input to a Machine. Every signal carries the host time it
// was received (guest clocks drift, so the host timestamps).
type Signal interface{ at() time.Time }

// Event is one neutral event from the agent's harness (its adapter
// translated the harness's own hook).
type Event struct {
	harness.Event
	At time.Time
}

// Hook is one hook in the wire's old dialect (one harness's event names
// and hook stdin JSON for all, harness.OldDialect), as an older guest sends it.
type Hook struct {
	Event string
	Input json.RawMessage
	At    time.Time
}

// OSC is the harness's own root program-status record (OSC 7501, with its
// app's name and no id), as Rex reports it. State is working, blocked, idle, done, error or
// clear.
type OSC struct {
	State string
	Kind  string // permission | question | auth, for blocked
	Msg   string
	At    time.Time
	// BlocksAlone: the harness has no blocking hook (P9), so its
	// OSC blocked is the only source of blocked and wins over a working,
	// waiting or idle hook state.
	BlocksAlone bool
}

// ChildExited is Rex's child_exited for the agent's block: the exec, the VM
// or Rex went away. No hook fires in that case.
type ChildExited struct{ At time.Time }

// Answered is you typing in the agent's window while its hooks say a
// prompt is up that its own status doesn't show yet (some say blocked only
// about 6 s after the hook for it): your keys answered it, as far as anything
// says. Some harnesses fire no hook when you approve, only when the tool
// ends, so without this a prompt approved at once would read
// blocked for the whole command. If the keys didn't answer it, the
// status's own blocked follows within seconds.
type Answered struct{ At time.Time }

// BuildStarted is set by the broker when it starts building the agent's
// template; the agent is building until Spawned.
type BuildStarted struct{ At time.Time }

// Spawned is set by the broker when it launches the harness. Within is
// the harness's start timeout (Status.StartTimeout; 0: StartTimeout).
type Spawned struct {
	At     time.Time
	Within time.Duration
}

// BrokerRestart resets the machine: after a broker restart every agent is
// unknown until its next hook (PLAN §3).
type BrokerRestart struct{ At time.Time }

func (s Hook) at() time.Time          { return s.At }
func (s Event) at() time.Time         { return s.At }
func (s OSC) at() time.Time           { return s.At }
func (s ChildExited) at() time.Time   { return s.At }
func (s Answered) at() time.Time      { return s.At }
func (s BuildStarted) at() time.Time  { return s.At }
func (s Spawned) at() time.Time       { return s.At }
func (s BrokerRestart) at() time.Time { return s.At }

// Machine combines one agent's signals into a State (PLAN §3 "Rules for
// combining them"). It is deterministic: it never reads the clock, and every
// query takes the time to evaluate at. It is not safe for concurrent use.
type Machine struct {
	phase State // Building or Starting while the broker owns the state; "" otherwise

	exited bool

	seenHook  bool
	hook      State // from hooks: idle, waiting, working, blocked, error, stopped
	hookSince time.Time
	lastEvent string
	bg        int
	sessionID string
	failedAt  time.Time // the turn's last word is a failed model request

	osc       State // mapped OSC class; "" when there is no record
	oscSince  time.Time
	oscMsg    string
	oscKind   string
	oscBlocks bool // the last OSC record's BlocksAlone

	spawnedAt time.Time     // the last Spawned, while starting
	within    time.Duration // its start timeout (0: StartTimeout)
}

// New returns a machine in the Unknown state.
func New() *Machine { return &Machine{} }

// Last is what the harness's hooks said last: what a daemon leaves the next
// one.
type Last struct {
	State      State     `json:"state"`
	Since      time.Time `json:"since"`
	Event      string    `json:"event,omitempty"`
	Background int       `json:"background,omitempty"`
	Session    string    `json:"session,omitempty"`
}

// Same reports whether l and o say the same (nil: nothing), whatever hook
// said it.
func (l *Last) Same(o *Last) bool {
	if l == nil || o == nil {
		return l == o
	}
	return l.State == o.State && l.Since.Equal(o.Since) && l.Background == o.Background && l.Session == o.Session
}

// Last is the hooks' last word, nil if there's none or it needn't hold
// later: blocked, as you may answer with no hook to say so. Not with
// hooksOnly, for a harness whose hooks tell of every answer, as nothing
// else would (harness.Status.HooksOnly).
func (m *Machine) Last(hooksOnly bool) *Last {
	if !m.seenHook || m.exited || m.phase != "" {
		return nil
	}
	if m.hook == Working && (!m.failedAt.IsZero() && m.osc == Idle || m.osc == Error && m.oscSince.After(m.hookSince)) {
		return &Last{Error, m.lastChange(), m.lastEvent, m.bg, m.sessionID} // its turn failed, with no hook to end it
	}
	switch m.hook {
	case Blocked:
		if !hooksOnly {
			return nil
		}
		fallthrough
	case Idle, Waiting, Working, Error:
		return &Last{m.hook, m.hookSince, m.lastEvent, m.bg, m.sessionID}
	}
	return nil
}

// Restore takes the hooks up where l left them. It's for the caller to know
// that none was missed since.
func (m *Machine) Restore(l Last) {
	if m.seenHook || m.exited || m.phase != "" {
		return // it has heard newer
	}
	m.seenHook, m.hook, m.hookSince, m.lastEvent, m.bg, m.sessionID = true, l.State, l.Since, l.Event, l.Background, l.Session
}

// Apply feeds one signal into the machine. Signals should arrive in receive
// order.
func (m *Machine) Apply(sig Signal) {
	switch s := sig.(type) {
	case Hook:
		for _, e := range harness.OldDialect(s.Event, s.Input) {
			m.applyEvent(e, s.At)
		}
	case Event:
		m.applyEvent(s.Event, s.At)
	case OSC:
		m.applyOSC(s)
	case ChildExited:
		m.exited, m.phase = true, ""
		m.clearOSC()
	case Answered:
		if m.seenHook && m.hook == Blocked && m.osc == Working && !m.oscSince.After(m.hookSince) {
			m.hook, m.hookSince = Working, s.At
		}
	case BuildStarted:
		m.phase, m.exited = Building, false
	case Spawned:
		m.phase, m.exited = Starting, false
		m.spawnedAt, m.within = s.At, s.Within
		m.clearOSC()
	case BrokerRestart:
		*m = Machine{}
	}
}

// applyDetached takes an event of a session the harness keeps in the
// background, with no window. It says nothing of the one in the agent's
// window, whose own status does; but if it's the conversation the hooks told
// of until now, gone to the background, what they said last holds no longer:
// that status alone speaks until the window's next hook.
func (m *Machine) applyDetached(e harness.Event) {
	if m.osc == "" || !m.seenHook || m.exited || m.phase != "" {
		return
	}
	moved := e.Kind == harness.SessionStart && e.Source != "compact"
	if moved || e.SessionID != "" && e.SessionID == m.sessionID {
		m.seenHook, m.hook, m.bg, m.failedAt = false, "", 0, time.Time{}
	}
}

func (m *Machine) clearOSC() { m.osc, m.oscSince, m.oscMsg, m.oscKind = "", time.Time{}, "", "" }

// applyEvent is the event → state map (spike P3 "Event → state"), in neutral
// events.
func (m *Machine) applyEvent(e harness.Event, at time.Time) {
	// Rule 0: a subagent's events don't change the main state.
	if e.Subagent {
		return
	}
	if e.Detached {
		m.applyDetached(e)
		return
	}

	// Any main-session event proves the harness is running: it ends the
	// broker's starting phase and any earlier child_exited.
	restarted := !m.seenHook || m.exited || m.phase != ""
	m.seenHook, m.phase, m.exited = true, "", false
	m.lastEvent = e.Name

	if e.Kind == harness.RequestFailed && m.hook != Working {
		return // no turn is on: a request beside one
	}
	if e.Kind != harness.Other {
		m.failedAt = time.Time{}
	}
	next := State("")
	switch e.Kind {
	case harness.RequestFailed:
		m.failedAt = at // it may ask again; idle now is a failed turn
	case harness.SessionStart:
		if e.SessionID != "" {
			m.sessionID = e.SessionID // changes on /clear
		}
		if e.Source != "compact" { // compact can come mid-turn
			next = Idle
			m.bg = 0
		}
	case harness.PromptSubmitted, harness.ToolStart, harness.ToolEnd, harness.PermissionAnswered, harness.Busy:
		next = Working
	case harness.PermissionAsked, harness.Question:
		if !e.Late {
			next = Blocked // same frame as the dialog
		} else if m.hook == Working {
			// A backup that arrives 6 s after the prompt. Only use it if
			// the prompt's own event was missed, so it can't re-block an
			// agent that has since been interrupted or denied.
			next = Blocked
		}
	case harness.IdleNote:
		// 60 s after the turn ended. Background tasks may still be running.
		if m.hook != Waiting {
			next = Idle
		}
	case harness.TurnEnd:
		m.bg = e.Background
		if m.bg > 0 {
			next = Waiting // the harness starts its own turn when they finish
		} else {
			next = Idle
		}
	case harness.Interrupted:
		next = Idle // Esc, Ctrl-C, deny and Esc at a dialog: no turn end
	case harness.Error:
		next = Error // the next prompt clears it
	case harness.Compact:
		if e.Manual && e.Done {
			next = Idle
		} else if e.Manual {
			next = Working
		}
	case harness.SessionEnd:
		// clear and resume are followed by a SessionStart at once.
		if !e.Continues {
			next = Stopped
		}
	}
	// A (re)started session re-enters its state even when it equals the old
	// one, so a relaunch is never "already idle for minutes".
	if next != "" && (next != m.hook || restarted || e.Kind == harness.SessionStart) {
		m.hook, m.hookSince = next, at
	}
	if next != "" && next != Waiting && next != Idle {
		m.bg = 0
	}
}

// applyOSC maps the harness's status: working, blocked, error as named; idle and
// done are both idle; clear removes the record. A record that repeats the
// same class (working with a new msg) doesn't restart the settle or
// stable-idle clocks.
func (m *Machine) applyOSC(o OSC) {
	var next State
	switch o.State {
	case "working":
		next = Working
	case "blocked":
		next = Blocked
	case "idle", "done":
		next = Idle
	case "error":
		next = Error
	case "clear":
		m.clearOSC()
		return
	default:
		return
	}
	if next != m.osc {
		m.osc, m.oscSince = next, o.At
	}
	m.oscMsg, m.oscKind, m.oscBlocks = o.Msg, o.Kind, o.BlocksAlone
}

// Starting reports whether the broker spawned the harness and no hook has
// come from it since (some fire none until a prompt arrives).
func (m *Machine) Starting() bool { return m.phase == Starting && !m.exited }

// StartWithin is the last spawn's start timeout: past it the start is
// late (StartLate).
func (m *Machine) StartWithin() time.Duration {
	if m.within > 0 {
		return m.within
	}
	return StartTimeout
}

// StartLimit is how long after the spawn a start with no SessionStart
// turns to error (start_timeout).
func (m *Machine) StartLimit() time.Duration { return StartGiveUp * m.StartWithin() }

// StartLate reports whether the harness is still starting past its start
// timeout: still starting, not an error yet (that's StartLimit).
func (m *Machine) StartLate(now time.Time) bool {
	if !m.Starting() || m.spawnedAt.IsZero() {
		return false
	}
	d := now.Sub(m.spawnedAt)
	return d >= m.StartWithin() && d < m.StartLimit()
}

// State returns the combined state at now (PLAN §3):
//
//  1. A child_exited since the last hook or spawn → stopped.
//  2. The broker's own phases, building and starting, until the first hook;
//     starting for StartLimit with no SessionStart → error.
//  3. No hook yet (fresh machine or broker restart): the harness's own OSC
//     status, read when the broker adopted it, says; with no status either
//     → unknown (broker_restart).
//  4. A SessionEnd → stopped.
//  5. No OSC record → the hook state alone.
//  6. Hook and OSC agree → that state. Agreeing pairs: equal states;
//     waiting with OSC idle or working (a harness may show "N tasks
//     still running" as working while it waits); error with OSC idle or error.
//     OSC blocked for want of a login goes with error (after a 401, say),
//     and past the window makes idle hooks blocked.
//  7. They disagree, but the newer of the two changed less than
//     SettleWindow ago → the newer signal's state (turn-boundary race).
//  8. Past the window, the OSC change is newer than the hook change, and:
//     the hook says working or blocked and OSC says idle → idle (Esc on a
//     dialog fires no hook); or the hook says blocked and OSC says working →
//     working (after an approval no hook fires until the tool finishes);
//     or the hooks say blocked while the status still says working, as
//     some do for about 6 s after a prompt opens → blocked; or the
//     status says error, the newest word there is → error (a turn that
//     its service refused may fire no hook that ends it);
//     or the hooks say idle and the status says blocked → blocked (a question
//     the harness asks of its own accord, after its SessionStart too).
//     Also → error: the turn's last word is a failed model request and
//     the status went idle (some fire no hook when they give a turn up).
//     The other way round, idle hooks after a status that says error: the
//     last turn's failure, still shown → idle.
//     Any error with nothing new for ErrorFor → idle: the harness is at its
//     prompt (one says so with a hook then, the others with nothing).
//  9. Any other disagreement → unknown (hold).
func (m *Machine) State(now time.Time) State {
	s, _ := m.eval(now)
	return s
}

// Reason is why the agent is in State(now), for the states that have more
// than one cause: unknown, and a start-timer error.
func (m *Machine) Reason(now time.Time) Reason {
	_, r := m.eval(now)
	return r
}

func (m *Machine) eval(now time.Time) (State, Reason) {
	if m.exited {
		return Stopped, ReasonNone
	}
	if m.phase == Starting && !m.spawnedAt.IsZero() && now.Sub(m.spawnedAt) >= m.StartLimit() {
		return Error, ReasonStartTimeout
	}
	if m.phase != "" {
		return m.phase, ReasonNone
	}
	if !m.seenHook {
		if m.osc == "" {
			return Unknown, ReasonBrokerRestart
		}
		return m.osc, ReasonNone
	}
	if m.hook == Stopped {
		return Stopped, ReasonNone
	}
	s := m.combine(now)
	if s == Error && m.overIt(now) {
		return Idle, ReasonNone
	}
	if s == Unknown {
		return Unknown, ReasonSignalsDisagree
	}
	return s, ReasonNone
}

func (m *Machine) combine(now time.Time) State {
	h, o := m.hook, m.osc
	if o == "" {
		return h
	}
	if s, ok := agree(h, o); ok {
		return s
	}
	if o == Blocked && m.oscKind == "auth" {
		// The service refused its login (a 401): its turn is
		// over, and a minute on, as its hooks take it for idle, it still
		// waits for you.
		switch {
		case h == Error:
			return Error
		case h == Idle && now.Sub(m.lastChange()) >= SettleWindow:
			return Blocked
		}
	}
	oscNewer := m.oscSince.After(m.hookSince)
	if !m.failedAt.IsZero() && h == Working && o == Idle && (m.oscSince.After(m.failedAt) || now.Sub(m.failedAt) >= SettleWindow) {
		return Error // its last request failed, and it stopped asking
	}
	if now.Sub(m.lastChange()) < SettleWindow {
		if oscNewer {
			return o
		}
		return h
	}
	if oscNewer {
		switch {
		case (h == Working || h == Blocked) && o == Idle:
			return Idle
		case h == Blocked && o == Working:
			return Working
		case o == Error:
			return Error
		case h == Idle && o == Working:
			return Working // no hook tells of it: a shell command typed at its prompt, a compaction
		case h == Idle && o == Blocked:
			return Blocked // nor of this: a question of its own at its prompt, such as which permission mode to start with from now on
		}
	}
	if h == Idle && o == Error && !oscNewer {
		return Idle // a status may keep the last turn's failure, and it's at its prompt again
	}
	if m.oscBlocks && o == Blocked && (h == Working || h == Waiting || h == Idle) && !m.hookSince.After(m.oscSince) {
		return Blocked // a dialog fires no hook, so its status is the only word
	}
	if h == Blocked && o == Working && !oscNewer {
		// Some harnesses' status says blocked only about 6 s after the
		// hook for a prompt: the hook is the prompt. Answering it
		// fires the next hook (the tool's start, or a denial's stop).
		return Blocked
	}
	return Unknown
}

// overIt: a turn failed ErrorFor ago and the harness has been at its prompt
// since. The next task may work, or fails with its own reason; held until
// somebody types in the window, it would wait for good.
func (m *Machine) overIt(now time.Time) bool {
	failed := m.hook == Error || m.hook == Working && (!m.failedAt.IsZero() || m.osc == Error && m.oscSince.After(m.hookSince)) // with some only the status says so
	return failed && (m.osc == "" || m.osc == Idle || m.osc == Error) && now.Sub(m.lastChange()) >= ErrorFor
}

func agree(h, o State) (State, bool) {
	switch {
	case h == o:
		return h, true
	case h == Waiting && (o == Idle || o == Working):
		return Waiting, true
	case h == Error && (o == Idle || o == Error):
		return Error, true
	}
	return "", false
}

// Changed is when what its signals say last changed.
func (m *Machine) Changed() time.Time { return m.lastChange() }

// lastChange is when the hook or OSC class last changed.
func (m *Machine) lastChange() time.Time {
	if m.oscSince.After(m.hookSince) {
		return m.oscSince
	}
	return m.hookSince
}

// StableIdle reports whether delivery may type now (PLAN §3 guard 2): the
// combined state is idle (not waiting), the hook state is idle with no
// background tasks, the harness's own status (if any) is idle, both have been so
// for at least StableIdleFor. With no hook since a broker restart, that
// status stands for the hooks (it shows working while background tasks
// run). Whether you're typing in the pane is the caller's to check.
func (m *Machine) StableIdle(now time.Time) bool {
	if m.State(now) != Idle || m.bg != 0 {
		return false
	}
	if m.hook != Idle && !(!m.seenHook && m.osc == Idle) && !m.overIt(now) {
		return false
	}
	if m.osc != "" && m.osc != Idle && m.osc != Error { // an error it has got over (State)
		return false
	}
	last := m.lastChange()
	return now.Sub(last) >= StableIdleFor
}

// Free reports whether a message may be typed now: StableIdle, or as long at
// the prompt with nothing but background work running. A harness takes a
// prompt then as it does when idle, and that work may run for hours.
func (m *Machine) Free(now time.Time) bool {
	return m.StableIdle(now) || m.State(now) == Waiting && now.Sub(m.lastChange()) >= StableIdleFor
}

// AtDialog reports whether a dialog may be up: a key typed now could answer
// it. Any signal that says so counts, whatever the others say.
func (m *Machine) AtDialog(now time.Time) bool {
	st := m.State(now)
	return st == Blocked || st == Unknown && (m.hook == Blocked || m.osc == Blocked)
}

// BackgroundTasks is the number of background tasks (and session crons) the
// last Stop listed. Non-zero means the agent is waiting.
func (m *Machine) BackgroundTasks() int { return m.bg }

// SessionID is the harness session id from the last SessionStart (it
// changes on /clear; --resume needs the latest).
func (m *Machine) SessionID() string { return m.sessionID }

// LastEvent is the name of the last main-session hook.
func (m *Machine) LastEvent() string { return m.lastEvent }

// Msg is the harness's own status message (e.g. "Writing main.go", or the
// question it's blocked on), for display and progress updates.
func (m *Machine) Msg() string { return m.oscMsg }

// OSCKind is the kind of the harness's last blocked status (permission,
// question, auth), or "".
func (m *Machine) OSCKind() string { return m.oscKind }

// Status is the harness's own last status and since when, or "".
func (m *Machine) Status() (State, time.Time) { return m.osc, m.oscSince }
