package add

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/config"
)

// dialog adds an agent: first what kind, then the rest. What was filled in
// goes along when another kind is chosen.
type dialog struct {
	a    *app.App
	kind *ui.Signal[string] // app.KindProject, KindScratch or KindLead
	open *ui.Signal[bool]
	p    *project
	o    *folderless
}

func newDialog(a *app.App) *dialog {
	d := &dialog{a: a, kind: ui.NewSignal(app.KindProject), p: newProject(a)}
	d.open = d.p.open
	d.o = newFolderless(a, d.kind, d.open)
	return d
}

func (d *dialog) project() bool { return d.kind.Get() == app.KindProject }

// busy says that one is being checked or added, as what the dialog is now.
func (d *dialog) busy() bool {
	return d.p.check.Busy.Get() || d.p.job.busy.Get() || d.o.job.busy.Get()
}

// choose makes it another kind.
func (d *dialog) choose(kind string) {
	was := d.kind.Peek()
	if kind == was {
		return
	}
	named := d.o.named()
	d.kind.Set(kind)
	switch {
	case kind == app.KindProject:
		if named {
			d.p.name.Set(d.o.name.Peek())
		}
		d.p.form.Carry(d.o.form)
		return
	case was == app.KindProject:
		d.o.form.Carry(d.p.form)
		if name := strings.TrimSpace(d.p.name.Peek()); name != "" {
			d.o.suggest()
			d.o.name.Set(name)
			return
		}
	}
	if !named {
		d.o.suggest()
	}
}

func (d *dialog) show() {
	a := d.a
	ui.Watch(a.AddProject.Get, func(to, _ *app.AddProject) {
		if to != nil {
			d.kind.Set(app.KindProject)
			if to.Kind != "" {
				d.kind.Set(to.Kind)
			}
			d.p.reset(to.Host)
			d.o.reset()
		}
		d.open.Set(to != nil)
		if to != nil && to.Pick && to.Host == "" {
			d.p.pick()
		}
	})
	ui.Watch(d.open.Get, func(on, was bool) {
		if was && !on && a.AddProject.Peek() != nil {
			kit.NextFrame(func() { // unless it asked, and stays
				if !d.open.Peek() {
					a.AddProject.Set(nil)
				}
			})
		}
	})
	d.dialog()
}

func (d *dialog) dialog() {
	p, o := d.p, d.o
	keep, shut := forms.Keep(d.a, d.open, "Discard this agent's settings?", "What you chose for it isn't kept.", func() bool {
		if ui.Untrack(d.busy) {
			return false
		}
		return p.plan.Peek().Token != "" || p.form.Changed() || strings.TrimSpace(p.name.Peek()) != "" || o.form.Changed() || o.named()
	})
	p.shut, o.shut = shut, shut
	planned := func() bool { return d.project() && p.planned() }
	title := func() string {
		switch {
		case planned():
			return "Add " + config.Address{Name: p.plan.Get().Name, Host: p.host()}.String() + "?"
		case d.project():
			return "Add a project"
		case o.scratch():
			return "Add a scratch agent"
		}
		return "Add an orchestrator"
	}
	kit.Dialog{Title: "Add an agent", Icon: icon.AddProject, Width: 780, Keep: keep, TitleOf: title, DescriptionOf: func() string {
		switch {
		case planned() && p.stopped && asksNew(p.plan.Get()):
			return "Its folder asks for more than your defaults allow. Nothing is added until you answer."
		case planned():
			return "Nothing in the folder changes. All of it can be changed later in the agent's settings."
		case d.project():
			return "Its folder is all it needs: the rest has defaults, and can be changed later. Nothing in the folder changes."
		case o.scratch():
			return "An agent with an empty workspace, for a question or an experiment. Its files stay in its sandbox, on this computer, and go when you delete that."
		}
		return "An agent that manages agentyard and your other agents for you, plans work across their projects and sends each its part. It runs on this computer."
	}, Body: func() {
		ui.Column().Style(kit.Wide, s.Gap(20)).Children(func() {
			ui.Show(func() bool { return !planned() }, d.kinds)
			ui.Show(d.project, p.body, func() { ui.Column().Style(kit.Wide, s.Gap(24)).Children(o.body) })
		})
		p.follow()
	}, Footer: func() { ui.Show(d.project, p.footer, o.footer) }}.Show(d.open)
}

// kinds is the choice of what to add.
func (d *dialog) kinds() {
	at := kit.Bind(d.kind.Get, d.choose)
	ui.RadioGroup(func() {
		for _, k := range []struct {
			kind, name, says string
		}{
			{app.KindProject, "Project", "Works in a folder"},
			{app.KindScratch, "Scratch", "An empty workspace, no folder"},
			{app.KindLead, "Orchestrator", "Manages your other agents"},
		} {
			ui.RadioBase(at, k.kind).Label(k.name).Description(k.says).Disabled(d.busy).
				Style(kit.Row, s.Basis(0), s.Grow(1), s.MinWidth(0), s.Justify(s.Start), s.Align(s.Start), s.Gap(10), s.Padding(10, 12), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
					s.Hover(s.Background(kit.AccentHalf)), s.Checked(s.BorderColor(s.Hex("#0ea5e999")), s.Background(s.Hex("#0ea5e91a")))).Children(func() {
				ui.Icon(app.IconOf(k.kind)).Style(kit.I16, kit.Muted, s.Margin(2, 0, 0, 0))
				ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
					ui.Text(k.name).Style(s.FontSize(14), s.FontWeight(s.Medium))
					ui.Text(k.says).Style(kit.Small)
				})
			})
		}
	}).Label("What to add").Style(kit.Row, kit.Wide, s.Gap(8), s.Align(s.Stretch))
}
