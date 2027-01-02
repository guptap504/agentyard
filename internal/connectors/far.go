package connectors

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// An account is used on the machine it lives on. An agent of another machine
// has its own machine ask that one, so neither the script nor the sign-in
// leaves it, and it decides by what the user gave the agent there.

// What one machine asks of another.
const (
	FarList   = "list"   // Has: the accounts that Agent may use
	FarDetail = "detail" // Tool: one tool of Call.Connector, with all it takes
	FarUse    = "use"    // Text, or Asks: nothing was done, the user has to say yes first
)

// FarCall is an agent's use of accounts on another machine.
type FarCall struct {
	Agent string `json:"agent"`
	// On is the machine the account lives on, if that's not the one asked but
	// one that it dials.
	On   string `json:"on,omitempty"`
	What string `json:"what"`
	Call Call   `json:"call,omitzero"`
	// Approved: the user said yes to Call, as Asks gave it.
	Approved bool `json:"approved,omitempty"`
}

// FarAnswer is its answer.
type FarAnswer struct {
	Has []Usable `json:"has,omitempty"` // each with On, if it's not on the one asked
	// Away are machines that couldn't be asked for what the agent has there.
	Away []string    `json:"away,omitempty"`
	Tool *UsableTool `json:"tool,omitempty"`
	Asks bool        `json:"asks,omitempty"`
	Text string      `json:"text,omitempty"`
	// Error is why a call that was made failed.
	Error string `json:"error,omitempty"`
	// Call is the one made, or to be approved, and the rest what the user
	// reads of it.
	Call  Call   `json:"call,omitzero"`
	Title string `json:"title,omitempty"`
	About string `json:"about,omitempty"`
	Shown string `json:"shown,omitempty"`
	Write bool   `json:"write,omitempty"`
}

// Has says whether agent has an account here by that name.
func (s *Set) Has(agent, connector string) bool {
	_, _, err := s.theirs(agent, Call{Connector: connector})
	return err == nil
}

// SplitFar splits the name of an account on another machine, work mail@devbox.
// The account's own may have an @, as an address does.
func SplitFar(name string) (connector, on string, ok bool) {
	i := strings.LastIndexByte(name, '@')
	if i <= 0 || i == len(name)-1 {
		return name, "", false
	}
	return strings.TrimSpace(name[:i]), strings.TrimSpace(name[i+1:]), true
}

// Answer does what another machine asks, for agent, as the user gave it access
// here: web@laptop.
func (s *Set) Answer(ctx context.Context, agent string, c FarCall) (a FarAnswer, err error) {
	switch c.What {
	case FarList:
		s.Freshen(ctx, agent)
		a.Has, err = s.For(agent)
		return a, err
	case FarDetail:
		a.Tool, err = s.Detail(agent, c.Call.Connector, c.Call.Tool)
		return a, err
	case FarUse:
	default:
		return a, fmt.Errorf("this agentyard doesn't know how to %q with an account: update it", c.What)
	}
	if c.Approved && c.Call.Script == "" {
		return a, fmt.Errorf("what was approved can't be read, so nothing was done")
	}
	if !c.Approved {
		c.Call.Script, c.Call.ID = "", ""
	}
	call, err := s.May(agent, c.Call)
	if err != nil {
		return a, err
	}
	a.Call, a.Title, a.About, a.Shown, a.Write = call, call.Title, call.About, call.Shown, call.Write
	if call.Asks && !c.Approved {
		a.Asks = true
		return a, s.Signed(ctx, call)
	}
	if a.Text, err = s.Run(ctx, call); err != nil {
		a.Error = err.Error()
	}
	return a, nil
}

// KeepFar takes what agents on those machines may do from all but these.
// Agents are named with their machine: web@laptop.
func (s *Set) KeepFar(hosts, agents []string) error {
	return s.Keep(func(a string) bool {
		_, at, far := strings.Cut(a, "@")
		return !far || !slices.Contains(hosts, at) || slices.Contains(agents, a)
	})
}
