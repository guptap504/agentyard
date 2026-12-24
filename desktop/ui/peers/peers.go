// Package peers is the Peers view: which agent may send tasks to which.
//
// STUB. It must provide the view app.Peers. It replaces views/Peers.tsx.
// Snapshot.Peers has the links; core.Peer and core.Unpeer change them, both
// ways or one.
package peers

import (
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return app.Feature{Name: "peers", Screens: map[app.Kind]app.Screen{app.Peers: {Title: "Peers",
		Body: func() { kit.Placeholder("peers", "Who may message whom will be here.") }}}}
}
