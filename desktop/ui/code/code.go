// Package code is what the editor and the git changes share to show source:
// the colours, the languages, the keys, and what makes a hostile name or text
// plain to see. It's no feature; both import it.
package code

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Font and LineHeight are code's, while the text has its usual size.
var Font = FontAt(13)

// FontAt is code's font where the terminals' text has a size (app.TermSize,
// 13 unless the user changed it): half a point smaller, as it always was.
func FontAt(terminal float32) editor.Font {
	return editor.Font{Family: kit.MonoFamily, Size: terminal - 0.5}
}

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

// ---- what the status bar says of a text

// indentSample is how much of a text is read for its indentation, as MyGo's
// own IndentDetect reads it.
const indentSample = 64 << 10

// Indent is what a text is indented with: tabs, or Width spaces. For tabs,
// Width is how wide one shows.
type Indent struct {
	Tabs  bool
	Width int
}

// IndentOf is what a buffer's text is indented with, as its own lines show
// it (editor.DetectIndent), and as its language's files are where they don't
// say. It's MyGo's IndentDetect, read once here instead: the editor asks
// for its indentation line by line, and that option looks it up each time.
func IndentOf(b *editor.Buffer) Indent {
	l := b.Language()
	in := Indent{Tabs: l != nil && l.HardTabs, Width: 4}
	if l != nil && l.TabSize > 0 {
		in.Width = l.TabSize
	}
	sn := b.Snapshot()
	text := sn.Slice(0, min(sn.Len(), indentSample))
	switch got := editor.DetectIndent(text); got.Style {
	case editor.IndentTabs:
		in.Tabs = true
	case editor.IndentSpaces:
		// A language of tabs keeps them while its text only leans to spaces.
		if in.Tabs = in.Tabs && leansToTabs(text); !in.Tabs {
			in.Width = got.Width
		}
	}
	return in
}

// String is how the status bar says it: "Spaces: 2", "Tabs: 4".
func (in Indent) String() string {
	if in.Tabs {
		return fmt.Sprintf("Tabs: %d", in.Width)
	}
	return fmt.Sprintf("Spaces: %d", in.Width)
}

// Set makes an editor indent so.
func (in Indent) Set(st *editor.State) {
	st.TabSize, st.Indent = in.Width, editor.IndentSpaces
	if in.Tabs {
		st.Indent = editor.IndentTabs
	}
}

// leansToTabs is MyGo's own count: some lines indent with a tab, and those
// that indent with spaces are no more than twice as many.
func leansToTabs(text string) bool {
	tabs, spaces := 0, 0
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		lead := 0
		for lead < len(line) && (line[lead] == ' ' || line[lead] == '\t') {
			lead++
		}
		switch {
		case lead == len(line), lead == 0, line[:lead] == " " && line[lead] == '*':
		case strings.IndexByte(line[:lead], '\t') >= 0:
			tabs++
		default:
			spaces++
		}
	}
	return tabs > 0 && spaces <= 2*tabs
}

// LineEnds says how a buffer's lines end: "LF", "CRLF", "CR", or "mixed".
func LineEnds(b *editor.Buffer) string {
	if b.MixedLineEndings() {
		return "mixed"
	}
	switch b.LineEnding() {
	case "\r\n":
		return "CRLF"
	case "\r":
		return "CR"
	}
	return "LF"
}
