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
type presence int

const (
	notFocused   presence = iota // no Rex app client, or the agent block isn't focused
	focusedStill                 // focused, but the box is empty and unchanged across two samples
	humanActive                  // focused, and the box holds input or just changed
	sampling                     // focused, but there's no older sample to compare with yet
)

// decision is everything delivery knows when it decides. It is filled in
// steps: the screen fields only matter when the agent is idle.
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

	Alive      bool      // the agent block hasn't exited (guard 1)
	StableIdle bool      // guard 2
	Box        state.Box // a fresh read of the input box (guard 3)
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
	case state.Waiting:
		return actHold, "waiting on background tasks: it will start a turn by itself"
	case state.Blocked:
		return actHold, "blocked: never type into a dialog"
	case state.Error:
		return actHold, "error: queued, badge raised"
	case state.Unknown:
		return actHold, "unknown (" + string(d.Reason) + "): hold until a hook settles it"
	case state.Idle:
	default:
		return actHold, "state " + string(d.State)
	}

	// Idle: the inbound policy, unless you handed it over (agentyard accept)
	// or put it off (agentyard defer: typed once you've left the pane).
	switch {
	case d.Accepted:
	case d.Deferred:
		if !d.Away || d.Presence != notFocused {
			return actHold, "deferred by you: typed in once nobody has been at the pane for a while (agentyard accept hands it over now)"
		}
	default:
		if d.Presence == sampling {
			return actHold, "sampling the input box for a human"
		}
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
	case !d.StableIdle:
		return actHold, "not idle for 2 s yet (or background tasks are running)"
	case d.Box == state.BoxText:
		return actHold, "unsent input in the input box"
	case d.Box != state.BoxEmpty:
		return actHold, "no empty input box on screen"
	}
	return actSend, "idle, guards passed"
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
