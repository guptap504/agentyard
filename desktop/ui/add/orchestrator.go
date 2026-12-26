package add

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/config"
)

// orchestrator is the dialog that adds one: an agent with no project of its
// own that plans across the projects it coordinates and manages them for the
// user.
type orchestrator struct {
	a      *app.App
	form   *forms.Form
	name   *ui.Signal[string]
	coords *ui.Signal[[]string] // addresses
	job    *job
	run    int
	shut   func()
	was    [2]string // the name and projects it opened with
}

func newOrchestrator(a *app.App) *orchestrator {
	return &orchestrator{a: a, form: forms.New(a), name: ui.NewSignal(""), coords: ui.NewSignalFunc([]string(nil), nil), job: newJob()}
}

// reset is a fresh form: a name that's free, and every project of this
// computer.
func (o *orchestrator) reset() {
	o.run++
	o.job = newJob()
	snap := o.a.Snap.Peek()
	name := "lead"
	for i := 2; taken(snap, name); i++ {
		name = "lead-" + strconv.Itoa(i)
	}
	o.name.Set(name)
	var all []string
	for _, x := range snap.Agents {
		if x.Kind == "project" && app.Host(x.Card) == "" {
			all = append(all, x.Address)
		}
	}
	o.coords.Set(all)
	o.was = [2]string{name, strings.Join(all, ",")}
	o.form.Open("", "", core.Settings{})
}

// taken says that an agent of this computer or a machine has the name: an
// orchestrator runs here. Another machine's agent may have it too.
func taken(snap core.Snapshot, name string) bool {
	for _, l := range snap.Links {
		if l.Host == name {
			return true
		}
	}
	return slices.ContainsFunc(snap.Agents, func(x core.Agent) bool { return x.Name == name && app.Host(x.Card) == "" })
}

func (o *orchestrator) nameProblem() string {
	name := strings.TrimSpace(o.name.Get())
	switch {
	case name == "":
		return "Give it a name."
	case config.ValidName(name) != nil:
		return "Lowercase letters, digits and dashes, up to 40, starting with a letter or digit."
	case taken(o.a.Snap.Get(), name):
		return name + " is taken: pick another."
	}
	return kept(name)
}

// noSandbox says that this computer has nothing to contain it.
func (o *orchestrator) noSandbox() bool {
	return o.form.Machine.Loaded() && !slices.ContainsFunc(o.form.Machine.Get().Sandboxes, func(b core.Sandbox) bool { return b.Isolated && b.Available })
}

func (o *orchestrator) blocked() string {
	switch why := o.nameProblem(); {
	case why != "":
		return why
	case len(o.coords.Get()) == 0:
		return "Pick at least one project for it."
	case !o.form.Machine.Loaded():
		return ""
	case o.noSandbox():
		return forms.Upper(forms.Here()) + " has no sandbox for it yet."
	case forms.IsolationOf(o.form.Machine.Get(), o.form.Isolation.Get()) == "none":
		return "Choose a sandbox for it."
	}
	return o.form.Blocked()
}

func (o *orchestrator) submit() {
	j, run, a := o.job, o.run, o.a
	if j.busy.Peek() || !o.form.Machine.Ready() || ui.Untrack(o.blocked) != "" {
		return
	}
	v := o.form.Settings()
	r := core.OrchestratorRequest{Name: strings.TrimSpace(o.name.Peek()), Description: v.Description, Coordinates: slices.Clone(o.coords.Peek()),
		Harness: v.Harness, Model: v.Model, Isolation: v.Isolation, Auth: v.Auth, APIKey: v.APIKey}
	j.busy.Set(true)
	j.err.Set("")
	app.Go(a, func() (struct{}, error) { return struct{}{}, a.Core.AddOrchestrator(r) }, func(_ struct{}, err error) {
		j.busy.Set(false)
		showing := run == o.run && a.AddOrchestrator.Peek()
		switch {
		case err != nil && showing:
			j.err.Set(err.Error())
		case err != nil:
			a.Fail("Adding "+r.Name, err)
		case showing:
			o.shut()
			a.ShowAgent(r.Name)
			a.Open(r.Name)
		default:
			a.ToastGo(ui.Toast{ID: "add:" + r.Name, Type: "success", Title: "Added " + r.Name + ": it's starting", Action: "Show", OnAction: func() { a.ShowAgent(r.Name) }})
		}
	})
}

func (o *orchestrator) dialog() {
	keep, shut := forms.Keep(o.a, o.a.AddOrchestrator, "Discard this orchestrator?", "What you chose for it isn't kept.", func() bool {
		return !o.job.busy.Peek() && (o.form.Changed() || o.was != [2]string{o.name.Peek(), strings.Join(o.coords.Peek(), ",")})
	})
	o.shut = shut
	kit.Dialog{Title: "Add an orchestrator", Icon: icon.Lead, Width: 780, Keep: keep, DescriptionOf: func() string {
		return "An agent with no project of its own: it asks the agents it coordinates about their projects, plans across them and sends each its part. It also manages agentyard for you. It goes in " + meshFile(o.a.Snap.Get()) + "."
	}, Body: func() {
		ui.Column().Style(kit.Wide, s.Gap(24)).Children(o.body)
	}, Footer: o.footer}.Show(o.a.AddOrchestrator)
}

func (o *orchestrator) projects() []core.Agent {
	return slices.DeleteFunc(slices.Clone(o.a.Snap.Get().Agents), func(x core.Agent) bool { return x.Kind != "project" })
}

func (o *orchestrator) body() {
	kit.Section(icon.Lead, "Its projects", "It asks their agents about their code, sends them tasks, and may start, stop and restart them, on this computer or another. It gets no copy of their folders, so it can't change them itself.", func() {
		ui.Show(func() bool { return len(o.projects()) == 0 }, func() {
			ui.Text("Add a project first: an orchestrator coordinates projects.").Style(kit.Muted, s.FontSize(14))
		}, func() {
			ui.Box().Role(ui.RoleGroup).Label("Its projects").Style(kit.Wide, s.Columns(s.Repeat(2, s.Fr(1))), s.Gap(8)).Children(func() {
				ui.For(o.projects, func(x core.Agent) string { return x.Address }, o.project)
			})
		})
	})
	kit.Section(icon.Harness, "Who it is", "", func() {
		kit.Field{Label: "Name", Icon: icon.Tag, Error: o.nameProblem, Hint: "How you, the command line and its window name it."}.Show(func() {
			kit.TextField(o.name, "Name", "lead").OnSubmit(o.submit).AutoFocus()
		})
		kit.Field{Label: "Description", Icon: icon.FileText, Hint: "What it's for, in a line. Optional."}.Show(func() {
			kit.TextField(o.form.Description, "Description", "e.g. Plans releases across the web app and its API")
		})
		o.form.Who()
	})
	o.form.Contained("It runs in a sandbox of its own, always: it can change agentyard for you, so never without isolation.", "no project folders (it asks their agents)")
	ui.Show(o.noSandbox, func() {
		kit.Note(kit.Warn, icon.AlertTriangle, "No sandbox on this computer yet", "An orchestrator needs a microVM, gVisor or a dev container. The steps under Isolation set one up.")
	})
	kit.Section(icon.ShieldCheck, "What it may do", "", func() {
		for _, t := range []string{
			"Send its projects tasks, and start, stop and restart their agents, even ones you stopped.",
			"Add and remove projects, change their settings, link agents, and pause or resume delivery.",
			"Ask first, in Messages: deleting an agent's VM and history, a restart that replaces a VM, and anything with no isolation. You approve or deny each.",
			"Never: manage itself, your machines, the daemon, or anyone's login.",
		} {
			ui.Row().Style(kit.Wide, s.Align(s.Start), s.Gap(8), s.FontSize(14), kit.Muted).Children(func() {
				ui.Text("•")
				ui.Text(t).Style(kit.Grow)
			})
		}
		ui.Text("Everything it does is in Activity, under its name, with its reason.").Style(kit.Small)
	})
}

// project is one to coordinate or not.
func (o *orchestrator) project(x core.Agent) {
	on := ui.NewSignal(slices.Contains(o.coords.Peek(), x.Address))
	ui.Watch(on.Get, func(v, _ bool) {
		have := o.coords.Peek()
		if v == slices.Contains(have, x.Address) {
			return
		}
		rest := slices.DeleteFunc(slices.Clone(have), func(t string) bool { return t == x.Address })
		if v {
			rest = append(rest, x.Address)
		}
		o.coords.Set(rest)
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

func (o *orchestrator) footer() {
	j := o.job
	ui.Column().Style(kit.Wide, s.Gap(8)).Children(func() {
		kit.ErrorBox(func() string { return j.err.Get() })
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			ui.Row().Style(kit.Row, kit.Grow, s.Gap(6), s.FontSize(12)).Children(func() {
				ui.Dynamic(func() {
					if j.busy.Get() {
						ui.Text("You can close this: it's added and started all the same.").Style(kit.Muted)
					} else if why := o.blocked(); why != "" {
						ui.Icon(icon.AlertTriangle).Style(kit.I14, s.TextColor(kit.Amber))
						ui.Text(why).Style(s.TextColor(kit.Amber))
					}
				})
			})
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { o.a.AddOrchestrator.Set(false) })
			kit.BusyButton(kit.Default, kit.MD, nil, "Add and start", j.busy, o.submit).Disabled(func() bool { return j.busy.Get() || !o.form.Machine.Loaded() || o.blocked() != "" })
		})
	})
}
