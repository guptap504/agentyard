package versions

import (
	"context"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// Tool is what's kept at its newest version that works here: each harness,
// and what else registers (Keep).
type Tool struct {
	Name, Label string
	// BuiltIn is what a machine starts with, and Min the oldest that this
	// agentyard can run ("": any).
	BuiltIn harness.Release
	Min     string
	// Newest asks its publisher (nil: it stays at the built-in version).
	Newest func(ctx context.Context, get harness.Fetch) (harness.Release, error)
	// Every is how often it's asked (0: daily).
	Every time.Duration
	// How it's tried, for people.
	How string
	// Then is when a version that passed is used ("": from agents' next start).
	Then string
	// Sure: its try tells by itself a version that fails from a machine on
	// which nothing would pass, so it isn't run again.
	Sure bool
	// End ends what a try that was killed may have left running, by its
	// folder.
	End func(ctx context.Context, dir string)
}

var tools []Tool

// Keep has t looked after beside the harnesses. It's for an init.
func Keep(t Tool) { tools = append(tools, t) }

func toolOf(a harness.Adapter) Tool {
	in := a.Info()
	return Tool{Name: in.Name, Label: in.Label, BuiltIn: harness.BuiltIn(in), Min: in.MinVersion, Newest: in.Newest, How: "with a stand-in for the model"}
}

func all() []Tool {
	var out []Tool
	for _, a := range harness.All() {
		out = append(out, toolOf(a))
	}
	return append(out, tools...)
}

func get(name string) (Tool, bool) {
	for _, t := range tools {
		if t.Name == name {
			return t, true
		}
	}
	a, ok := harness.Get(name)
	if !ok {
		return Tool{}, false
	}
	return toolOf(a), true
}

// then says when a version that passed is used.
func (t Tool) then() string {
	if t.Then == "" {
		return "agents use it from their next start"
	}
	return t.Then
}

func (t Tool) every() time.Duration {
	if t.Every == 0 {
		return lookEvery
	}
	return t.Every
}

// inUse is the version agents use of t.
func (t Tool) inUse() string { return harness.InUse(t.Name, t.BuiltIn.Version) }
