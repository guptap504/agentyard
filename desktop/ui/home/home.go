// Package home is the overview: who needs the user, every agent, and what
// agentyard wants known.
//
// STUB. It must provide the view app.Home. It replaces views/Home.tsx.
// app.NeedYou, app.Groups, Snapshot.Warnings and Git; core.Machine("") says
// whether agents here run without isolation, which this view must say.
package home

import (
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return app.Feature{Name: "home", Screens: map[app.Kind]app.Screen{app.Home: {Title: "Agents",
		Body: func() { kit.Placeholder("home", "The overview will be here.") }}}}
}
