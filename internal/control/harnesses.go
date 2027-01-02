package control

import (
	"context"
	"fmt"

	"github.com/guptap504/agentyard/internal/versions"
)

// MethodHarnesses is the coding agents that a machine has, and those there are
// to add, for a UI: HarnessesParams → HarnessesAnswer (a Harnesser daemon
// only). Each machine has its own: which, at which version, by which script,
// and from which repositories. They're the user's alone to change: no agent
// has a call for it.
const MethodHarnesses = "harnesses"

// Harnesses actions.
const (
	HarnessesList    = "list"     // Installed
	HarnessesLibrary = "library"  // what there is to add: Library, looked for again with Now
	HarnessesAdd     = "add"      // the one named Name
	HarnessesRemove  = "remove"   // Name, which no agent is
	HarnessesVersion = "version"  // agents that are Name stay on Version, "" for the newest that works
	HarnessesLook    = "look"     // look for newer ones of all of them now
	HarnessesReview  = "review"   // what Files are, as Name: Review
	HarnessesFiles   = "files"    // those of Name's script: Files
	HarnessesWrite   = "write"    // Files are Name's from now on, added if it isn't here
	HarnessesRestore = "restore"  // Name is the shared one again
	HarnessesFrom    = "from"     // they come from the repository Repo too
	HarnessesNotFrom = "not_from" // or not any more
	// HarnessesEverywhere has all the machines, this one and those it dials,
	// do with Name as Host does, or get them from Repo too. That's once: each
	// is on its own again from then on.
	HarnessesEverywhere = "everywhere"
	HarnessesChoice     = "choice" // what was chosen of Name: Choice
	HarnessesTake       = "take"   // do as Choice says
)

// HarnessesParams is one harnesses call.
type HarnessesParams struct {
	Action  string            `json:"action"`
	Host    string            `json:"host,omitempty"` // the machine ("": this one)
	Name    string            `json:"name,omitempty"`
	Version string            `json:"version,omitempty"`
	Repo    string            `json:"repo,omitempty"`
	Files   map[string][]byte `json:"files,omitempty"`
	Now     bool              `json:"now,omitempty"`
	Choice  *versions.Choice  `json:"choice,omitempty"`
}

// HarnessesAnswer is its answer.
type HarnessesAnswer struct {
	Installed []versions.Listed `json:"installed,omitempty"`
	Library   *versions.Library `json:"library,omitempty"`
	Files     map[string][]byte `json:"files,omitempty"`
	Review    *HarnessReview    `json:"review,omitempty"`
	Choice    *versions.Choice  `json:"choice,omitempty"`
}

// HarnessReview is what a script that isn't in use says, or what's wrong with
// it.
type HarnessReview struct {
	versions.Shared
	Problem  string `json:"problem,omitempty"`
	Replaces bool   `json:"replaces,omitempty"` // one of its name that's here
}

// Harnesser is a daemon that has them.
type Harnesser interface {
	Harnesses(ctx context.Context, p HarnessesParams) (HarnessesAnswer, error)
}

func handleHarnesses(ctx context.Context, d Daemon, decode func(any) error) (any, error) {
	r, ok := d.(Harnesser)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", MethodHarnesses)
	}
	var p HarnessesParams
	if err := decode(&p); err != nil {
		return nil, err
	}
	return r.Harnesses(ctx, p)
}

// Harnesses runs a harnesses call.
func (c *Client) Harnesses(ctx context.Context, p HarnessesParams) (HarnessesAnswer, error) {
	var r HarnessesAnswer
	err := c.call(ctx, MethodHarnesses, p, &r)
	return r, err
}
