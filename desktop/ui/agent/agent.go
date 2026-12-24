// Package agent is what the app shows of an agent beside its tabs. The shell
// has the header, the tabs and the terminals; this package fills in the rest.
//
// STUB. It must provide:
//   - AgentPage: the page of an agent with no session open here: its state, why
//     it failed, its start's steps as they come (App.Progress, a download as a
//     bar), Start, which Enter presses. (AgentView.tsx: NotRunning, Steps)
//   - AgentStrip: the bar when it runs an older spec, saying what a restart
//     takes. (AgentView.tsx: PendingChanges)
//   - AgentTools: its ports, forwarding and opening them. (Ports.tsx)
//   - AgentMenu and Commands: start, restart (asking first when it needs a new
//     VM), stop, settings, remove. (AgentMenu.tsx: agentActions)
//   - Overlay: the settings sheet on App.AgentSettings, with the pieces it
//     shares with package add. (AgentSettings.tsx, SettingsTabs.tsx, setup.tsx)
//   - AgentOver and Keys[Find]: the find bar over the terminal, unless package
//     term draws its own. (TermArea.tsx)
//
// What a harness offers (models, logins, isolation) comes from core.Machine;
// no harness is named here. Isolation and login source are always shown.
package agent

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return app.Feature{
		Name:      "agent",
		AgentPage: func(agent string) { page(a, agent) },
		AgentMenu: func(agent string) []kit.MenuItem {
			var out []kit.MenuItem
			for _, c := range actions(a, agent) {
				out = append(out, kit.MenuItem{Text: c.Title, Run: c.Run})
			}
			return out
		},
		Commands: func() []app.Command {
			var out []app.Command
			if v := a.View.Peek(); v.Agent != "" {
				for _, c := range actions(a, v.Agent) {
					c.ID, c.Group, c.Title = c.ID+":"+v.Agent, v.Agent, strings.TrimSuffix(c.Title, "…")+" "+v.Agent
					out = append(out, c)
				}
			}
			return out
		},
		Overlay: func() {
			open := ui.NewSignal(false)
			ui.Watch(func() bool { return a.AgentSettings.Get() != nil }, func(on, _ bool) { open.Set(on) })
			ui.Watch(open.Get, func(on, _ bool) {
				if !on {
					a.AgentSettings.Set(nil)
				}
			})
			kit.Dialog{Title: "Settings", Body: func() {
				kit.Placeholder("agent", "An agent's settings will be here.")
			}}.Sheet(open)
		},
	}
}

func page(a *app.App, agent string) {
	kit.Placeholder("agent", "The page of an agent that isn't running will be here.")
	ui.Show(func() bool { x := a.Agent(agent); return x != nil && !x.Running }, func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Justify(s.Center), s.PaddingBottom(48)).Children(func() {
			kit.Button(kit.Default, kit.MD, icon.Play, "Start "+agent, func() { a.Open(agent) }).AutoFocus()
		})
	})
}

func actions(a *app.App, agent string) []app.Command {
	x := a.PeekAgent(agent)
	if x == nil {
		return nil
	}
	settings := app.Command{ID: "settings", Title: "Settings…", Icon: icon.Settings2, Run: func() { a.AgentSettings.Set(&app.AgentSettings{Agent: agent}) }}
	if !x.Running {
		return []app.Command{{ID: "start", Title: "Start", Icon: icon.Play, Run: func() { a.ShowAgent(agent); a.Open(agent) }}, settings}
	}
	return []app.Command{
		{ID: "restart", Title: "Restart", Icon: icon.RotateCw, Run: func() { a.Restart(agent) }},
		{ID: "stop", Title: "Stop", Icon: icon.Square, Run: func() { stop(a.Core, a, agent) }},
		settings,
	}
}

func stop(c *core.Core, a *app.App, agent string) {
	a.Act("Stopping "+agent, func() error { return c.Stop(agent) })
}
