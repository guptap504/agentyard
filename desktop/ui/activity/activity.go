// Package activity is the Activity view: the daemon's audit log, newest last,
// followed while its end shows.
//
// STUB. It must provide the view app.Activity. It replaces views/Activity.tsx.
// core.Log reads on from a line's ID; App.Progress has the steps under way.
// Thousands of lines: ui.List.
package activity

import (
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return app.Feature{Name: "activity", Screens: map[app.Kind]app.Screen{app.Activity: {Title: "Activity",
		Body: func() { kit.Placeholder("activity", "The log will be here.") }}}}
}
