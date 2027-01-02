package app

import (
	"maps"
	"slices"

	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/state"
)

// A subagent (web/review) is an agent with a view of its own: its page, its
// terminal, its start and stop are as any agent's. It works in its main
// agent's session and folder, so what belongs to those, the tab bar, the panes
// and the shells, is the main agent's, whichever of the two is on screen.

// KindSub is what KindOf calls a subagent.
const KindSub = "subagent"

// KindOf is what an agent is to the user: its card's Kind, or KindSub.
func KindOf(x core.Agent) string {
	if x.Parent != "" {
		return KindSub
	}
	return string(x.Kind)
}

// MainOf is the address of the agent that has the one at addr as a subagent, or
// addr.
func MainOf(addr string) string { return config.MainOf(addr) }

// Whole leaves out subagents: for what's about folders, links, access and
// whatever else a whole agent has.
func Whole(xs []core.Agent) []core.Agent {
	return slices.DeleteFunc(slices.Clone(xs), func(x core.Agent) bool { return x.Parent != "" })
}

// A subagent that works on several tasks at once has instances: its first has
// its address, and the others that run are agents too (web/report#2), with a
// tab each. Elsewhere they're one agent.

// SubsOf are the subagents of the agent at main, in the sidebar's order.
func SubsOf(s core.Snapshot, main string) []core.Agent {
	return slices.DeleteFunc(crewOf(s, main), func(x core.Agent) bool { return x.InstanceOf != "" })
}

// crewOf are they with their instances.
func crewOf(s core.Snapshot, main string) []core.Agent {
	return slices.DeleteFunc(slices.Clone(s.Agents), func(x core.Agent) bool { return x.Parent == "" || x.Parent != main })
}

// FirstOf is the address of the subagent that the one at addr is an instance
// of, or addr.
func FirstOf(addr string) string { return config.FirstOf(addr) }

// InstancesOf are the further instances of the subagent at addr that run.
func InstancesOf(s core.Snapshot, addr string) []core.Agent {
	return slices.DeleteFunc(slices.Clone(s.Agents), func(x core.Agent) bool { return x.InstanceOf == "" || x.InstanceOf != addr })
}

// ShowSub goes to a subagent: to the instance of it that's on screen, or to one
// that runs if its first doesn't.
func (a *App) ShowSub(addr string) {
	if v := a.View.Peek(); v.Kind == Agent && v.Agent != addr && FirstOf(v.Agent) == addr {
		addr = v.Agent
	} else if x := a.PeekAgent(addr); x != nil && !x.Running {
		if more := InstancesOf(a.Snap.Peek(), addr); len(more) > 0 {
			addr = more[0].Address
		}
	}
	a.ShowAgent(addr)
}

// urgency is how much a state asks for the user's eye.
func urgency(s state.State) int {
	return map[Tone]int{ToneBlocked: 6, ToneError: 5, ToneStarting: 4, ToneWorking: 3, ToneIdle: 2, ToneStopped: 1}[ToneOf(s)]
}

// Foremost is the agent among xs whose state is the most urgent, the first of
// those.
func Foremost(xs []core.Agent) *core.Agent {
	var out *core.Agent
	for i := range xs {
		if out == nil || urgency(xs[i].State) > urgency(out.State) {
			out = &xs[i]
		}
	}
	return out
}

const foldedPref = "folded-subagents"

// Fold hides an agent's subagents in the sidebar, or shows them again.
func (a *App) Fold(agent string, on bool) {
	m := maps.Clone(a.Folded.Peek())
	if m == nil {
		m = map[string]bool{}
	}
	if delete(m, agent); on {
		m[agent] = true
	}
	a.Folded.Set(m)
	core.SetPref(a.Core, foldedPref, m)
}

// ---- the tab bar

// Bar is the tab bar over an agent. A subagent has one tab, its own, and can
// have no others; one that works on several tasks at once has one for each
// instance that runs, which are nowhere else. Its agent's tabs have none of them.
type Bar struct {
	Tabs []Tab
	At   int // the tab on screen, -1 for the page of an agent that isn't running
}

func subID(addr string) string { return "sub:" + addr }

func barOf(s core.Snapshot, main Open, view View) Bar {
	b, id := Bar{Tabs: main.Named()}, main.Shown()
	if at := MainOf(view.Agent); view.Agent != at {
		b.Tabs, id = nil, subID(view.Agent)
		for _, x := range crewOf(s, at) {
			if FirstOf(x.Address) == FirstOf(view.Agent) && (x.Running || x.Address == view.Agent) {
				b.Tabs = append(b.Tabs, Tab{ID: subID(x.Address), Sub: x.Address})
			}
		}
	}
	b.At = slices.IndexFunc(b.Tabs, func(t Tab) bool { return t.ID == id && id != "" })
	return b
}

// Bar is the tab bar over agent as it is while that's on screen. It follows it.
func (a *App) Bar(agent string) Bar {
	return barOf(a.Snap.Get(), a.Tabs(MainOf(agent)), View{Kind: Agent, Agent: agent})
}

// PeekBar is Bar outside a binding.
func (a *App) PeekBar(agent string) Bar {
	return barOf(a.Snap.Peek(), a.PeekTabs(MainOf(agent)), View{Kind: Agent, Agent: agent})
}

// closeSub stops an instance of a subagent, which closes its tab. One at work is
// asked about first.
func (a *App) closeSub(agent string) {
	x := a.PeekAgent(agent)
	stop := func() {
		if a.View.Peek() == (View{Kind: Agent, Agent: agent}) {
			for _, t := range a.PeekBar(agent).Tabs {
				if t.Sub != agent {
					a.ShowAgent(t.Sub)
					break
				}
			}
		}
		if x := a.PeekAgent(agent); x != nil && x.Running {
			which := agent
			if x.InstanceOf == "" && len(InstancesOf(a.Snap.Peek(), agent)) > 0 {
				which = config.OnlyFirst(agent) // its tab is its own: the others work on
			}
			a.Act("Stopping "+agent, func() error { return a.Core.Stop(which) }, func() { a.AgentEnded(agent, true) })
		}
	}
	if x == nil || ToneOf(x.State) != ToneWorking {
		stop()
		return
	}
	a.Confirm(Confirm{Title: "Stop " + agent + "?", Body: "It's working on a task, which then fails. The others go on.", Action: "Stop", Run: stop})
}
