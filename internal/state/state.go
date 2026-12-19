// Package state is the agent state model (PLAN.md §3): the set of states an
// agent can be in, and a deterministic machine that combines the four state
// signals (agentyard hooks, Claude's OSC 7501 status, Rex child_exited and the
// screen parse) into one state.
package state

import (
	"fmt"
	"strings"
)

// State is an agent's combined state, as shown by `agentyard list` and used by
// delivery (§3).
type State string

const (
	Stopped  State = "stopped"  // not running (never started, SessionEnd, or its block exited)
	Building State = "building" // its template is being built before a spawn
	Starting State = "starting" // spawned, no SessionStart yet
	Idle     State = "idle"     // at the prompt, nothing running
	Waiting  State = "waiting"  // at the prompt, but background tasks will start a turn by themselves
	Working  State = "working"  // in a turn
	Blocked  State = "blocked"  // a permission prompt, question or dialog: never type into it
	Error    State = "error"    // the last turn failed (StopFailure)
	Unknown  State = "unknown"  // no daemon, broker just restarted, or the signals disagree
)

// All lists every state in display order.
var All = []State{Stopped, Building, Starting, Idle, Waiting, Working, Blocked, Error, Unknown}

// Valid reports whether s is one of All.
func (s State) Valid() bool {
	for _, v := range All {
		if s == v {
			return true
		}
	}
	return false
}

// Parse returns the State named by s.
func Parse(s string) (State, error) {
	st := State(strings.TrimSpace(s))
	if !st.Valid() {
		names := make([]string, len(All))
		for i, v := range All {
			names[i] = string(v)
		}
		return "", fmt.Errorf("unknown state %q (one of %s)", s, strings.Join(names, ", "))
	}
	return st, nil
}
