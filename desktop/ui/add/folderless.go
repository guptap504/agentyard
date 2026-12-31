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

// folderless is the part of the dialog that adds an agent with no folder: an
// orchestrator, which manages agentyard and other agents for the user, and
// plans across their projects (it may have none yet), or a scratch agent.
type folderless struct {
	a    *app.App
	kind *ui.Signal[string] // the dialog's
	open *ui.Signal[bool]
	form *forms.Form
	name *ui.Signal[string]
	job  *job
	run  int
	shut func()
	was  string // the name it was given at first
}

func newFolderless(a *app.App, kind *ui.Signal[string], open *ui.Signal[bool]) *folderless {
	return &folderless{a: a, kind: kind, open: open, form: forms.New(a), name: ui.NewSignal(""), job: newJob()}
}

// reset is a fresh form: a name that's free, and every agent of this computer
// to manage.
func (o *folderless) reset() {
	o.run++
	o.job = newJob()
	o.suggest()
	all := []string{}
	for _, x := range forms.Manageable(o.a.Snap.Peek(), "") {
		if app.Host(x.Card) == "" {
			all = append(all, x.Address)
		}
	}
	o.form.Open("", "", core.Settings{Coordinates: all})
}

func (o *folderless) scratch() bool { return o.kind.Get() == app.KindScratch }

// named says that the name is the user's.
func (o *folderless) named() bool { return o.name.Peek() != o.was }

// suggest gives it a name that's free.
func (o *folderless) suggest() {
	base := "lead"
	if ui.Untrack(o.scratch) {
		base = "scratch"
	}
	name := base
	for i := 2; taken(o.a.Snap.Peek(), name); i++ {
		name = base + "-" + strconv.Itoa(i)
	}
	o.name.Set(name)
	o.was = name
}

// taken says that an agent of this computer or a machine has the name: one
// without a folder runs here. Another machine's agent may have it too.
func taken(snap core.Snapshot, name string) bool {
	for _, l := range snap.Links {
		if l.Host == name {
			return true
		}
	}
	return slices.ContainsFunc(app.Whole(snap.Agents), func(x core.Agent) bool { return x.Name == name && app.Host(x.Card) == "" })
}

func (o *folderless) nameProblem() string {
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
func (o *folderless) noSandbox() bool {
	return o.form.Machine.Loaded() && !slices.ContainsFunc(o.form.Machine.Get().Sandboxes, func(b core.Sandbox) bool { return b.Isolated && b.Available })
}

func (o *folderless) blocked() string {
	switch why := o.nameProblem(); {
	case why != "":
		return why
	case !o.form.Machine.Loaded():
		return ""
	case o.noSandbox():
		return forms.Upper(forms.Here()) + " has no sandbox for it yet."
	case forms.IsolationOf(o.form.Machine.Get(), o.form.Isolation.Get()) == "none":
		return "Choose a sandbox for it."
	}
	return o.form.Blocked()
}

func (o *folderless) submit() {
	j, run, a := o.job, o.run, o.a
	if j.busy.Peek() || !o.form.Machine.Ready() || ui.Untrack(o.blocked) != "" {
		return
	}
	v := o.form.Settings()
	r := core.OrchestratorRequest{Scratch: ui.Untrack(o.scratch), Name: strings.TrimSpace(o.name.Peek()), Description: v.Description, Coordinates: v.Coordinates,
		Harness: v.Harness, Model: v.Model, Isolation: v.Isolation, Auth: v.Auth, APIKey: v.APIKey}
	if r.Scratch {
		r.Coordinates = nil
	}
	ownBrowser := o.form.OwnBrowser()
	j.busy.Set(true)
	j.err.Set("")
	app.Go(a, func() (struct{}, error) { return struct{}{}, a.Core.AddOrchestrator(r) }, func(_ struct{}, err error) {
		j.busy.Set(false)
		showing := run == o.run && o.open.Peek()
		if err == nil {
			a.SetOwnBrowser(r.Name, ownBrowser)
		}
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

func (o *folderless) body() {
	kit.Section(icon.Harness, "Who it is", "", func() {
		kit.Field{Label: "Name", Icon: icon.Tag, Error: o.nameProblem, Hint: "How you, the command line and its window name it."}.Show(func() {
			kit.TextField(o.name, "Name", "").OnSubmit(o.submit).AutoFocus()
		})
		kit.Field{Label: "Description", Icon: icon.FileText, Hint: "What it's for, in a line. Optional."}.Show(func() {
			kit.TextField(o.form.Description, "Description", "what it's for")
		})
		o.form.Who()
	})
	ui.Show(o.scratch, func() { o.form.Contained(forms.ScratchPad, forms.InPlaceOfFolder) }, func() {
		o.form.Coordinated()
		o.form.Contained(forms.AlwaysContained, forms.InPlaceOfFolder)
	})
	o.form.Browser()
	ui.Show(o.noSandbox, func() {
		kit.Note(kit.Warn, icon.AlertTriangle, "No sandbox on this computer yet", "An agent with no folder needs a microVM, gVisor or a dev container. The steps under Isolation set one up.")
	})
	ui.Show(func() bool { return !o.scratch() }, o.may)
}

// may says what an orchestrator may do.
func (o *folderless) may() {
	kit.Section(icon.ShieldCheck, "What it may do", "", func() {
		for _, t := range []string{
			"Send the agents it manages tasks, and start, stop and restart them, even ones you stopped.",
			"Add and remove projects, change their settings, link agents, and pause or resume delivery.",
			"Ask first, in Messages: a new project, an agent it doesn't manage yet, settings that let an agent reach or do more, deleting an agent's VM and history, a restart that replaces a VM, and anything with no isolation. You approve or deny each.",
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

func (o *folderless) footer() {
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
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { o.open.Set(false) })
			kit.BusyButton(kit.Default, kit.MD, nil, "Add and start", j.busy, o.submit).Disabled(func() bool { return j.busy.Get() || !o.form.Machine.Loaded() || o.blocked() != "" })
		})
	})
}
