package control

import (
	"context"
	"fmt"

	"github.com/guptap504/agentyard/internal/pluginindex"
	"github.com/guptap504/agentyard/internal/versions"
)

// MethodHarnesses is the coding agents that the user has, and those there are
// to add, for a UI: HarnessesParams → HarnessesAnswer (a Harnesser daemon
// only). They're the user's alone to change: no agent has a call for it.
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
	HarnessesAway    = "away"     // how the other machines do with them: Away
	HarnessesFrom    = "from"     // they come from the repository Repo too
	HarnessesNotFrom = "not_from" // or not any more
)

// MethodFollowHarnesses is what a machine is told that the user's computer
// dials: HarnessChoices → {}. It's for a link only.
const MethodFollowHarnesses = "follow_harnesses"

// HarnessChoices are those of the computer that says them.
type HarnessChoices struct {
	Choices []versions.Choice `json:"choices"`
	// Repos are the repositories they come from there (nil: an older one).
	Repos *pluginindex.Repos `json:"repos,omitempty"`
}

// HarnessesParams is one harnesses call.
type HarnessesParams struct {
	Action  string            `json:"action"`
	Name    string            `json:"name,omitempty"`
	Version string            `json:"version,omitempty"`
	Repo    string            `json:"repo,omitempty"`
	Files   map[string][]byte `json:"files,omitempty"`
	Now     bool              `json:"now,omitempty"`
}

// HarnessesAnswer is its answer.
type HarnessesAnswer struct {
	Installed []versions.Listed `json:"installed,omitempty"`
	Library   *versions.Library `json:"library,omitempty"`
	Files     map[string][]byte `json:"files,omitempty"`
	Review    *HarnessReview    `json:"review,omitempty"`
	Away      []HarnessAway     `json:"away,omitempty"`
}

// HarnessReview is what a script that isn't in use says, or what's wrong with
// it.
type HarnessReview struct {
	versions.Shared
	Problem  string `json:"problem,omitempty"`
	Replaces bool   `json:"replaces,omitempty"` // one of its name that's here
}

// HarnessAway is a coding agent on another machine that isn't as it is here.
type HarnessAway struct {
	Host string          `json:"host"`
	Name string          `json:"name"`
	Is   versions.Status `json:"is"`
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
