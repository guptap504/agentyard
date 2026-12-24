// Package machines is the Machines view: this computer and the ones linked
// over ssh.
//
// STUB. It must provide the view app.Machines, the dialog on App.AddMachine
// and the sheet on App.HostSheet. It replaces views/Machines.tsx,
// AddMachine.tsx, HostSheet.tsx, SSHAccess.tsx and MacPermissions.tsx.
//
//   - core.Hosts, SSHTargets, AddHost (its steps are core.HostProgress events;
//     its context cancels it), RemoveHost, SSHStatus, ForwardLogin, Recheck.
//   - Setting up is as the user there: never root. What needs an admin is a
//     command to copy (kit.CodeBox).
//   - Mac permissions: core.MacPermissions says which app agents without
//     isolation run under and what it has; core.GuideMac, only on the user's
//     click, off the main thread (a Call), shows the system's page with the
//     steps beside it, and Guided.Manual says to show today's steps instead.
//     Screen Recording and Accessibility only. Keep MacPermissions.tsx's words:
//     who gets it, the signing note, that every unisolated agent gets it, no app
//     known, and that sandboxes can't use it.
//   - An agent of another machine has no Reveal and no local path.
package machines

import (
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return app.Feature{
		Name:    "machines",
		Screens: map[app.Kind]app.Screen{app.Machines: {Title: "Machines", Body: func() { kit.Placeholder("machines", "Your machines will be here.") }}},
		Overlay: func() {
			adding, host := ui.NewSignal(false), ui.NewSignal(false)
			ui.Watch(func() bool { return a.AddMachine.Get() != nil }, func(on, _ bool) { adding.Set(on) })
			ui.Watch(adding.Get, func(on, _ bool) {
				if !on {
					a.AddMachine.Set(nil)
				}
			})
			ui.Watch(func() bool { return a.HostSheet.Get() != "" }, func(on, _ bool) { host.Set(on) })
			ui.Watch(host.Get, func(on, _ bool) {
				if !on {
					a.HostSheet.Set("")
				}
			})
			kit.Dialog{Title: "Add a machine", Body: func() { kit.Placeholder("machines", "Adding a machine will be here.") }}.Show(adding)
			kit.Dialog{Title: "Machine", Body: func() { kit.Placeholder("machines", "A machine's isolation and login will be here.") }}.Sheet(host)
		},
		Commands: func() []app.Command {
			return []app.Command{{ID: "add-machine", Group: "agentyard", Title: "Add a machine…", Words: "host ssh remote", Icon: icon.AddMachine, Run: func() { a.AddMachine.Set(&app.AddMachine{}) }}}
		},
	}
}
