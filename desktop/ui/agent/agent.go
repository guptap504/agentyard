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
	began map[string]time.Time // when a step under way was heard of, by agent, step and text
	// removing is the agent that's asked to be removed, nil for none.
	removing *ui.Signal[*removal]
}

// New is the feature.
func New(a *app.App) app.Feature {
	v := &view{a: a, rates: map[string]*progress.Rate{}, speed: map[string]float64{}, began: map[string]time.Time{}, removing: ui.NewSignal[*removal](nil),
		find: finder{open: ui.NewSignal(false), text: ui.NewSignal(""), again: ui.NewSignal(0)}}
	return app.Feature{
		Name:       "agent",
		Asks:       []app.Request{app.Asked(v.removing)},
		AgentPage:  v.page,
		AgentStrip: v.strip,
		AgentTools: func(agent string) { v.ports(app.MainOf(agent)) }, // what listens where they both run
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
				main := app.MainOf(at.Agent)
				if x := a.PeekAgent(main); x != nil && x.Running && x.Kind != "worker" {
					out = append(out, app.Command{ID: "shell:" + main, Group: at.Agent, Title: "New shell in " + main, Words: "terminal tab", Icon: icon.Shell, Action: keys.NewShell,
						Run: func() { a.NewShell(main) }})
				}
				for _, c := range v.actions(at.Agent) {
					c.ID, c.Group, c.Title = c.ID+":"+at.Agent, at.Agent, strings.TrimSuffix(c.Title, "…")+" "+at.Agent
					if c.ID == "subagent:"+at.Agent {
						c.Title = "Add a subagent to " + at.Agent + "…"
					}
					if c.ID == "remove:"+at.Agent {
						c.Title = "Remove " + at.Agent + " from agentyard"
					}
					out = append(out, c)
				}
			}
			for _, z := range []struct {
				title string
				act   keys.Action
			}{{"Text: larger", keys.TextLarger}, {"Text: smaller", keys.TextSmaller}, {"Text: the usual size", keys.TextUsual}} {
				out = append(out, app.Command{ID: string(z.act), Group: "agentyard", Title: z.title, Words: "zoom font size terminal editor code bigger", Icon: icon.SquareTerminal, Action: z.act, Run: func() { a.Do(z.act) }})
			}
			return out
		},
		Overlay: func() {
			v.find.follow(a)
			v.settings()
			v.subs()
			v.repoSpec()
			v.signIn()
			v.removeDialog()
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
	if x.Kind != "worker" && x.Parent == "" && x.Lifecycle != "ephemeral" {
		more = append(more, app.Command{ID: "subagent", Title: "Add a subagent…", Words: "another agent same folder review test team parallel", Icon: icon.Subagent, Run: func() { a.AddSubagent.Set(agent) }})
	}
	more = append(more, []app.Command{
		{ID: "settings", Title: "Settings…", Icon: icon.Settings2, Run: func() { a.AgentSettings.Set(&app.AgentSettings{Agent: app.FirstOf(agent)}) }},
		{ID: "signin", Title: "Sign in again…", Words: "login refused expired account " + x.Harness, Icon: icon.Login, Run: func() { a.SignInAgain(x.Harness, app.Host(x.Card), func() {}) }},
		{ID: "remove", Title: "Remove from agentyard…", Words: "delete", Icon: icon.Trash2, Run: func() { v.remove(app.FirstOf(agent)) }},
	}...)
	others := len(app.InstancesOf(a.Snap.Peek(), agent)) > 0
	if !x.Running && !others {
		return append([]app.Command{{ID: "start", Title: "Start", Icon: icon.Play, Run: func() {
			a.ShowAgent(agent)
			a.Open(agent)
		}}}, more...)
	}
	restart := "Restart"
	if x.NewVM != "" {
		restart = "Restart with a new VM…"
	}
	stop := "Stop"
	if others {
		restart, stop = "Restart all its instances", "Stop all its instances"
	}
	return append([]app.Command{
		{ID: "restart", Title: restart, Icon: icon.RotateCw, Run: func() { v.restart(agent) }},
		{ID: "stop", Title: stop, Icon: icon.Square, Run: func() {
			a.Act("Stopping "+agent, func() error { return a.Core.Stop(agent) }, func() { a.AgentEnded(agent, true) })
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

// rate keeps a download's speed from its ticks.
func (v *view) rate(e progress.Event) {
	k := e.Agent + "\x00" + e.Step
	if !e.Tick() {
		if b := k + "\x00" + e.Msg; e.Status == progress.Start {
			v.began[b] = time.Now()
		} else {
			delete(v.began, b)
		}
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
