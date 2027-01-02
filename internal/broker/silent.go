package broker

import (
	"time"

	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

// silentAfter is how long an agent at work may be silent before that's said.
// A long build or test run is silent too, so it's a mark and never an error.
const silentAfter = 15 * time.Minute

// hear notes a sign of life of an agent: its harness reports each tool it
// uses and each turn. Callers hold mu.
func (a *agent) hear(e hn.Event, now time.Time) {
	a.heard = now
	switch e.Kind {
	case hn.ToolStart:
		a.inTool = e.Tool
	case hn.ToolEnd, hn.PromptSubmitted, hn.TurnEnd, hn.Interrupted, hn.Error, hn.SessionStart:
		a.inTool = ""
	}
}

// silence is since when an agent at work has said nothing, once that's long:
// nil for one that did, or that waits for what it asked another agent.
// Callers hold mu.
func (b *Broker) silence(a *agent, st state.State, now time.Time) *registry.Silence {
	if st != state.Working || a.heard.IsZero() || now.Sub(a.heard) < silentAfter {
		return nil
	}
	for _, t := range b.tasks {
		if t.From == a.addr && t.open() {
			return nil
		}
	}
	return &registry.Silence{Since: a.heard, Tool: a.inTool}
}
