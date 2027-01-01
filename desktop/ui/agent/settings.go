package agent

import (
	"fmt"
	"reflect"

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
	asis  core.Settings           // what the form had as it opened
	own   bool                    // and whether its browser was its own
	stays bool                    // the user keeps it open, though another agent is on screen
}

// changed says that the form has something to save.
func (x *sheet) changed() bool {
	f := x.form.Peek()
	return f != nil && (x.save.Busy.Peek() || f.OwnBrowser() != x.own || !reflect.DeepEqual(f.Settings(), x.asis))
}

// follow has the sheet be of the agent on screen once the user goes to
// another, or closes it on a page: after asking, if it has changes.
func (x *sheet) follow(to app.View) {
	a := x.a
	if app.MainOf(to.Agent) == x.agent || x.stays || kit.Clicking() { // a click closes it, and asks
		return
	}
	move := func() {
		at := a.AgentSettings.Peek()
		if at == nil || at.Agent != x.agent {
			return
		}
		if to := app.MainOf(a.View.Peek().Agent); a.PeekAgent(to) != nil {
			a.AgentSettings.Set(&app.AgentSettings{Agent: to})
		} else {
			a.AgentSettings.Set(nil)
		}
	}
	if !x.changed() {
		move()
		return
	}
	x.stays = true // asked once
	x.discard(move)
}

// discard asks before what isn't saved is let go.
func (x *sheet) discard(do func()) {
	x.a.Confirm(app.Confirm{Title: "Discard the changes to " + x.agent + "'s settings?", Body: "They aren't saved. Cancel keeps its settings open, to go on with.", Action: "Discard", Danger: true, Run: do})
}

// settings is the sheet, for whichever agent the app asks.
func (v *view) settings() {
	a := v.a
	now := ui.NewSignal[*sheet](nil) // kept as it closes, for its way out
	open := ui.NewSignal(false)
	ui.Watch(a.AgentSettings.Get, func(at, _ *app.AgentSettings) {
		on := at != nil && !isSub(at.Agent)
		if on {
			now.Set(newSheet(a, *at))
		}
		open.Set(on)
	})
	// asked is whether the app still asks for it: closed by its buttons, or for
	// another agent, it isn't.
	asked := func() bool {
		x, at := now.Peek(), a.AgentSettings.Peek()
		return x != nil && at != nil && at.Agent == x.agent
	}
	ui.Watch(open.Get, func(on, _ bool) {
		if !on { // unless Keep opens it again at once
			a.Post(func() {
				if !open.Peek() && asked() {
					a.AgentSettings.Set(nil)
				}
			})
		}
	})
	sure := false
	keep := func() bool {
		if sure || !asked() || !now.Peek().changed() {
			sure = false
			return false
		}
		x := now.Peek()
		x.stays = true // wherever the user goes meanwhile
		x.discard(func() { sure = true; open.Set(false) })
		return true
	}
	ui.Watch(a.View.Get, func(to, _ app.View) {
		if x := now.Peek(); x != nil && a.AgentSettings.Peek() != nil {
			x.follow(to)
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
	kit.Dialog{Title: "Agent settings", Width: 680, Keep: keep,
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
				x.asis = f.Settings()
				if at.Port != 0 {
					f.AddPort(at.Port)
				}
				x.was = st
				x.own = f.OwnBrowser()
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
	st, ownBrowser := f.Save(), f.OwnBrowser()
	x.save.Run(func() error { return x.a.Core.SaveSettings(x.agent, st) }, func() {
		x.a.SetOwnBrowser(x.agent, ownBrowser)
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
		follows := "the project's .agentyard.yaml and your own defaults"
		if x.was.Coordinates != nil || x.was.Scratch {
			follows = "your own defaults"
		}
		ui.Text("What's at Default follows "+follows+". The rest is kept in "+file+".").Style(s.FontSize(14), kit.Muted)
	})
}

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
			kit.ErrorBox(x.read.Err.Peek)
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
