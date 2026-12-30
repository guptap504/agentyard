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

// AlwaysContained and InPlaceOfFolder are what Contained says of an
// orchestrator, which has no project of its own.
const (
	AlwaysContained = "It runs in a sandbox of its own, always: it can change agentyard for you, so never without isolation."
	InPlaceOfFolder = "no project folders (it asks their agents)"
)

// Coordinated chooses the agents an orchestrator manages: its projects, in
// mesh.yaml its coordinates. None is fine, it can take some on later.
func (f *Form) Coordinated() {
	projects := func() []core.Agent {
		return slices.DeleteFunc(slices.Clone(f.a.Snap.Get().Agents), func(x core.Agent) bool { return x.Kind != "project" })
	}
	kit.Section(icon.Lead, "Agents it manages", "Optional. It sends them tasks, asks them about their code, and may start, stop and restart them, on this computer or another. It gets no copy of their folders, so it can't change them itself.", func() {
		ui.Show(func() bool { return len(projects()) == 0 }, func() {
			ui.Text("There are no agents yet. It can add them for you: ask it to, once it runs.").Style(kit.Muted, s.FontSize(14))
		}, func() {
			ui.Show(func() bool { return len(projects()) > 1 }, func() { f.pickAll(projects) })
			box := ui.Box().Role(ui.RoleGroup).Label("Agents it manages").Style(kit.Wide, s.Columns(s.Repeat(2, s.Fr(1))), s.Gap(8))
			box.Children(func() {
				ui.For(projects, func(x core.Agent) string { return x.Address }, f.coordinate)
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

// coordinate is one project to coordinate or not.
func (f *Form) coordinate(x core.Agent) {
	on := kit.Bind(func() bool { return slices.Contains(f.Coordinates.Get(), x.Address) }, func(v bool) {
		rest := slices.DeleteFunc(slices.Clone(f.Coordinates.Peek()), func(t string) bool { return t == x.Address })
		if v {
			rest = append(rest, x.Address)
		}
		f.Coordinates.Set(rest)
	})
	where := app.Host(x.Card)
	if where == "" {
		where = "here"
	}
	detail := where
	if x.Description != nil {
		detail += " · " + *x.Description
	}
	ui.Column().Style(kit.Wide, s.Padding(10), s.BorderWidth(1), s.Radius(10), s.Dynamic(func() s.Attr {
		if on.Get() {
			return s.Of(s.BorderColor(s.Hex("#0ea5e999")), s.Background(s.Hex("#0ea5e91a")))
		}
		return s.BorderColor(s.Palette.Border)
	})).Children(func() { kit.Checkbox(on, x.Name, detail).Label(x.Address) })
}
