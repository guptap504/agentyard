package versions

import (
	"context"
	"fmt"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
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
	// Release asks for one version (nil: it can't be).
	Release func(ctx context.Context, get harness.Fetch, version string) (harness.Release, error)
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
	// Of is the harness that it's the plugin of (plugins.go). take has this
	// process use a version of it, has says whether that's here.
	Of   string
	take func(version string) error
	has  func(version string) bool
}

// check says what's wrong with a release that was read off the network.
func (t Tool) check(rel harness.Release) error {
	if t.Of != "" {
		if !plugins.IsScript(rel.Version) {
			return fmt.Errorf("%.80q is no version of a plugin", rel.Version)
		}
		return nil
	}
	return rel.Check()
}

var tools []Tool

// Keep has t looked after beside the harnesses. It's for an init.
func Keep(t Tool) { tools = append(tools, t) }

func toolOf(a harness.Adapter) Tool {
	in := a.Info()
	return Tool{Name: in.Name, Label: in.Label, BuiltIn: harness.BuiltIn(in), Min: in.MinVersion, Newest: in.Newest, Release: in.Release, How: "with a stand-in for the model"}
}

func all() []Tool {
	var out []Tool
	for _, a := range harness.All() {
		if p, ok := pluginOf(a); ok { // first, so its program is tried with the newest
			out = append(out, p)
		}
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
	h, plugin := harness.IsPlugin(name)
	a, ok := harness.Get(h)
	if !ok {
		return Tool{}, false
	}
	if plugin {
		return pluginOf(a)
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
