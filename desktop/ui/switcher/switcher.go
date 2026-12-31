// Package switcher is the list to go to an agent or one of its windows: ⌘L
// in the main window, and the launcher's panel. It knows neither: it takes
// what there is to choose from and what to do with a choice.
package switcher

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// Options is what a switcher shows and does. Its functions are read as
// bindings: the list follows the signals they read.
type Options struct {
	Mesh    func() core.Snapshot
	Windows func(agent string) []core.Window // the open ones, nil for none
	Here    func() string                    // the agent on screen, marked "here"; nil: none
	Choose  func(app.Target)
	Footer  func() // more at the footer's end
}

// Pick is the list, to show in a view (Pick.Show) or a dialog.
func Pick(o Options) kit.Pick {
	return kit.Pick{Label: "Agents", Placeholder: "Go to an agent…", Empty: "No agent matches.",
		Groups: func(q string) []kit.PickGroup { return groups(o, q) },
		Footer: func() {
			ui.Text("↵ go to")
			ui.Text("type to find a window too")
			ui.Spacer()
			if o.Footer != nil {
				o.Footer()
			}
		}}
}

type window struct {
	agent string
	w     core.Window
}

// groups: who needs you, then running, then not, each in the sidebar's
// order. A search ranks by the match, and the group with the best one comes
// first, so that Enter goes to it.
func groups(o Options, q string) []kit.PickGroup {
	q = strings.TrimSpace(q)
	mesh := o.Mesh()
	here := ""
	if o.Here != nil {
		here = o.Here()
	}
	all := app.Listed(mesh)
	found := kit.Ranked(slices.Concat(filter(all, true), filter(all, false)), q, words)

	var need, run, not kit.PickGroup
	need.Title, run.Title, not.Title = "Needs you", "Running", "Not running"
	tasks := kit.Ranked(app.Held(mesh), q, func(t wire.Task) string {
		return "task " + t.From + " " + t.To + " " + t.Summary + " " + t.TaskID
	})
	for _, x := range found {
		it := agentItem(mesh, x, here, o.Choose)
		switch {
		case x.State == state.Blocked || x.State == state.Error:
			need.Items = append(need.Items, it)
		case x.Running:
			run.Items = append(run.Items, it)
		default:
			not.Items = append(not.Items, it)
		}
	}
	for _, t := range tasks {
		what := map[bool]string{true: "approve", false: "accept"}[t.Held == "approval"]
		need.Items = append(need.Items, kit.PickItem{ID: "task:" + t.TaskID, Title: t.From + " → " + t.To, Detail: cut(first(t.Summary, t.Message)), Hint: what + "?",
			Icon: icon.Task, Run: func() { o.Choose(app.Target{Task: t.TaskID}) }})
	}
	var out []kit.PickGroup
	for _, g := range []kit.PickGroup{need, run, not} {
		if len(g.Items) > 0 {
			out = append(out, g)
		}
	}
	if q != "" && len(found) > 0 {
		best := "agent:" + found[0].Address
		if i := slices.IndexFunc(out, func(g kit.PickGroup) bool { return g.Items[0].ID == best }); i > 0 {
			g := out[i]
			out = slices.Insert(slices.Delete(out, i, i+1), 0, g)
		}
	}
	if len(out) == 1 && len(need.Items) == 0 {
		out[0].Title = "Agents"
	}
	if q == "" {
		return out
	}
	var wins []window
	for _, x := range app.Whole(all) { // a subagent has one window: itself
		for _, w := range o.Windows(x.Address) {
			wins = append(wins, window{x.Address, w})
		}
	}
	g := kit.PickGroup{Title: "Windows"}
	for _, w := range kit.Ranked(wins, q, func(w window) string { return "window " + w.agent + " " + first(w.w.Label, "shell") + " " + w.w.ID }) {
		ic, name := icon.Shell, "shell"
		if w.w.Agent {
			ic, name = icon.AgentWindow, "agent"
		}
		g.Items = append(g.Items, kit.PickItem{ID: "window:" + w.agent + "/" + w.w.ID, Title: w.agent + " › " + first(w.w.Label, name), Icon: ic,
			Run: func() { o.Choose(app.Target{Agent: w.agent, Window: w.w.ID}) }})
	}
	if len(g.Items) > 0 {
		out = append(out, g)
	}
	return out
}

func agentItem(mesh core.Snapshot, x core.Agent, here string, choose func(app.Target)) kit.PickItem {
	it := kit.PickItem{ID: "agent:" + x.Address, Title: strings.TrimSuffix(x.Address, "@"+app.Host(x.Card)), Label: x.Address, Badge: app.Host(x.Card), BadgeIcon: icon.Machine, Hint: first(x.Attention, string(x.State)),
		Dot: func() { app.StateDot(8, func() state.State { return x.State }) }, DotKey: string(x.State) + app.KindOf(x), Kind: app.IconOf(app.KindOf(x)),
		Run: func() { choose(app.Target{Agent: x.Address}) }}
	if x.Address == here {
		it.Mark = "here"
	}
	if x.Description != nil && *x.Description != "" || app.KindOf(x) == app.KindLead || app.KindOf(x) == app.KindScratch {
		it.Detail = app.Subtitle(mesh, x, "")
	}
	return it
}

// words is what a search finds an agent by.
func words(x core.Agent) string {
	d := ""
	if x.Description != nil {
		d = kit.Calm(*x.Description)
	}
	return strings.Join([]string{x.Name, x.Parent, app.Host(x.Card), string(x.State), app.KindOf(x), d}, " ")
}

func filter(xs []core.Agent, running bool) []core.Agent {
	return slices.DeleteFunc(slices.Clone(xs), func(x core.Agent) bool { return x.Running != running })
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func cut(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}
