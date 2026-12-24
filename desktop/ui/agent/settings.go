package agent

import (
	"fmt"
	"regexp"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// sheet is the settings of one agent while its sheet is open. It edits the
// agent's own keys in mesh.yaml: an empty field leaves the key unset, so the
// repo's .agentyard.yaml or the mesh defaults apply.
type sheet struct {
	a     *app.App
	agent string
	port  int // to add to its ports, unsaved
	read  *app.Load[core.Settings]
	save  *app.Call
	was   core.Settings           // as read
	form  *ui.Signal[*forms.Form] // nil until its settings are read
}

// settings is the sheet, for whichever agent the app asks.
func (v *view) settings() {
	a := v.a
	now := ui.NewSignal[*sheet](nil) // kept as it closes, for its way out
	open := follow(func() bool { return a.AgentSettings.Get() != nil }, func(on bool) {
		if !on {
			a.AgentSettings.Set(nil)
		}
	})
	ui.Watch(a.AgentSettings.Get, func(at, _ *app.AgentSettings) {
		if at != nil {
			now.Set(newSheet(a, *at))
		}
	})
	with := func(fn func(*sheet)) func() {
		return func() {
			ui.DynamicOn(now.Get, func(x *sheet) {
				if x != nil {
					fn(x)
				}
			})
		}
	}
	kit.Dialog{Title: "Agent settings", Width: 680,
		Heading: with((*sheet).heading),
		Body:    with((*sheet).body),
		Pinned:  with((*sheet).pinned),
		Footer:  with((*sheet).footer),
	}.Sheet(open)
}

func newSheet(a *app.App, at app.AgentSettings) *sheet {
	x := &sheet{a: a, agent: at.Agent, port: at.Port, save: a.NewCall(), form: ui.NewSignal[*forms.Form](nil)}
	x.read = app.NewLoad(a, func() (core.Settings, error) {
		st, err := a.Core.Settings(at.Agent)
		if err == nil && !st.Remote {
			a.Post(func() {
				f := forms.New(a)
				f.Open(at.Agent, st.Host, st)
				if at.Port != 0 {
					f.AddPort(at.Port)
				}
				x.was = st
				x.form.Set(f)
			})
		}
		return st, err
	})
	x.read.Reload()
	return x
}

func (x *sheet) close() { x.a.AgentSettings.Set(nil) }

func (x *sheet) send() {
	f := x.form.Peek()
	if f == nil || !f.Ready() {
		return
	}
	st := f.Settings()
	x.save.Run(func() error { return x.a.Core.SaveSettings(x.agent, st) }, func() {
		if at := x.a.AgentSettings.Peek(); at != nil && at.Agent == x.agent {
			x.close() // a running agent's page says what changed, and offers the restart
		}
	})
}

func (x *sheet) heading() {
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
		ui.Icon(icon.SlidersHorizontal).Style(kit.I16, kit.Muted)
		ui.Text(x.agent).Role(ui.RoleHeading).Style(s.FontSize(16), s.FontWeight(s.Medium), kit.One)
		ui.DynamicOn(x.form.Get, func(f *forms.Form) {
			if f != nil {
				f.IsolationBadge()
			}
		})
	})
	ui.DynamicOn(x.form.Get, func(f *forms.Form) {
		if f == nil {
			return
		}
		file := "mesh.yaml"
		if m := x.a.Snap.Peek(); m.MeshFile != "" {
			file = m.MeshFile
		}
		if host := x.was.Host; host != "" {
			file = host + "'s mesh.yaml"
		}
		ui.Text("Its own keys in "+file+`. "Default" leaves a key unset, so the project's .agentyard.yaml or your mesh defaults apply.`).Style(s.FontSize(14), kit.Muted)
	})
}

var orchestratorSays = regexp.MustCompile(`^.*? is an orchestrator: `)

func (x *sheet) body() {
	ui.DynamicOn(func() string {
		switch {
		case x.form.Get() != nil:
			return "form"
		case x.read.Err.Get() != "":
			return "failed"
		case x.read.Ready.Get() && x.read.Value.Get().Remote:
			return "away"
		}
		return "reading"
	}, func(what string) {
		switch what {
		case "reading":
			ui.Row().Role(ui.RoleStatus).Label("Reading its settings").Children(func() { kit.Spinner(18) })
		case "failed":
			// An orchestrator has no entry of its own: what core says is
			// where its settings are, not that something broke.
			why := x.read.Err.Peek()
			if g := x.a.PeekAgent(x.agent); g != nil && g.Kind == "orchestrator" && orchestratorSays.MatchString(why) {
				kit.Note(kit.Info, icon.SlidersHorizontal, x.agent+" is an orchestrator", upper(orchestratorSays.ReplaceAllString(why, ""))+".")
				return
			}
			kit.ErrorBox(func() string { return why })
		case "away":
			host := x.read.Value.Peek().Host
			if host == "" {
				host = "another machine"
			}
			kit.Note(kit.Info, icon.Globe, x.agent+" runs on "+host+", which isn't linked now", "Its settings are in that machine's mesh.yaml: they show here while it's linked (Machines says why it isn't).")
		case "form":
			x.fields(x.form.Peek())
		}
	})
}

func (x *sheet) pinned() {
	ui.Show(func() bool { return x.save.Err.Get() != "" }, func() {
		ui.ScrollView().Style(kit.Wide, s.MaxHeight(160), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Column().Style(kit.Wide, s.Padding(12, 16)).Children(func() { kit.ErrorBox(x.save.Err.Get) })
		})
	})
}

func (x *sheet) footer() {
	ui.DynamicOn(func() string {
		switch {
		case x.form.Get() != nil:
			return "form"
		case x.read.Ready.Get() || x.read.Err.Get() != "":
			return "only close"
		}
		return ""
	}, func(what string) {
		if what == "only close" {
			kit.Button(kit.Default, kit.MD, nil, "Close", x.close)
			return
		}
		f := x.form.Peek()
		if f != nil {
			f.BlockedNote()
		}
		kit.Button(kit.Ghost, kit.MD, nil, "Cancel", x.close)
		kit.BusyButton(kit.Default, kit.MD, nil, "Save", x.save.Busy, x.send).Disabled(func() bool { return f == nil || x.save.Busy.Get() || f.Blocked() != "" })
	})
}

// ---- its fields

func (x *sheet) fields(f *forms.Form) {
	was := x.was
	if x.port != 0 {
		ui.DynamicOn(f.Box, func(box string) {
			kit.Note(kit.Info, icon.Network, fmt.Sprintf("Port %d is added to Ports, under Access", x.port), "Nothing changes until you save, and saving changes nothing until a restart: "+x.agent+
				" then starts in a new "+box+" with it published on "+forms.Where(was.Host)+"'s localhost, so its shells close. Until then, Forward in its ports list reaches it without a restart.")
		})
	}
	if len(was.Warnings) > 0 { // what `agentyard spec` warns of
		kit.Note(kit.Warn, icon.AlertTriangle, "Before it starts", "", func() {
			for _, w := range was.Warnings {
				ui.Text(w).Selectable()
			}
		})
	}
	// Enter in a field saves, as in any form; what uses Enter itself (a
	// list, a text of several lines, a button) keeps it.
	ui.Column().Style(kit.Wide).OnKey(func(e ui.KeyEvent) bool {
		if e.Key == ui.KeyEnter && (e.Mods == 0 || e.Mods == ui.Cmd) {
			x.send()
			return true
		}
		return false
	}).Children(func() { f.Tabs(forms.Options{}) })
}
