package state

import (
	"encoding/json"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// SettleWindow is how long a disagreement between the hook state and
// Claude's OSC status is treated as a turn-boundary race rather than a real
// disagreement (PLAN §3: the two disagree for 5–20 ms at every boundary).
const SettleWindow = 250 * time.Millisecond

// StableIdleFor is how long an agent must have been idle before delivery may
// type into it (PLAN §3 guard 2). Not tunable to zero: Claude has been seen
// starting its own turn 26 ms after a Stop that listed no background tasks.
const StableIdleFor = 2 * time.Second

// Start timers (PLAN.md §8 "Start timers are the broker's"): from Spawned,
// a SessionStart should arrive within the harness's start timeout
// (Spawned.Within; StartTimeout by default) or the start is late (a
// warning: it may still come up, on a loaded machine), and must arrive
// within StartGiveUp times it or the agent is in error; after that
// SessionStart, a screen sample must show the input box within
// StartCheckFor, or a first-run dialog is up and the agent is blocked.
const (
	StartTimeout  = 15 * time.Second // 10 s, and up to 5 for the login shell's environment (guest.LoginEnvTimeout)
	StartGiveUp   = 4                // a start this many times its timeout without SessionStart is an error
	StartCheckFor = 5 * time.Second
)

// PromptShowsIn is how long after a PermissionRequest hook a screen sample
// shows the prompt, if it's still up.
const PromptShowsIn = time.Second

// Reason says why an agent is in its state, where that isn't obvious from
// the state alone. `list --json` shows it as state_reason.
type Reason string

const (
	ReasonNone            Reason = ""
	ReasonBrokerRestart   Reason = "broker_restart"   // unknown: no hook since the broker (re)started
	ReasonSignalsDisagree Reason = "signals_disagree" // unknown: hooks and Claude's status disagree past the settle window
	ReasonStartTimeout    Reason = "start_timeout"    // error: no SessionStart within StartGiveUp times the start timeout of the spawn
	ReasonStartDialog     Reason = "start_dialog"     // blocked: no input box within StartCheckFor of SessionStart
	ReasonNoInputBox      Reason = "no_input_box"     // blocked: the screen shows a dialog or menu, whatever the hooks say
	// error, with nothing running: the last start failed in a way that
	// retrying won't fix, so it isn't retried until something changes
	// (the spec, the template, free space, or agentyard up/open/restart).
	ReasonStartFailed Reason = "start_failed"
	ReasonNoDiskSpace Reason = "no_disk_space" // start_failed, for want of disk space
	// unknown, for an agent on another host (§7): the link to its host is
	// down, or up but that host doesn't share the agent with this one.
	ReasonLinkDown  Reason = "link_down"
	ReasonNotShared Reason = "not_shared"
)

// StartFailed reports whether r is a failed start's: the agent is shown
// as error but nothing runs it, as if stopped.
func (r Reason) StartFailed() bool { return r == ReasonStartFailed || r == ReasonNoDiskSpace }

// Signal is one input to a Machine. Every signal carries the host time it
// was received (guest clocks drift, so the host timestamps).
type Signal interface{ at() time.Time }

// Event is one neutral event from the agent's harness (its adapter
// translated the harness's own hook).
type Event struct {
	harness.Event
	At time.Time
}

// Hook is one hook in the wire's old dialect (Claude Code's event names
// and hook stdin JSON, harness.OldDialect), as an older guest sends it.
type Hook struct {
	Event string
	Input json.RawMessage
	At    time.Time
}

// OSC is Claude's own root program-status record (OSC 7501, app=claude-code,
// no id), as Rex reports it. State is working, blocked, idle, done, error or
// clear.
type OSC struct {
	State string
	Kind  string // permission | question | auth, for blocked
	Msg   string
	At    time.Time
	// BlocksAlone: the harness has no blocking hook (agy, P9), so its
	// OSC blocked is the only source of blocked and wins over a working,
	// waiting or idle hook state; and it reports every dialog, first-run
	// screens included, as blocked, so its idle means the prompt is up
	// (the start check passes).
	BlocksAlone bool
}

// ChildExited is Rex's child_exited for the agent's block: the exec, the VM
// or Rex went away. No hook fires in that case.
type ChildExited struct{ At time.Time }

// Box is the input-box classification from the screen parse (PLAN §3 guard 3).
type Box int

const (
	BoxUnknown Box = iota // no screen sample
	BoxEmpty              // one empty ❯ line between the rules: safe to type
	BoxText               // the box holds text, a paste chip or an open / or @ menu
	BoxNone               // no input box on screen: a dialog, menu or first-run screen
)

// Screen is one screen-parse sample.
type Screen struct {
	Box Box
	At  time.Time
}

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
func (s Screen) at() time.Time        { return s.At }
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

	osc       State // mapped OSC class; "" when there is no record
	oscSince  time.Time
	oscMsg    string
	oscKind   string
	oscBlocks bool // the last OSC record's BlocksAlone

	box   Box
	boxAt time.Time

	spawnedAt  time.Time     // the last Spawned, while starting
	within     time.Duration // its start timeout (0: StartTimeout)
	checkArmed bool          // the next SessionStart starts the start check
	checkSince time.Time     // that SessionStart; zero when no check is pending
}

// New returns a machine in the Unknown state.
func New() *Machine { return &Machine{} }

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
		m.checkArmed, m.checkSince = false, time.Time{}
		m.clearOSC()
		m.box = BoxUnknown
	case Screen:
		m.box, m.boxAt = s.Box, s.At
		// Any input box, empty or holding a human's text, means no dialog
		// is up: the start check has passed.
		if (s.Box == BoxEmpty || s.Box == BoxText) && !m.checkSince.IsZero() && !s.At.Before(m.checkSince) {
			m.checkSince = time.Time{}
		}
	case BuildStarted:
		m.phase, m.exited = Building, false
	case Spawned:
		m.phase, m.exited = Starting, false
		m.spawnedAt, m.within, m.checkArmed, m.checkSince = s.At, s.Within, true, time.Time{}
		m.clearOSC()
		m.box = BoxUnknown
	case BrokerRestart:
		*m = Machine{}
	}
}

func (m *Machine) clearOSC() { m.osc, m.oscSince, m.oscMsg, m.oscKind = "", time.Time{}, "", "" }

// applyEvent is the P3 event → state map (for Claude Code 2.1.351, spike
// P3 "Event → state"), in neutral events.
func (m *Machine) applyEvent(e harness.Event, at time.Time) {
	// Rule 0: a subagent's events don't change the main state.
	if e.Subagent {
		return
	}

	// Any main-session event proves the harness is running: it ends the
	// broker's starting phase and any earlier child_exited.
	restarted := !m.seenHook || m.exited || m.phase != ""
	m.seenHook, m.phase, m.exited = true, "", false
	m.lastEvent = e.Name

	next := State("")
	switch e.Kind {
	case harness.SessionStart:
		if m.checkArmed {
			m.checkArmed, m.checkSince = false, at
		}
		if e.SessionID != "" {
			m.sessionID = e.SessionID // changes on /clear
		}
		if e.Source != "compact" { // compact can come mid-turn
			next = Idle
			m.bg = 0
		}
	case harness.PromptSubmitted, harness.ToolStart, harness.ToolEnd, harness.PermissionAnswered, harness.Busy:
		next = Working
		m.checkSince = time.Time{} // it took a prompt: past the start check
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

// applyOSC maps Claude's status: working, blocked, error as named; idle and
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
	if o.BlocksAlone && next == Idle && !m.checkSince.IsZero() && !o.At.Before(m.checkSince) {
		m.checkSince = time.Time{} // its prompt is up: no dialog in the way
	}
}

// Starting reports whether the broker spawned the harness and no hook has
// come from it since (agy fires none until a prompt arrives).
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
//     status, read when the broker adopted it, says (a dialog on screen is
//     blocked as in 11); with no status either → unknown (broker_restart).
//  4. A SessionEnd → stopped.
//  5. A spawn's SessionStart more than StartCheckFor ago, and no screen
//     sample since showing an input box → blocked (a first-run dialog).
//  6. No OSC record → the hook state alone.
//  7. Hook and OSC agree → that state. Agreeing pairs: equal states;
//     waiting with OSC idle or working (Claude shows "N tasks still
//     running" as working while it waits); error with OSC idle or error.
//  8. They disagree, but the newer of the two changed less than
//     SettleWindow ago → the newer signal's state (turn-boundary race).
//  9. Past the window, the OSC change is newer than the hook change, and:
//     the hook says working or blocked and OSC says idle → idle (Esc on a
//     dialog fires no hook); or the hook says blocked and OSC says working →
//     working (after an approval no hook fires until the tool finishes).
//  10. Any other disagreement → unknown (hold).
//  11. Finally, a screen sample newer than the last state change that shows
//     no input box → blocked ("no box means blocked, whatever the hooks
//     say").
func (m *Machine) State(now time.Time) State {
	s, _ := m.eval(now)
	return s
}

// Reason is why the agent is in State(now), for the states that have more
// than one cause: unknown, a start-timer error, and screen-based blocked.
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
		if m.box == BoxNone && m.boxAt.After(m.oscSince) {
			return Blocked, ReasonNoInputBox
		}
		return m.osc, ReasonNone
	}
	if m.hook == Stopped {
		return Stopped, ReasonNone
	}
	if m.StartCheckPending() {
		// Still starting until the input box shows (or a prompt is taken);
		// a dialog in the way past 5 s is blocked.
		if now.Sub(m.checkSince) >= StartCheckFor {
			return Blocked, ReasonStartDialog
		}
		return Starting, ReasonNone
	}
	s := m.combine(now)
	if m.box == BoxNone && m.boxAt.After(m.lastChange()) && !(s == Blocked && m.BlockUnconfirmed()) { // that one's the prompt itself
		return Blocked, ReasonNoInputBox
	}
	if s == Unknown {
		return Unknown, ReasonSignalsDisagree
	}
	return s, ReasonNone
}

// StartCheckPending reports whether the start check is running: the
// harness the broker spawned has sent SessionStart, and no screen sample
// has shown an input box since. The broker samples the screen meanwhile.
func (m *Machine) StartCheckPending() bool { return !m.checkSince.IsZero() && !m.exited }

func (m *Machine) combine(now time.Time) State {
	h, o := m.hook, m.osc
	if o == "" {
		return h
	}
	if s, ok := agree(h, o); ok {
		return s
	}
	oscNewer := m.oscSince.After(m.hookSince)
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
		}
	}
	if m.oscBlocks && o == Blocked && (h == Working || h == Waiting || h == Idle) && !m.hookSince.After(m.oscSince) {
		return Blocked // agy: a dialog fires no hook, so its status is the only word
	}
	if m.BlockUnconfirmed() {
		// Claude's own status says blocked only about 6 s after the
		// PermissionRequest hook. Meanwhile the screen says whether the
		// prompt is still up (the broker reads it): the input box back
		// means it was answered.
		if (m.box == BoxEmpty || m.box == BoxText) && m.boxAt.Sub(m.hookSince) >= PromptShowsIn {
			return Working
		}
		return Blocked
	}
	return Unknown
}

// BlockUnconfirmed reports whether the hooks say blocked (a permission
// prompt or a question) while Claude's own status still says working, as
// it does for about 6 s after the prompt opens. The broker reads the
// screen meanwhile.
func (m *Machine) BlockUnconfirmed() bool {
	return m.seenHook && m.phase == "" && !m.exited && m.hook == Blocked && m.osc == Working && !m.oscSince.After(m.hookSince)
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

// lastChange is when the hook or OSC class last changed.
func (m *Machine) lastChange() time.Time {
	if m.oscSince.After(m.hookSince) {
		return m.oscSince
	}
	return m.hookSince
}

// StableIdle reports whether delivery may type now (PLAN §3 guard 2): the
// combined state is idle (not waiting), the hook state is idle with no
// background tasks, Claude's own status (if any) is idle, both have been so
// for at least StableIdleFor, and no newer screen sample shows text in the
// box or no box at all. With no hook since a broker restart, Claude's
// status stands for the hooks (it shows working while background tasks
// run). Guard 3 (the box is empty right before the send) is the caller's
// to check with a fresh sample.
func (m *Machine) StableIdle(now time.Time) bool {
	if m.State(now) != Idle || m.bg != 0 {
		return false
	}
	if m.hook != Idle && !(!m.seenHook && m.osc == Idle) {
		return false
	}
	if m.osc != "" && m.osc != Idle {
		return false
	}
	last := m.lastChange()
	if now.Sub(last) < StableIdleFor {
		return false
	}
	if (m.box == BoxText || m.box == BoxNone) && m.boxAt.After(last) {
		return false
	}
	return true
}

// BackgroundTasks is the number of background tasks (and session crons) the
// last Stop listed. Non-zero means the agent is waiting.
func (m *Machine) BackgroundTasks() int { return m.bg }

// SessionID is the harness session id from the last SessionStart (it
// changes on /clear; --resume needs the latest).
func (m *Machine) SessionID() string { return m.sessionID }

// LastEvent is the name of the last main-session hook.
func (m *Machine) LastEvent() string { return m.lastEvent }

// Msg is Claude's own status message (e.g. "Writing main.go", or the
// question it's blocked on), for display and progress updates.
func (m *Machine) Msg() string { return m.oscMsg }

// OSCKind is the kind of Claude's last blocked status (permission,
// question, auth), or "".
func (m *Machine) OSCKind() string { return m.oscKind }

// Screen returns the last screen sample and its time. BoxText means a human
// has unsent input in the box, which delivery must not type over.
func (m *Machine) Screen() (Box, time.Time) { return m.box, m.boxAt }
