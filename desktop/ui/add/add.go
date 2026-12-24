// Package add adds projects and orchestrators.
//
// STUB. It must provide dialogs on App.AddProject and App.AddOrchestrator, and
// their commands. It replaces AddProject.tsx, AddOrchestrator.tsx,
// FolderBrowser.tsx, Toolchains.tsx, Mounts.tsx, McpServers.tsx,
// SettingsTabs.tsx and setup.tsx.
//
//   - A folder of this computer is picked with the system's picker
//     (App.Sys.PickFolder, in a Call); one of another machine is browsed with
//     core.Dirs. core.Toolchains says what the folder needs.
//   - core.PlanAdd says what adding does; core.Add takes the plan's token.
//   - What a machine and its harnesses offer is core.Machine, core.Models;
//     core.Fallback until that's read. No harness is named here. Isolation and
//     the login's source are always shown, and chosen by the user where the
//     machine asks (Machine.Asks).
//   - The pieces an agent's settings share with this form (isolation, login,
//     model, mounts, toolchains, MCP servers) belong in ui/forms, which this
//     package's author makes and package agent uses.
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
	return app.Feature{
		Name: "add",
		Overlay: func() {
			open := ui.NewSignal(false)
			ui.Watch(func() bool { return a.AddProject.Get() != nil }, func(on, _ bool) { open.Set(on) })
			ui.Watch(open.Get, func(on, _ bool) {
				if !on {
					a.AddProject.Set(nil)
				}
			})
			kit.Dialog{Title: "Add a project", Body: func() { kit.Placeholder("add", "Adding a project will be here.") }}.Show(open)
			kit.Dialog{Title: "Add an orchestrator", Body: func() { kit.Placeholder("add", "Adding an orchestrator will be here.") }}.Show(a.AddOrchestrator)
		},
		Commands: func() []app.Command {
			return []app.Command{
				{ID: "add", Group: "agentyard", Title: "Add a project…", Words: "new agent folder", Icon: icon.AddProject, Action: keys.AddProject, Run: func() { a.AddProject.Set(&app.AddProject{}) }},
				{ID: "orchestrator", Group: "agentyard", Title: "Add an orchestrator…", Words: "lead coordinate", Icon: icon.Lead, Run: func() { a.AddOrchestrator.Set(true) }},
			}
		},
	}
}
