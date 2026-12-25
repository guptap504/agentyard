// Package agent is what the app shows of an agent beside its tabs, which the
// shell has with the header and the terminals: the page of one that isn't
// running, what a restart would change, its ports, the find bar and notes
// over its terminal, its menu, and its settings.
//
// The setup_*.go files are the pieces of its settings that adding a project
// has too: they know a machine (setup) and signals, and nothing of this
// package.
//
// What a harness offers (models, logins, isolation) comes from core.Machine;
// no harness is named here. Isolation and login source are always shown.
package agent

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/progress"
)

type view struct {
	a     *app.App
	find  finder
	rates map[string]*progress.Rate // each download's speed, by agent and step
	speed map[string]float64
}

// New is the feature.
func New(a *app.App) app.Feature {
	v := &view{a: a, rates: map[string]*progress.Rate{}, speed: map[string]float64{},
		find: finder{open: ui.NewSignal(false), text: ui.NewSignal(""), again: ui.NewSignal(0)}}
	return app.Feature{
		Name:       "agent",
		AgentPage:  v.page,
		AgentStrip: v.strip,
		AgentTools: v.ports,
		AgentOver:  v.over,
		AgentMenu: func(agent string) []kit.MenuItem {
			var out []kit.MenuItem
			for _, c := range v.actions(agent) {
				out = append(out, kit.MenuItem{Text: c.Title, Run: c.Run, Danger: c.ID == "remove"})
				if c.ID == "stop" || c.ID == "start" {
					out = append(out, kit.MenuItem{})
				}
			}
			if x := a.PeekAgent(agent); x != nil && app.Host(x.Card) != "" {
				out = append(out, kit.MenuItem{}, kit.MenuItem{Text: "Runs on " + app.Host(x.Card), Disabled: true})
			}
			return out
		},
		Commands: func() []app.Command {
			var out []app.Command
			if at := a.View.Peek(); at.Agent != "" {
				x := a.PeekAgent(at.Agent)
				if x != nil && x.Running && x.Kind != "worker" {
					out = append(out, app.Command{ID: "shell:" + at.Agent, Group: at.Agent, Title: "New shell in " + at.Agent, Words: "terminal tab", Icon: icon.Shell, Action: keys.NewShell,
						Run: func() { a.NewShell(at.Agent) }})
				}
				for _, c := range v.actions(at.Agent) {
					c.ID, c.Group, c.Title = c.ID+":"+at.Agent, at.Agent, strings.TrimSuffix(c.Title, "…")+" "+at.Agent
					if c.ID == "remove:"+at.Agent {
						c.Title = "Remove " + at.Agent + " from the mesh"
					}
					out = append(out, c)
				}
			}
			for _, z := range []struct {
				id, title string
				steps     int
			}{{"larger", "Terminal text: larger", 1}, {"smaller", "Terminal text: smaller", -1}, {"usual", "Terminal text: the usual size", 0}} {
				out = append(out, app.Command{ID: "text-" + z.id, Group: "agentyard", Title: z.title, Words: "zoom font size", Icon: icon.SquareTerminal, Run: func() { a.ZoomTerm(z.steps) }})
			}
			return out
		},
		Overlay: func() {
			v.find.follow(a)
			v.settings()
			v.repoSpec()
			v.signIn()
		},
		Keys: map[keys.Action]func() bool{keys.Find: func() bool { return v.find.show(a) }},
		Start: func() {
			app.On(a, func(e core.Progress) { v.rate(e.Event) })
		},
	}
}

// actions are what can be done with an agent itself.
func (v *view) actions(agent string) []app.Command {
	a := v.a
	x := a.PeekAgent(agent)
	if x == nil {
		return nil
	}
	var more []app.Command
	if len(x.Held) > 0 {
		more = append(more, app.Command{ID: "asks", Title: "Review what it asks for…", Words: "agentyard.yaml allow approve permissions", Icon: icon.ShieldAlert, Run: func() { a.Look(agent) }})
	}
	more = append(more, []app.Command{
		{ID: "settings", Title: "Settings…", Icon: icon.Settings2, Run: func() { a.AgentSettings.Set(&app.AgentSettings{Agent: agent}) }},
		{ID: "signin", Title: "Sign in again…", Words: "login refused expired account " + x.Harness, Icon: icon.Login, Run: func() { a.SignInAgain(x.Harness, app.Host(x.Card), func() {}) }},
		{ID: "remove", Title: "Remove from the mesh…", Words: "delete", Icon: icon.Trash2, Run: func() { v.remove(agent) }},
	}...)
	if !x.Running {
		return append([]app.Command{{ID: "start", Title: "Start", Icon: icon.Play, Run: func() {
			a.ShowAgent(agent)
			a.Open(agent)
		}}}, more...)
	}
	restart := "Restart"
	if x.NewVM != "" {
		restart = "Restart with a new VM…"
	}
	return append([]app.Command{
		{ID: "restart", Title: restart, Icon: icon.RotateCw, Run: func() { v.restart(agent) }},
		{ID: "stop", Title: "Stop", Icon: icon.Square, Run: func() {
			a.Act("Stopping "+agent, func() error { return a.Core.Stop(agent) })
		}},
	}, more...)
}

// restart restarts an agent. Usually only its harness restarts and the VM
// keeps running; when its spec now needs a new VM it asks first, as that
// ends what runs in it.
func (v *view) restart(agent string) {
	x := v.a.PeekAgent(agent)
	if x == nil {
		return
	}
	if x.NewVM == "" {
		v.a.Restart(agent)
		return
	}
	v.a.ConfirmNewVM(agent, x.NewVM, func() { v.a.Restart(agent) })
}

func (v *view) remove(agent string) {
	x := v.a.PeekAgent(agent)
	if x == nil {
		return
	}
	where, folder := "mesh.yaml", ""
	if h := app.Host(x.Card); h != "" {
		where = h + "'s mesh.yaml (and this computer's list)"
	}
	if x.Path != nil && *x.Path != "" {
		folder = " (" + *x.Path + ")"
	}
	action, lost := "Remove", ""
	if names := v.a.Unsaved(agent); len(names) > 0 {
		action = "Discard and remove"
		lost = "Your changes to " + app.Files(names) + " aren't saved, and removing it forgets them.\n\n"
	}
	v.a.Confirm(app.Confirm{
		Title: "Remove " + agent + "?",
		Body: lost + "Its agent stops and its entry leaves " + where + ". The project folder" + folder + " stays, and so does what agentyard keeps for the agent: " +
			"its saved state (history, logins) and its sandbox, if it has one. Adding the folder again picks them up; agentyard remove --purge deletes them.",
		Action: action, Danger: true,
		Run: func() {
			v.a.Act("Removing "+agent, func() error { return v.a.Core.Remove(agent) }, func() { v.a.Discard(agent) })
		},
	})
}

// rate keeps a download's speed from its ticks.
func (v *view) rate(e progress.Event) {
	k := e.Agent + "\x00" + e.Step
	if !e.Tick() {
		delete(v.rates, k)
		delete(v.speed, k)
		return
	}
	r := v.rates[k]
	if r == nil {
		r = &progress.Rate{}
		v.rates[k] = r
	}
	at := e.Time
	if at.IsZero() {
		at = time.Now()
	}
	v.speed[k] = r.Add(at, e.Bytes.Done)
}
