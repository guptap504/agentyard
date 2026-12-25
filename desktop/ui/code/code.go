// Package code is what the editor and the git changes share to show source:
// the colours, the languages, the keys, and what makes a hostile name or text
// plain to see. It's no feature; both import it.
package code

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Font and LineHeight are code's.
var Font = editor.Font{Family: kit.MonoFamily, Size: 12.5}

const LineHeight = 1.55

// ---- keys

// chord is a key press without a second one.
type chord struct {
	mods ui.Modifiers
	key  ui.Key
}

// today are the keys the app's editor had before and MyGo's hasn't.
func today(mac bool) []editor.Binding {
	if mac {
		return []editor.Binding{
			{Mods: ui.Super, Key: ui.KeyF, Command: editor.FindReplace},
			{Mods: ui.Super | ui.Alt, Key: ui.KeyG, Command: editor.GoToLine},
			{Mods: ui.Ctrl, Key: ui.KeyL, Command: editor.SelectLine},
			{Mods: ui.Alt | ui.Shift, Key: ui.KeyA, Command: editor.ToggleBlockComment},
			{Mods: ui.Ctrl | ui.Alt, Key: ui.KeyBracketLeft, Command: editor.FoldAll},
			{Mods: ui.Ctrl | ui.Alt, Key: ui.KeyBracketRight, Command: editor.UnfoldAll},
		}
	}
	return []editor.Binding{
		{Mods: ui.Ctrl, Key: ui.KeyF, Command: editor.FindReplace},
		{Mods: ui.Ctrl | ui.Alt, Key: ui.KeyG, Command: editor.GoToLine},
		{Mods: ui.Alt, Key: ui.KeyL, Command: editor.SelectLine},
		{Mods: ui.Alt | ui.Shift, Key: ui.KeyA, Command: editor.ToggleBlockComment},
		{Mods: ui.Ctrl | ui.Alt, Key: ui.KeyBracketLeft, Command: editor.FoldAll},
		{Mods: ui.Ctrl | ui.Alt, Key: ui.KeyBracketRight, Command: editor.UnfoldAll},
	}
}

// Bindings are an editor's own: what the app does with a key comes first,
// but for those the editor keeps (keys.Map.EditorKeeps), and then the keys
// the app's editor always had.
func Bindings(m keys.Map) []editor.Binding {
	var out []editor.Binding
	m.Each(func(a keys.Action, mods ui.Modifiers, key ui.Key) {
		if !m.EditorKeeps(a) {
			out = append(out, editor.Binding{Mods: mods, Key: key}) // NoCommand: the window's
		}
	})
	return append(out, today(m.Mac)...)
}

// KeyOf is the first key that runs a command here, key 0 for none. Chords of
// two keys aren't shown.
func KeyOf(m keys.Map, cmd editor.Command) (ui.Modifiers, ui.Key) {
	taken := map[chord]bool{}
	for _, b := range append(Bindings(m), editor.DefaultBindings()...) {
		c := chord{b.Mods, b.Key}
		if b.ThenKey == 0 && b.Command == cmd && !taken[c] {
			return b.Mods, b.Key
		}
		taken[c] = true
	}
	return 0, 0
}

// ---- diffs

// NewDiff compares two texts of a file. They're only shown.
func NewDiff(m keys.Map, path, before, after string, dark bool) *editor.DiffState {
	o, n := editor.NewBuffer(before), editor.NewBuffer(after)
	_, lang := LanguageOf(path, after)
	o.SetLanguage(lang)
	n.SetLanguage(lang)
	return &editor.DiffState{Old: o, New: n, Font: Font, LineHeight: LineHeight, Theme: Theme(dark), BracketColors: BracketColors(lang), Bindings: Bindings(m)}
}
