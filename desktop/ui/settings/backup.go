package settings

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// back asks where the settings are to be saved, and saves them there.
func back(a *app.App) {
	type saved struct {
		path string
		left []string
	}
	app.Go(a, func() (v saved, err error) {
		if v.path, err = a.Sys.SaveAs("Back up agentyard's settings", core.BackupName(time.Now())); v.path != "" && err == nil {
			v.left, err = a.Core.SaveBackup(v.path)
		}
		return v, err
	}, func(v saved, err error) {
		switch {
		case err != nil:
			a.Fail("Backing up settings", err)
			return
		case v.path == "":
			return
		}
		a.CloseToast("act:Backing up settings")
		t := ui.Toast{ID: "backup", Type: "success", Title: "Settings backed up", Description: v.path, Action: "Show", OnAction: func() {
			a.Act("Showing the file", func() error { return a.Sys.Reveal(v.path) })
		}}
		if len(v.left) > 0 {
			t.Description, t.Timeout = "Left out, as they are or may be secret, and to be given again on another computer: "+app.Files(v.left), -1
		}
		a.Toast(t)
	})
}

// The answers to whose id this computer has from then on.
const (
	replaces = "replaces"
	beside   = "beside"
)

// importing is Import settings… until it's answered.
type importing struct {
	a    *app.App
	i    *app.Import
	who  *ui.Signal[string]
	call *app.Call
}

// importDialog says what importing a backup does, and does it.
func importDialog(a *app.App) {
	now := ui.NewSignal[*importing](nil) // kept as it closes, for its way out
	open := kit.Bind(func() bool { return a.ImportSettings.Get() != nil }, func(on bool) {
		if !on {
			a.ImportSettings.Set(nil)
		}
	})
	ui.Watch(a.ImportSettings.Get, func(i, _ *app.Import) {
		if i == nil {
			return
		}
		q := &importing{a: a, i: i, who: ui.NewSignal(beside), call: a.NewCall()}
		if i.Plan.TakeID {
			q.who.Set(replaces)
		}
		now.Set(q)
	})
	with := func(fn func(*importing)) func() {
		return func() {
			ui.DynamicOn(now.Get, func(q *importing) {
				if q != nil {
					fn(q)
				}
			})
		}
	}
	kit.Dialog{Title: "Import settings?", Icon: icon.FolderOpen, Width: 560,
		Keep:   func() bool { q := now.Peek(); return q != nil && q.call.Busy.Peek() },
		Body:   with((*importing).body),
		Pinned: with(func(q *importing) { kit.ErrorBox(q.call.Err.Get, 6) }),
		Footer: with(func(q *importing) {
			kit.Button(kit.Outline, kit.MD, nil, "Cancel", func() { a.ImportSettings.Set(nil) }).Disabled(q.call.Busy.Get).AutoFocus() // nothing goes for an Enter pressed once too often
			kit.BusyButton(kit.Default, kit.MD, nil, "Import", q.call.Busy, q.run)
		}),
	}.Show(open)
}

func (q *importing) body() {
	p := q.i.Plan
	ui.Text("From " + p.Computer + ", " + p.Made.Local().Format("2 January 2006 15:04") + ", agentyard " + p.Agentyard +
		". It takes the place of the agents, machines, links and choices here. What it replaces is kept, in the replaced folder beside mesh.yaml.").Style(kit.Wide)
	kit.Note(kit.Warn, icon.TriangleAlert, "", "Import only a file that you made yourself: it says what agents run and what they may reach.")
	ui.Column().Role(ui.RoleList).Label("What's in it").Style(kit.Wide, s.Gap(4), s.FontSize(14)).Children(func() {
		for _, x := range p.Agents {
			row(icon.Agent, x.Address, x.Folder, x.Missing)
		}
		for _, m := range p.Machines {
			row(icon.Machine, m, "", false)
		}
		if len(p.Agents)+len(p.Machines) == 0 {
			ui.Text("It has no agents and no machines.").Style(kit.Small)
		}
	})
	note := func(tone kit.Tone, ic *ui.SVG, title, body string, names []string) {
		if len(names) > 0 {
			kit.Note(tone, ic, title, strings.Join(names, ", ")+body)
		}
	}
	note(kit.Warn, icon.MinusCircle, "Not in it, so they leave the list", ". Their folders, history and sandboxes stay.", append(p.Going, p.GoingMachines...))
	note(kit.Neutral, icon.Play, "Running now", ". They go on as they are until you restart or stop them.", p.Running)
	note(kit.Neutral, icon.KeyRound, "To give again", ". They aren't in a backup, nor are "+core.NotInBackup+".", p.Again)
	var moved []string
	for _, m := range p.Moved {
		moved = append(moved, m.At.String()+": "+m.Now+" instead of "+m.Was)
	}
	note(kit.Warn, icon.FolderSymlink, "Can't be a path on this computer", ".", moved)
	if p.Broken != "" {
		kit.Note(kit.Warn, icon.TriangleAlert, "The mesh.yaml here can't be read, and is replaced", p.Broken)
	}
	if p.SameID {
		return
	}
	kit.Field{Label: "Is " + p.Computer + " still in use?"}.Show(func() {
		ui.RadioGroup(func() {
			forms.RadioCard(q.who, replaces, icon.Repeat, "No, this computer takes its place",
				"It was erased, or this is the new one. Machines know this one by its id, and its agents there come back.", q.call.Busy.Get)
			forms.RadioCard(q.who, beside, icon.Monitor, "Yes, both are in use",
				"This one keeps an id of its own, so each machine has to let it in once: Machines, then Update. Two computers with one id cut each other off.", q.call.Busy.Get)
		}).Label("Is "+p.Computer+" still in use?").Style(kit.Wide, s.Gap(8))
	})
}

// row is an agent or a machine in it.
func row(ic *ui.SVG, name, folder string, missing bool) {
	ui.Row().Role(ui.RoleListItem).Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
		ui.Icon(ic).Style(kit.I16, kit.Muted)
		ui.Text(name).Style(kit.One).TooltipTruncated()
		if missing {
			ui.Text(folder+" isn't on this computer").Style(kit.One, kit.Grow, kit.Small, s.TextColor(kit.Amber)).TooltipTruncated()
		} else {
			ui.Text(folder).Style(kit.One, kit.Grow, kit.Small).TooltipTruncated()
		}
	})
}

func (q *importing) run() {
	a, take := q.a, q.i.Plan.SameID || q.who.Peek() == replaces
	var done core.Imported
	var late error // it's in, but the daemon didn't take all of it up
	q.call.Run(func() error {
		d, in, err := a.Core.ImportBackup(q.i.From, take)
		if done = d; in {
			late, err = err, nil
		}
		return err
	}, func() {
		a.ImportSettings.Set(nil)
		if late != nil {
			a.Toast(ui.Toast{ID: "import", Type: "error", Title: "Settings imported, but not all in use yet", Description: late.Error(), Timeout: -1})
			return
		}
		t := ui.Toast{ID: "import", Type: "success", Title: "Settings imported"}
		if done.Kept != "" {
			t.Description, t.Action = "What was here is kept.", "Show"
			t.OnAction = func() { a.Act("Showing the folder", func() error { return a.Sys.Reveal(done.Kept) }) }
		}
		if again := q.i.Plan.Again; len(again) > 0 {
			t.Description, t.Timeout = "To give again: "+app.Files(again)+". "+t.Description, -1
		}
		a.Toast(t)
	})
}
