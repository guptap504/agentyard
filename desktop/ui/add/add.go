// Package add adds agents: a project's, which works in its folder, and those
// without one, scratch agents and orchestrators. It's one dialog (dialog.go).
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
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
)

// New is the feature.
func New(a *app.App) app.Feature {
	d := newDialog(a)
	open := func(kind string) func() { return func() { a.AddProject.Set(&app.AddProject{Kind: kind}) } }
	return app.Feature{
		Name:    "add",
		Overlay: d.show,
		Commands: func() []app.Command {
			return []app.Command{
				{ID: "add", Group: "agentyard", Title: "Add a project…", Words: "new agent folder", Icon: icon.AddProject, Action: keys.AddProject, Run: open(app.KindProject)},
				{ID: "scratch", Group: "agentyard", Title: "Add a scratch agent…", Words: "new agent no folder empty throwaway", Icon: icon.Scratch, Run: open(app.KindScratch)},
				{ID: "orchestrator", Group: "agentyard", Title: "Add an orchestrator…", Words: "new agent no folder lead coordinate manage", Icon: icon.Lead, Run: open(app.KindLead)},
			}
		},
	}
}
