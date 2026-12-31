package forms

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// What Contained says of an agent with no folder.
const (
	AlwaysContained = "It runs in a sandbox of its own, always: it can change agentyard for you, so never without isolation."
	ScratchPad      = "It has no folder to work in, so it always runs in a sandbox, and works in that."
	InPlaceOfFolder = "no project folders"
)

// Manageable are the agents that an orchestrator may manage: those with a
// folder, and this computer's scratch agents.
func Manageable(m core.Snapshot, but string) []core.Agent {
	return slices.DeleteFunc(slices.Clone(m.Agents), func(x core.Agent) bool {
		return x.Address == but || string(x.Kind) != app.KindProject && (string(x.Kind) != app.KindScratch || app.Host(x.Card) != "")
	})
}

// whatItIs says whether an agent with no folder manages others, and changes it.
func (f *Form) whatItIs() {
	at := kit.Bind(func() string {
		if f.leads.Get() {
			return app.KindLead
		}
		return app.KindScratch
	}, func(v string) {
		me := f.agent.Peek()
		if v == app.KindLead && len(f.Coordinates.Peek()) == 0 { // those it works with already, at first
			m := f.a.Snap.Peek()
			f.Coordinates.Set(slices.DeleteFunc(slices.Clone(m.Peers[me]), func(p string) bool {
				return !slices.ContainsFunc(Manageable(m, me), func(x core.Agent) bool { return x.Address == p })
			}))
		}
		f.leads.Set(v == app.KindLead)
	})
	kit.Section(icon.Agent, "What it is", "", func() {
		kit.Segments(at, "What it is", []kit.Option{{Value: app.KindScratch, Label: "Scratch", Icon: icon.Scratch}, {Value: app.KindLead, Label: "Orchestrator", Icon: icon.Lead}})
		ui.Text(func() string {
			was := f.was.Coordinates != nil
			switch leads := f.leads.Get(); {
			case leads && !was:
				return "It will manage agentyard and the agents picked below for you. Its links in Peers go: no agent sends an orchestrator tasks. It takes effect on its next start."
			case leads:
				return "It manages agentyard and the agents picked below for you."
			case was:
				return "It will manage no agents, and nothing of agentyard. Link it with others in Peers. It takes effect on its next start."
			}
			return "It has no folder and manages no agents. Link it with others in Peers."
		}).Style(kit.Small)
	})
}

// Coordinated chooses the agents an orchestrator manages: in mesh.yaml its
// coordinates. None is fine, it can take some on later.
func (f *Form) Coordinated() {
	projects := func() []core.Agent {
		return Manageable(f.a.Snap.Get(), f.agent.Get())
	}
	kit.Section(icon.Lead, "Agents it manages", "Optional. It sends them tasks, asks them about their code, and may start, stop and restart them, on this computer or another. It gets no copy of their folders, so it can't change them itself.", func() {
		ui.Show(func() bool { return len(projects()) == 0 }, func() {
			ui.Text("There are no agents yet. It can add them for you: ask it to, once it runs.").Style(kit.Muted, s.FontSize(14))
		}, func() {
			ui.Show(func() bool { return len(projects()) > 1 }, func() { f.pickAll(projects) })
			box := ui.Box().Role(ui.RoleGroup).Label("Agents it manages").Style(kit.Wide, s.Columns(s.Repeat(2, s.Fr(1))), s.Gap(8))
			box.Children(func() {
				// By what a row shows: agents change all the time.
				ui.For(func() (out []coordinate) {
					for _, x := range projects() {
						out = append(out, coordinateOf(x))
					}
					return out
				}, func(x coordinate) string { return x.address }, f.coordinate)
			})
			ui.Show(func() bool { return len(f.Coordinates.Get()) == 0 }, func() {
				ui.Text("None picked: it starts on its own. Pick some in its settings later, or ask it to add or take on agents; you approve each in Messages.").Style(kit.Small)
			})
		})
	})
}

// pickAll picks every agent at once, or none.
func (f *Form) pickAll(projects func() []core.Agent) {
	picked := func() (n, of int) {
		have := f.Coordinates.Get()
		for _, x := range projects() {
			of++
			if slices.Contains(have, x.Address) {
				n++
			}
		}
		return n, of
	}
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
		ui.Text(func() string { n, of := picked(); return fmt.Sprintf("%d of %d picked", n, of) }).Style(kit.Grow, kit.Small)
		all := func() bool { n, of := picked(); return n == of }
		kit.TurnButton(kit.Outline, kit.XS, func() string {
			if all() {
				return "Select none"
			}
			return "Select all"
		}, func() {
			var have []string // none leaves out what isn't listed too
			if !ui.Untrack(all) {
				have = slices.Clone(f.Coordinates.Peek())
				for _, x := range ui.Untrack(projects) {
					if !slices.Contains(have, x.Address) {
						have = append(have, x.Address)
					}
				}
			}
			f.Coordinates.Set(have)
		})
	})
}

// coordinate is an agent to coordinate or not, as its row says it.
type coordinate struct{ address, name, detail string }

func coordinateOf(x core.Agent) coordinate {
	c := coordinate{x.Address, x.Name, app.Host(x.Card)}
	if c.detail == "" {
		c.detail = "here"
	}
	if x.Description != nil {
		c.detail += " · " + *x.Description
	}
	return c
}

func (f *Form) coordinate(x coordinate) {
	on := kit.Bind(func() bool { return slices.Contains(f.Coordinates.Get(), x.address) }, func(v bool) {
		rest := slices.DeleteFunc(slices.Clone(f.Coordinates.Peek()), func(t string) bool { return t == x.address })
		if v {
			rest = append(rest, x.address)
		}
		f.Coordinates.Set(rest)
	})
	ui.Column().Style(kit.Wide, s.Padding(10), s.BorderWidth(1), s.Radius(10), s.Dynamic(func() s.Attr {
		if on.Get() {
			return s.Of(s.BorderColor(s.Hex("#0ea5e999")), s.Background(s.Hex("#0ea5e91a")))
		}
		return s.BorderColor(s.Palette.Border)
	})).Children(func() { kit.Checkbox(on, x.name, x.detail).Label(x.address) })
}
