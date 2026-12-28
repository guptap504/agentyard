package forms

import (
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

// coordinate is one project to coordinate or not.
func (f *Form) coordinate(x core.Agent) {
	on := ui.NewSignal(slices.Contains(f.Coordinates.Peek(), x.Address))
	ui.Watch(on.Get, func(v, _ bool) {
		have := f.Coordinates.Peek()
		if v == slices.Contains(have, x.Address) {
			return
		}
		rest := slices.DeleteFunc(slices.Clone(have), func(t string) bool { return t == x.Address })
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
