// Package editor is an agent's editor tab: the open files, and right of them
// a panel, which can be hidden, with the project's files or the git changes
// (package changes).
//
// Every read and write goes through the daemon, which keeps paths inside the
// project's folder; the agent needn't run. Agents write what's shown here:
// names and texts have their hidden characters shown (package code), and
// nothing opens or runs a project's file.
//
// Open files live in memory, by agent, while the app runs: other tabs, other
// agents and closing the window keep them, with their undo history. Closing
// the editor's tab forgets them, after asking when some aren't saved.
package editor

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/internal/control"
)

// Side is the git changes pane (changes.New): features don't import each
// other. Each is of a place: the project's folder, or what's looked at. What
// reads something follows it.
type Side interface {
	// Panel is what's beside the files; open opens a file here.
	Panel(at app.Place, open func(path string))
	// View is the diff over the files, of the file Diff names ("" none).
	View(at app.Place, open func(path string))
	Diff(at app.Place) string
	CloseDiff(at app.Place)
	Find(at app.Place)
	// Status is the repo, once it was read; Count how many files changed.
	Status(at app.Place) (st control.GitStatus, ok bool)
	Count(at app.Place) int
	// Refresh reads it again; Changed does as something changed on disk.
	Refresh(at app.Place)
	Changed(at app.Place)
	// Forget drops what's kept, as the editor closes.
	Forget(at app.Place)
}

// Editor is the feature's state.
type Editor struct {
	a        *app.App
	git      Side
	sessions map[string]*session
	looks    map[string]*session // of what's looked at, while it is (look.go)
	wrap     *ui.Signal[bool]
	minimap  *ui.Signal[bool]    // the file drawn small beside its text
	width    *ui.Signal[float32] // the panel's, with the files and the git changes
	hidden   *ui.Signal[bool]    // the panel
	bindings []editor.Binding
	left     *ui.Signal[[]*lost] // what the last run left (recover.go)
}

// New is the feature.
func New(a *app.App, git Side) app.Feature {
	e := &Editor{a: a, git: git, sessions: map[string]*session{}, looks: map[string]*session{}, wrap: ui.NewSignal(core.Pref(a.Core, "editor-wrap", false)),
		minimap: ui.NewSignal(core.Pref(a.Core, "editor-minimap", false)),
		width:   ui.NewSignal(core.Pref(a.Core, "editor-side", float32(sideWidth))), hidden: ui.NewSignal(core.Pref(a.Core, "editor-side-hidden", false)), bindings: code.Bindings(a.Keys),
		left: ui.NewSignalFunc[[]*lost](nil, nil)}
	e.offer()
	app.On(a, func(ev core.SnapshotChanged) { e.took(ev.Snapshot) })
	app.On(a, func(core.PrefsChanged) {
		e.setWrap(core.Pref(a.Core, "editor-wrap", false))
		e.minimap.Set(core.Pref(a.Core, "editor-minimap", false))
		e.width.Set(core.Pref(a.Core, "editor-side", float32(sideWidth)))
		e.hidden.Set(core.Pref(a.Core, "editor-side-hidden", false))
	})
	return app.Feature{
		Name: "editor",
		Panes: map[app.Pane]app.PaneOf{app.Editor: {
			Title: "Editor", Words: "files code edit git diff changes commit", Icon: icon.FileCode,
			View:     e.view,
			Focus:    func(agent string) { e.session(agent).focus() },
			Do:       func(agent string, act keys.Action) bool { return e.session(agent).do(act) },
			MayClose: e.mayClose,
		}},
		Unsaved:  e.unsaved,
		Discard:  e.discard,
		Commands: e.commands,
		Sheet:    e.sheet,
		Quit:     e.quit,

		SidebarFoot: e.foot,
		Overlay: func() {
			e.recovered()
			e.pickLook()
		},
	}
}

// session is what's on screen of an agent: its folder, or what's looked at.
func (e *Editor) session(agent string) *session {
	at, x := e.a.PeekPlace(agent), e.looks[agent]
	if x != nil && x.at != at {
		delete(e.looks, agent)
		e.git.Forget(x.at)
		x = nil
	}
	if at.Look == "" {
		return e.folder(agent)
	}
	if x == nil {
		x = newSession(e, at)
		x.side = ui.NewSignal(e.folder(agent).side.Peek()) // the files, or the changes, as it was
		e.looks[agent] = x
	}
	return x
}

// folder is an agent's project's, with what the user changed there.
func (e *Editor) folder(agent string) *session {
	x := e.sessions[agent]
	if x == nil {
		x = newSession(e, app.Place{Agent: agent})
		e.sessions[agent] = x
	}
	return x
}

// unsaved are the files with changes that aren't saved.
func (e *Editor) unsaved() map[string][]string {
	out := map[string][]string{}
	for agent, x := range e.sessions {
		if names := x.unsaved(); len(names) > 0 {
			out[agent] = names
		}
	}
	return out
}

// took forgets the files of an agent that was removed, but for text that
// would be lost: that stays, and quitting asks about it.
func (e *Editor) took(snap core.Snapshot) {
	if snap.Error != "" { // no agent is listed while the mesh can't be read
		return
	}
	for agent, x := range e.sessions {
		if snap.Agent(agent) == nil && len(x.unsaved()) == 0 {
			e.forget(agent)
		}
	}
}

// discard forgets the unsaved text of an agent that the user removed.
func (e *Editor) discard(agent string) {
	if x := e.sessions[agent]; x != nil && len(x.unsaved()) > 0 {
		e.forget(agent)
	}
}

func (e *Editor) forget(agent string) {
	if x := e.sessions[agent]; x != nil {
		for _, d := range x.docs.Peek() {
			d.copy.Drop()
		}
	}
	delete(e.sessions, agent)
	e.git.Forget(app.Place{Agent: agent})
	e.a.LookAt(app.Place{Agent: agent})
	if x := e.looks[agent]; x != nil {
		delete(e.looks, agent)
		e.git.Forget(x.at)
	}
	e.a.SetUnsaved(agent, 0)
}

// mayClose closes the tab, asking first when files aren't saved: closing
// forgets them.
func (e *Editor) mayClose(agent string, shut func()) {
	done := func() {
		shut()
		e.forget(agent)
	}
	names := e.folder(agent).unsaved()
	if len(names) == 0 {
		done()
		return
	}
	what := names[0]
	if len(names) > 1 {
		what = fmt.Sprintf("%d files", len(names))
	}
	const most = 8
	if n := len(names) - most; n > 1 {
		names = append(names[:most:most], fmt.Sprintf("%d more", n))
	}
	e.a.Confirm(app.Confirm{Title: "Close the editor without saving " + what + "?",
		Body:   "Your changes to " + strings.Join(names, ", ") + " aren't saved, and closing the editor forgets them.",
		Action: "Discard and close", Danger: true, Run: done})
}

func (e *Editor) setWrap(on bool) {
	e.wrap.Set(on)
	core.SetPref(e.a.Core, "editor-wrap", on)
	for _, all := range []map[string]*session{e.sessions, e.looks} {
		for _, x := range all {
			for _, d := range x.docs.Peek() {
				d.st.SoftWrap = on
				d.st.Refresh()
			}
		}
	}
}

// setMinimap shows each file small beside its text, or doesn't. Only the
// files on screen have one made (session.file).
func (e *Editor) setMinimap(on bool) {
	e.minimap.Set(on)
	core.SetPref(e.a.Core, "editor-minimap", on)
}

// hide hides the panel, or shows it, in every agent's editor.
func (e *Editor) hide(on bool) {
	if e.hidden.Peek() != on {
		e.hidden.Set(on)
		core.SetPref(e.a.Core, "editor-side-hidden", on)
	}
}

// commands are the palette's: a file's while an editor is on screen.
func (e *Editor) commands() []app.Command {
	v := e.a.View.Peek()
	var out []app.Command
	if n := len(e.left.Peek()); n > 0 {
		out = append(out, app.Command{ID: "editor:recover", Group: "agentyard", Title: "Restore unsaved changes to " + files(n), Words: "editor recover lost crash", Icon: icon.Undo2,
			Run: func() { e.a.Recovered.Set(true) }})
	}
	if v.Kind != app.Agent || e.a.PeekTabs(v.Agent).Pane != app.Editor {
		return out
	}
	x := e.session(v.Agent)
	add := func(id, title, words string, ic *ui.SVG, run func()) {
		out = append(out, app.Command{ID: "editor:" + id, Group: v.Agent, Title: title, Words: "editor " + words, Icon: ic, Run: run})
	}
	if d := x.peekShown(); d != nil {
		name := code.Short(d.path)
		if d.dirty.Peek() {
			add("save", "Save "+name, "write file", icon.Save, x.saveShown)
		}
		add("line", "Go to line", "jump number", icon.FileText, func() { x.run(editor.GoToLine) })
		add("wrap", "Wrap long lines: "+map[bool]string{true: "off", false: "on"}[e.wrap.Peek()], "soft", icon.FileText, func() { e.setWrap(!e.wrap.Peek()) })
		add("minimap", "Minimap: "+map[bool]string{true: "off", false: "on"}[e.minimap.Peek()], "map overview outline small", icon.FileText, func() { e.setMinimap(!e.minimap.Peek()) })
		if d.markdown() {
			add("preview", map[bool]string{true: "Edit the Markdown", false: "Preview the Markdown"}[d.preview.Peek()], "md read", icon.FileText, x.togglePreview)
		}
	}
	add("files", "Show the project's files", "tree folder", icon.Files, func() { x.showSide(0) })
	add("changes", "Show the git changes", "commit stage branch", icon.GitBranch, func() { x.showSide(1) })
	add("look", "Look at another branch or worktree", "git switch files read only", icon.GitBranch, func() { e.a.Branches.Set(true) })
	if x.looking() {
		add("back", "Back to the project's folder", "git look branch worktree stop", icon.Undo2, func() { e.back(v.Agent) })
	}
	side := "Hide the files and changes"
	if e.hidden.Peek() {
		side = "Show the files and changes"
	}
	add("side", side, "side panel collapse toggle right", icon.PanelRight, func() { e.hide(!e.hidden.Peek()) })
	return out
}

// sheet is the editor's keys in the shortcuts sheet.
func (e *Editor) sheet() []keys.Group {
	v := e.a.View.Peek()
	on := v.Kind == app.Agent && e.a.PeekTabs(v.Agent).Pane == app.Editor
	var out []keys.Group
	for _, g := range menu {
		items := []keys.Item{}
		for _, it := range g.items {
			if k := e.key(it.cmd); k != "" {
				items = append(items, keys.Item{Keys: []string{k}, Text: it.text})
			}
		}
		if g.title == "Edit" {
			items = slices.Insert(items, 0, keys.Item{Keys: []string{e.a.Keys.Mod("S")}, Text: "Save the file"},
				keys.Item{Keys: []string{e.a.Keys.Label(keys.CloseWindow)}, Text: "Close the file, or with none the editor"})
		}
		if len(items) > 0 {
			out = append(out, keys.Group{Title: "Editor: " + strings.ToLower(g.title), Items: items, Folded: !on})
		}
	}
	return out
}

func (e *Editor) key(cmd editor.Command) string {
	mods, key := code.KeyOf(e.a.Keys, cmd)
	if key == ui.KeyUnknown {
		return ""
	}
	return ui.ShortcutText(mods, key)
}

type command struct {
	text string
	cmd  editor.Command
}

// titleOf is a command's text in the menu.
func titleOf(cmd editor.Command) string {
	for _, g := range menu {
		for _, it := range g.items {
			if it.cmd == cmd {
				return it.text
			}
		}
	}
	return "The editor"
}

// menu are the commands the file's menu lists, with their keys.
var menu = []struct {
	title string
	items []command
}{
	{"Edit", []command{{"Undo", editor.Undo}, {"Redo", editor.Redo}, {"Comment the line", editor.ToggleComment}, {"Block comment", editor.ToggleBlockComment},
		{"Indent more", editor.Indent}, {"Indent less", editor.Outdent}}},
	{"Find", []command{{"Find and replace", editor.FindReplace}, {"Next match", editor.FindNext}, {"Previous match", editor.FindPrevious},
		{"Add the next match to the selection", editor.SelectNext}, {"Select every match", editor.SelectAllMatches}, {"Go to line", editor.GoToLine},
		{"Go to the matching bracket", editor.MoveToBracket}}},
	{"Lines", []command{{"Move the line up", editor.MoveLinesUp}, {"Move the line down", editor.MoveLinesDown}, {"Copy the line up", editor.DuplicateLinesUp},
		{"Copy the line down", editor.DuplicateLinesDown}, {"Delete the line", editor.DeleteLine}, {"Select the line", editor.SelectLine},
		{"Add a cursor above", editor.AddCursorAbove}, {"Add a cursor below", editor.AddCursorBelow}}},
	{"Folding", []command{{"Fold", editor.Fold}, {"Unfold", editor.Unfold}, {"Fold everything", editor.FoldAll}, {"Unfold everything", editor.UnfoldAll}}},
}
