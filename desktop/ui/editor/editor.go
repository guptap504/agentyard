// Package editor is an agent's editor tab: the project's file tree, files open
// as tabs, the code editor.
//
// STUB. It must provide the pane app.Editor (View, Focus, Do for Find and
// CloseWindow, MayClose asking when files aren't saved) and call
// App.SetUnsaved. It replaces EditorTab.tsx and editor/Editor.tsx, commands.ts,
// languages.ts and theme.ts.
//
//   - Files through core only: FileList, FileRead, FileWrite (with the stat it
//     read, so that a file changed on disk is a conflict, shown as a merge),
//     FileStat. core.WatchProject says when to look again.
//   - Start from MyGo's examples/code-editor (change marks, Markdown preview,
//     soft wrap, status bar) and examples/text-buffer (large files), and the
//     spike's workspace.go, whose theme is theme.go here.
//   - Its keys: hand every key to App.Key first, but for those
//     keys.Map.EditorKeeps. Sheet lists its own.
//   - The changes side is package changes', beside this one: the shell joins
//     them (Side), as features don't import each other.
package editor

import (
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Side is what the editor shows beside its files, as package changes makes
// it: the git changes of an agent, with a way to open a file. main hands it
// over.
type Side func(agent string, open func(path string))

// New is the feature. changes may be nil.
func New(a *app.App, changes Side) app.Feature {
	return app.Feature{Name: "editor", Panes: map[app.Pane]app.PaneOf{app.Editor: {
		Title: "Editor", Words: "files code edit", Icon: icon.FileCode,
		View: func(agent string) {
			kit.Placeholder("editor", "The files of "+agent+" will be here.")
			if changes != nil {
				changes(agent, func(string) {})
			}
		},
	}}}
}
