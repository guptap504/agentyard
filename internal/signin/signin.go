// Package signin is what's said when a harness has no login an agent can
// use: what's wrong, every place that was looked in, and the ways out. The
// daemon works it out before any start (internal/daemon/signin.go), the
// same at every isolation level; the app and the command line show it.
package signin

import (
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// Need is why an agent has no login to start with, and what the user can
// do about it. Nothing in it is secret.
type Need struct {
	Agent   string `json:"agent,omitempty"`
	Harness string `json:"harness"`
	Label   string `json:"label"` // the harness, in a sentence
	State   State  `json:"state"`
	OS      string `json:"os"` // of the machine the login is reused on
	// Host is that machine, when it isn't the one asked ("": it is).
	Host string `json:"host,omitempty"`
	// Forward: the agent takes a login forwarded by the machine the user
	// works on too, so one made there does.
	Forward bool `json:"forward,omitempty"`
	// On names the machine whose login it is, where that's never the one the
	// agent runs on: in a space (config.Space), the computer that dials it.
	On string `json:"on,omitempty"`
	// Detail is what's wrong with the login that's there: when it ended,
	// or why it can't be reused.
	Detail string          `json:"detail,omitempty"`
	Places []harness.Place `json:"places,omitempty"`

	// Command is the whole command line that signs in on that machine ("":
	// not known, NotInstalled or Instead says why). Pick is what the user
	// chooses first; Command has the first of them.
	Command string `json:"command,omitempty"`
	// Argv is Command's, to run.
	Argv         []string             `json:"argv,omitempty"`
	Pick         []harness.SignInPick `json:"pick,omitempty"`
	Then         string               `json:"then,omitempty"`
	NotInstalled bool                 `json:"not_installed,omitempty"`
	Instead      string               `json:"instead,omitempty"`

	// For this agent only: how it's done in its window, or why it can't be.
	AgentHow string `json:"agent_how,omitempty"`
	AgentWhy string `json:"agent_why,omitempty"`
}

// State is what's wrong with the login.
type State string

const (
	Missing  State = "missing"
	Expired  State = "expired"
	Ending   State = "ending"   // too little of it is left to start with
	Refused  State = "refused"  // its service turned it away
	Unusable State = "unusable" // there, but not one agentyard can give an agent
)

// Computer names a machine by its OS: "this Mac", and "this computer"
// everywhere else. The app, the command line and the daemon's errors all
// say it with this.
func Computer(goos string) string {
	if goos == "darwin" {
		return "this Mac"
	}
	return "this computer"
}

// Where names the machine the login is reused on.
func (n *Need) Where() string {
	if n.On != "" {
		return n.On
	}
	if n.Host != "" {
		return n.Host
	}
	return Computer(n.OS)
}

// Title is what's wrong, in one line.
func (n *Need) Title() string {
	switch n.State {
	case Expired:
		return "The " + n.Label + " login on " + n.Where() + " has expired"
	case Ending:
		return "The " + n.Label + " login on " + n.Where() + " is about to expire"
	case Refused:
		return "The " + n.Label + " login on " + n.Where() + " was refused"
	case Unusable:
		return "The " + n.Label + " login on " + n.Where() + " can't be reused"
	}
	return "No " + n.Label + " login was found on " + n.Where()
}

// CanHere reports whether agentyard can run the sign-in there.
func (n *Need) CanHere() bool { return n.Instead == "" }

// CanAgent reports whether it can be signed in for the agent alone.
func (n *Need) CanAgent() bool { return n.AgentWhy == "" && n.AgentHow != "" }

// PlaceText is a place in words ("X-credentials in the macOS
// Keychain"). home, unless "", is shortened to ~.
func PlaceText(p harness.Place, home string) string {
	s := p.Name
	switch p.Kind {
	case harness.PlaceFile:
		if rest, ok := strings.CutPrefix(s, home); ok && home != "" && (strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, `\`)) {
			s = "~" + rest
		}
	case harness.PlaceItem:
		s += " in the " + p.Store
	case harness.PlaceEnv:
		s = "$" + s
	case harness.PlaceCommand:
		s = "the output of " + s
	}
	if p.Note != "" {
		s += " (" + p.Note + ")"
	}
	return s
}

// Group is the places of one kind, for a list that stays short: a harness
// may read dozens of variables. goos is their machine's: Windows has no
// login shell, and stores the variables itself.
func Group(ps []harness.Place, home, goos string) []string {
	var out, env []string
	at := -1
	for _, p := range ps {
		if p.Kind != harness.PlaceEnv {
			out = append(out, PlaceText(p, home))
			continue
		}
		if at < 0 {
			at = len(out)
			out = append(out, "")
		}
		if goos == "windows" {
			env = append(env, p.Name)
		} else {
			env = append(env, "$"+p.Name)
		}
	}
	if at >= 0 {
		more := ""
		if len(env) > 4 {
			more = fmt.Sprintf(" and %d more", len(env)-3)
			env = env[:3]
		}
		out[at] = strings.Join(env, ", ") + more + " in " + harness.EnvPlace(goos)
	}
	return out
}

// Text is Title with what's wrong and where was looked, in a sentence.
func (n *Need) Text(home string) string {
	s := n.Title()
	if n.Detail != "" {
		s += " (" + n.Detail + ")"
	}
	if g := Group(n.Places, home, n.OS); len(g) > 0 {
		s += ". Looked in: " + strings.Join(g, "; ")
	}
	return s
}

// Hint is what to do about it, for the command line: the exact command.
func (n *Need) Hint(addr string) string {
	var do []string
	switch {
	case n.Instead != "":
		do = append(do, n.Instead)
	case n.Command != "":
		on := ""
		if n.Host != "" {
			on = " on " + n.Host
		}
		do = append(do, "sign in"+on+" with "+n.Command+" (every agent that reuses the login gets it)")
	case n.NotInstalled:
		do = append(do, n.Label+" isn't installed on "+n.Where()+" yet: agentyard up "+addr+" in a terminal, or the app, installs it and signs in")
	}
	if n.CanAgent() {
		do = append(do, "or for this agent only, set auth: { "+n.Harness+": { mode: login } } for it in mesh.yaml")
	}
	return strings.Join(do, "; ") + "; " + addr + " starts by itself once the login is there"
}

// Error is a start that waits for a login.
type Error struct {
	Need *Need
	Home string
}

func (e *Error) Error() string { return e.Need.Text(e.Home) }

// Unwrap makes it the harness.ErrNoLogin it is.
func (e *Error) Unwrap() error { return harness.ErrNoLogin }
