// Package add adds projects and orchestrators.
//
//   - A folder of this computer is picked with the system's picker; one of
//     another machine is browsed through the daemon (folders.go). A path of
//     another machine is never looked for here.
//   - What a machine offers, the isolation, the login and every other setting
//     are package forms'.
//   - Adding takes one button. It stops at a review of what it writes only
//     when the folder's .agentyard.yaml asks for what the user has to allow,
//     or can't be used; Review shows one anyway.
package add

import (
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// New is the feature.
func New(a *app.App) app.Feature {
	p, o := newProject(a), newOrchestrator(a)
	return app.Feature{
		Name: "add",
		Overlay: func() {
			ui.Watch(a.AddProject.Get, func(to, _ *app.AddProject) {
				if to != nil {
					p.reset(to.Host)
				}
				p.open.Set(to != nil)
				if to != nil && to.Pick && to.Host == "" {
					p.pick()
				}
			})
			ui.Watch(p.open.Get, func(on, was bool) {
				if was && !on && a.AddProject.Peek() != nil {
					kit.NextFrame(func() { // unless it asked, and stays
						if !p.open.Peek() {
							a.AddProject.Set(nil)
						}
					})
				}
			})
			p.dialog()
			ui.Watch(a.AddOrchestrator.Get, func(on, _ bool) {
				if on {
					o.reset()
				}
			})
			o.dialog()
		},
		Commands: func() []app.Command {
			return []app.Command{
				{ID: "add", Group: "agentyard", Title: "Add a project…", Words: "new agent folder", Icon: icon.AddProject, Action: keys.AddProject, Run: func() { a.AddProject.Set(&app.AddProject{}) }},
				{ID: "orchestrator", Group: "agentyard", Title: "Add an orchestrator…", Words: "lead coordinate", Icon: icon.Lead, Run: func() { a.AddOrchestrator.Set(true) }},
			}
		},
	}
}
