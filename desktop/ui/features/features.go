// Package features lists what the app is made of. It's the one place that
// knows every feature; a feature knows only package app.
package features

import (
	"github.com/guptap504/agentyard/desktop/ui/activity"
	"github.com/guptap504/agentyard/desktop/ui/add"
	"github.com/guptap504/agentyard/desktop/ui/agent"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/browser"
	"github.com/guptap504/agentyard/desktop/ui/canvas"
	"github.com/guptap504/agentyard/desktop/ui/changes"
	"github.com/guptap504/agentyard/desktop/ui/connectors"
	"github.com/guptap504/agentyard/desktop/ui/editor"
	"github.com/guptap504/agentyard/desktop/ui/harnesses"
	"github.com/guptap504/agentyard/desktop/ui/home"
	"github.com/guptap504/agentyard/desktop/ui/launcher"
	"github.com/guptap504/agentyard/desktop/ui/machines"
	"github.com/guptap504/agentyard/desktop/ui/messages"
	"github.com/guptap504/agentyard/desktop/ui/peers"
	"github.com/guptap504/agentyard/desktop/ui/problem"
	"github.com/guptap504/agentyard/desktop/ui/results"
	"github.com/guptap504/agentyard/desktop/ui/scheduled"
	"github.com/guptap504/agentyard/desktop/ui/settings"
	"github.com/guptap504/agentyard/desktop/ui/system"
)

// All are the features, in the order their parts show where several add to
// the same place (the palette, an agent's header and menu).
func All(a *app.App) []app.Feature {
	return []app.Feature{
		agent.New(a),
		editor.New(a, changes.New(a)),
		canvas.New(a),
		browser.New(a),
		add.New(a),
		machines.New(a),
		peers.New(a),
		results.New(a),
		messages.New(a),
		scheduled.New(a),
		activity.New(a),
		home.New(a),
		system.New(a),
		settings.New(a),
		harnesses.New(a),
		connectors.New(a),
		problem.New(a),
		launcher.New(a),
	}
}
