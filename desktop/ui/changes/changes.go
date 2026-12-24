// Package changes is the git side of the editor tab: what changed in an
// agent's project, diffs, staging, commits, branches, fetch, pull and push.
//
// STUB. It must provide View, which package editor shows (editor.Side). It
// replaces editor/Changes.tsx.
//
//   - core.GitStatus, GitDiff and GitDo; core.WatchProject says when to read
//     again.
//   - It writes only while the agent is idle and under the daemon's git lock;
//     the status says why not (Writable). Nothing here may get around that: no
//     other git, and MyGo's DiffState.HunkActions only through GitDo.
//   - Discarding asks first (App.Confirm, Danger).
//   - ui/editor's DiffState shows a diff, side by side or in one.
package changes

import (
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// View shows an agent's changes; open opens a file in the editor.
func View(a *app.App) func(agent string, open func(path string)) {
	return func(agent string, open func(path string)) {
		kit.Placeholder("changes", "The git changes of "+agent+" will be here.")
	}
}
