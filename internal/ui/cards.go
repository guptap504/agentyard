package ui

import (
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

// Window is one window of an agent's Rex session: the agent's own
// (its harness), a shell, an editor…
type Window struct {
	ID     string
	Label  string
	Active bool // the session's active window
}

// Look is an agent's session as a preview shows it: its windows and the
// last lines of one of them.
type Look struct {
	Windows []Window
	Window  string   // the ID of the window read
	Lines   []string // its last lines, as text
}

// Running reports whether the agent has something running: a session to
// attach to, and something to stop. An agent whose start failed (error,
// start_failed) has nothing. Unknown counts as running: the daemon knows
// which agents are stopped, and unknown is one it hasn't heard from since
// it restarted (broker_restart), whose session and VM go on.
func Running(c registry.Card) bool {
	switch c.State {
	case state.Stopped:
		return false
	case state.Error:
		return c.StateReason == nil || !state.Reason(*c.StateReason).StartFailed()
	case state.Unknown:
		return !Away(c)
	}
	return true
}

// Away says that the agent is on another machine that hasn't been heard from
// (its link is down, or its card hasn't come yet): it isn't known to run, nor
// to have stopped.
func Away(c registry.Card) bool {
	if c.State != state.Unknown || c.StateReason == nil {
		return false
	}
	why := state.Reason(*c.StateReason)
	return why == state.ReasonLinkDown || why == state.ReasonNotShared
}

// NeedsYou reports whether the agent waits for a person: at a prompt or
// dialog, or holding a task for your accept or approval.
func NeedsYou(c registry.Card) bool {
	if c.State == state.Blocked {
		return true
	}
	return c.Inbox != nil && c.Inbox.AwaitingAccept+c.Inbox.AwaitingApproval > 0
}
