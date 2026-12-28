package broker

import "github.com/guptap504/agentyard/internal/state"

// action is what delivery does with the head of an agent's queue.
type action int

const (
	actHold  action = iota // keep it queued and look again later
	actDrop                // drop it: a reply the sender has already read
	actSpawn               // start the agent with the envelope as its first prompt
	actAsk                 // raise an ask badge and hold until accepted (or no longer needed)
	actSend                // type it now
)

func (a action) String() string {
	return [...]string{"hold", "drop", "spawn", "ask", "send"}[a]
}

// presence is whether a human is at the agent's pane (§3 "Human active").
// It comes from your keys, as the app and agentyard attach report them,
// never from the screen.
type presence int

const (
	notFocused   presence = iota // no app or attached terminal shows the agent's pane
	focusedStill                 // shown, but you haven't typed in it for Options.TypingQuiet
	humanActive                  // shown, and you typed in it just now
)

// decision is everything delivery knows when it decides. It is filled in
// steps: the pane's fields only matter when the agent is idle.
type decision struct {
	Seen             bool // a reply the sender already read (§3 guard 8)
	AwaitingApproval bool // approval_required and not yet approved
	Paused           bool // agentyard pause holds it (all delivery, or its trace)
	CanSpawn         bool // local, with a harness adapter

	State  state.State
	Reason state.Reason

	Policy   string // inbound: auto | ask | queue
	Presence presence
	Accepted bool // agentyard accept
	// Deferred: agentyard defer put it back until the agent is idle and
	// nobody is at the pane; Away says nobody has been for DeferQuiet.
	Deferred bool
	Away     bool
	// Forced: you pressed Send now. Dialog says one may be up, and Settling
	// that it has only just started: its input box may not be there yet.
	Forced, Dialog, Settling bool

	Alive  bool // the agent block hasn't exited (guard 1)
	Free   bool // at its prompt for 2 s, whatever runs in the background (guard 2)
	Unsent bool // you left text in its input box (guard 3: keys with no Enter after them)
}

// decide applies the §3 target-state table, the inbound policy table and
// the send guards, in that order. It returns the action and why.
func decide(d decision) (action, string) {
	if d.Seen {
		return actDrop, "the sender already read this reply"
	}
	if d.AwaitingApproval {
		return actHold, "awaiting agentyard approve"
	}
	if d.Forced {
		return decideForced(d)
	}
	if d.Paused {
		return actHold, pausedWhy
	}
	switch d.State {
	case state.Stopped:
		if !d.CanSpawn {
			return actHold, "stopped, and agentyard can't start this agent here"
		}
		return actSpawn, "not running: start it with the message"
	case state.Building, state.Starting:
		return actHold, string(d.State)
	case state.Working:
		return actHold, "working: deliver at the next stable idle"
	case state.Blocked:
		return actHold, "blocked: never type into a dialog"
	case state.Error:
		return actHold, "error: queued, badge raised"
	case state.Unknown:
		return actHold, "unknown (" + string(d.Reason) + "): hold until a hook settles it"
	case state.Idle, state.Waiting: // at its prompt; waiting: background tasks run, which a message needn't wait for
	default:
		return actHold, "state " + string(d.State)
	}

	// At its prompt: the inbound policy, unless you handed it over (agentyard accept)
	// or put it off (agentyard defer: typed once you've left the pane).
	switch {
	case d.Accepted:
	case d.Deferred:
		if !d.Away || d.Presence != notFocused {
			return actHold, "deferred by you: typed in once nobody has been at the pane for a while (agentyard accept hands it over now)"
		}
	default:
		switch policyCell(d.Policy, d.Presence) {
		case actAsk:
			return actAsk, "you're at the pane: " + d.Policy + " asks first (agentyard accept)"
		case actHold:
			return actHold, "inbound queue: held until you hand over (agentyard accept)"
		}
	}

	// The guards on every send.
	switch {
	case !d.Alive:
		return actHold, "the agent's pane has exited"
	case !d.Free:
		return actHold, "not idle for 2 s yet"
	case d.Unsent:
		return actHold, "you've typed in its window without sending it: held until you press Enter or Ctrl-C there, or for 5 minutes after your last key"
	}
	return actSend, "idle, guards passed"
}

// decideForced is Send now: past the pause, the policy and what the agent is
// doing (a harness queues what's typed during a turn). Only what can't take
// the message holds it: a dialog, which its Enter would answer, and an agent
// that isn't up.
func decideForced(d decision) (action, string) {
	switch {
	case d.State == state.Stopped && d.CanSpawn:
		return actSpawn, "not running: start it with the message"
	case d.State == state.Stopped:
		return actHold, "stopped, and agentyard can't start this agent here"
	case d.State == state.Building, d.State == state.Starting, d.Reason == state.ReasonStartTimeout, d.Settling:
		return actHold, "sent by you: typed in once it has started"
	case d.Dialog:
		return actHold, "sent by you: typed in once the question in its window is answered"
	case !d.Alive:
		return actHold, "the agent's pane has exited"
	}
	return actSend, "sent by you"
}

// policyCell is the §3 inbound policy table.
//
//	Policy | human active | focused, box empty and still | not focused
//	auto   | ask          | send                         | send
//	ask    | ask          | ask                          | send
//	queue  | hold         | hold                         | send
func policyCell(policy string, p presence) action {
	if p == notFocused {
		return actSend
	}
	switch policy {
	case "ask":
		return actAsk
	case "queue":
		return actHold
	default: // auto
		if p == humanActive {
			return actAsk
		}
		return actSend
	}
}
