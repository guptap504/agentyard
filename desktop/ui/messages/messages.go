// Package messages is the Messages view: tasks between agents, those held for
// the user first, and sending one.
//
// STUB. It must provide the view app.Messages. It replaces views/Messages.tsx.
//
//   - Snapshot.Tasks and core.Task; Accept, Defer, Approve, Deny, Kill, Forget,
//     Pause, Resume and Send. App.Task is a task to show, set by a
//     notification's click: scroll to it, open it, and set it back to "".
//   - Start from MyGo's examples/markdown-chat (a list that follows its end only
//     while the end shows).
//   - Agents write what's shown here. Markdown loads no remote images, and its
//     links go through App.OpenLink.
package messages

import (
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return app.Feature{Name: "messages", Screens: map[app.Kind]app.Screen{app.Messages: {Title: "Messages",
		Body: func() { kit.Placeholder("messages", "Tasks between agents will be here.") }}}}
}
