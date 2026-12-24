// Package code is what the editor and the git changes share to show source:
// the colours, the languages, the keys, and what makes a hostile name or text
// plain to see. It's no feature; both import it.
package code

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Font and LineHeight are code's.
var Font = editor.Font{Family: kit.MonoFamily, Size: 12.5}

const LineHeight = 1.55

var themes = [2]*editor.Theme{theme(false), theme(true)}

// Theme is the app's colours with the terminal's palette for the syntax, so
// code reads the same here as in a shell. It's one value for light and one
// for dark: compare them to see whether an editor has the right one.
func Theme(dark bool) *editor.Theme {
	if dark {
		return themes[1]
	}
	return themes[0]
}

func theme(dark bool) *editor.Theme {
	app := kit.Light
	if dark {
		app = kit.Dark
	}
	c := kit.Terminal(dark)
	const (
		red, green, yellow, blue, magenta, cyan = 1, 2, 3, 4, 5, 6
		gray, brightRed, brightYellow, bright   = 8, 9, 11, 12
	)
	th := editor.DefaultTheme(app)
	th.Background, th.Text = app.Background, app.Text
	th.Selection, th.Cursor = c.Selection, c.Cursor
	th.InactiveSelection = c.Selection.Alpha(0.6)
	th.ActiveLine = app.Surface.Alpha(0.45)
	th.ActiveLineGutter = th.ActiveLine
	th.LineNumber = app.TextMuted.Alpha(0.7)
	th.ActiveLineNumber = app.Text
	th.Match, th.CurrentMatch = c.ANSI[yellow].Alpha(0.25), c.ANSI[yellow].Alpha(0.5)
	th.Occurrence = c.ANSI[blue].Alpha(0.25)
	th.Added, th.Deleted, th.Modified = c.ANSI[green], c.ANSI[red], c.ANSI[blue]
	set := func(col s.Color, kinds ...editor.TokenKind) {
		for _, k := range kinds {
			th.Tokens[k] = editor.TokenStyle{Color: col}
		}
	}
	set(c.ANSI[magenta], editor.TokenKeyword)
	set(c.ANSI[green], editor.TokenString, editor.TokenRegexp, editor.TokenCode, editor.TokenInserted)
	set(c.ANSI[yellow], editor.TokenNumber, editor.TokenConstant)
	set(c.ANSI[bright], editor.TokenFunction)
	set(c.ANSI[cyan], editor.TokenType, editor.TokenEscape)
	set(c.ANSI[blue], editor.TokenProperty, editor.TokenAttribute)
	set(c.ANSI[red], editor.TokenTag, editor.TokenDeleted)
	set(app.Text.Alpha(0.7), editor.TokenOperator, editor.TokenPunctuation)
	set(c.ANSI[brightYellow], editor.TokenMeta)
	set(c.ANSI[brightRed], editor.TokenInvalid)
	th.Tokens[editor.TokenComment] = editor.TokenStyle{Color: c.ANSI[gray], Italic: true}
	th.Tokens[editor.TokenHeading] = editor.TokenStyle{Color: c.ANSI[bright], Bold: true}
	th.Tokens[editor.TokenLink] = editor.TokenStyle{Color: c.ANSI[cyan], Underline: true}
	return th
}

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
	return &editor.DiffState{Old: o, New: n, Font: Font, LineHeight: LineHeight, Theme: Theme(dark), Bindings: Bindings(m)}
}
