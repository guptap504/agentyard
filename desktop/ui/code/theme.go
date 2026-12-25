package code

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// palette is the editor's own colours for one appearance: the hues of the
// app's own accents (kit.Violet, Sky, Green, Amber, Red), spread so that
// what sits side by side in code never shares one. What a text is built of
// is cool: the words that declare violet, those that steer pink, names
// defined in a strong blue and called in a plain one, types teal. What it
// holds is warm: strings green, numbers orange, true and nil red. Each is
// readable on the app's background (4.5:1 at least, TestThemeContrast).
// The terminal's colours are the terminal's alone.
type palette struct {
	keyword, control, function, definition      string
	typ, property, meta                         string
	str, escape, regexp, number, constant, code string
	comment, operator, punctuation              string
	link, inserted, deleted, invalid            string
	brackets                                    [4]string
	caret, find, occurrence, bracket            string
	added, removed, modified                    string
	errorMark, warningMark, infoMark, hintMark  string
}

var palettes = [2]palette{
	{ // light, on #ffffff
		keyword: "#7c3aed", control: "#be185d", function: "#2563eb", definition: "#1e40af",
		typ: "#0f766e", property: "#3f3f9a", meta: "#a16207",
		str: "#3f7a14", escape: "#b45309", regexp: "#9f1239", number: "#c2410c", constant: "#b91c1c", code: "#c2410c",
		comment: "#737373", operator: "#0369a1", punctuation: "#525252",
		link: "#0f766e", inserted: "#15803d", deleted: "#be123c", invalid: "#dc2626",
		brackets: [4]string{"#a16207", "#a21caf", "#0369a1", "#15803d"},
		caret:    "#0a0a0a", find: "#f59e0b", occurrence: "#2563eb", bracket: "#0a0a0a59",
		added: "#16a34a", removed: "#e11d48", modified: "#2563eb",
		errorMark: "#dc2626", warningMark: "#b45309", infoMark: "#0369a1", hintMark: "#737373",
	},
	{ // dark, on #0a0a0a
		keyword: "#a78bfa", control: "#f472b6", function: "#60a5fa", definition: "#93c5fd",
		typ: "#2dd4bf", property: "#b8c4fd", meta: "#fbbf24",
		str: "#a3d977", escape: "#fcd34d", regexp: "#fda4af", number: "#fb923c", constant: "#ff7b72", code: "#fdba74",
		comment: "#8f8f8f", operator: "#7dd3fc", punctuation: "#a3a3a3",
		link: "#2dd4bf", inserted: "#4ade80", deleted: "#fb7185", invalid: "#f87171",
		brackets: [4]string{"#fbbf24", "#e879f9", "#38bdf8", "#4ade80"},
		caret:    "#fafafa", find: "#fbbf24", occurrence: "#60a5fa", bracket: "#fafafa66",
		added: "#4ade80", removed: "#fb7185", modified: "#60a5fa",
		errorMark: "#f87171", warningMark: "#fbbf24", infoMark: "#38bdf8", hintMark: "#a3a3a3",
	},
}

var themes = [2]*editor.Theme{theme(false), theme(true)}

// Theme is the editor's colours on the app's own background. It's one value
// for light and one for dark: compare them to see whether an editor has the
// right one.
func Theme(dark bool) *editor.Theme {
	if dark {
		return themes[1]
	}
	return themes[0]
}

func theme(dark bool) *editor.Theme {
	app, p := kit.Light, palettes[0]
	if dark {
		app, p = kit.Dark, palettes[1]
	}
	th := editor.DefaultTheme(app)
	th.Background, th.Text = app.Background, app.Text
	th.Selection, th.InactiveSelection = app.Selection, app.Selection.Alpha(0.6)
	th.Cursor = s.Hex(p.caret)
	th.ActiveLine = app.Surface.Alpha(0.45)
	th.ActiveLineGutter = th.ActiveLine
	th.LineNumber = app.TextMuted.Alpha(0.7)
	th.ActiveLineNumber = app.Text
	th.MatchingBracket = s.Hex(p.bracket)
	for i, c := range p.brackets {
		th.Brackets[i] = s.Hex(c)
	}
	th.Match, th.CurrentMatch = s.Hex(p.find).Alpha(0.25), s.Hex(p.find).Alpha(0.55)
	th.Occurrence = s.Hex(p.occurrence).Alpha(0.2)
	th.Added, th.Deleted, th.Modified = s.Hex(p.added), s.Hex(p.removed), s.Hex(p.modified)
	th.Error, th.Warning, th.Info, th.Hint = s.Hex(p.errorMark), s.Hex(p.warningMark), s.Hex(p.infoMark), s.Hex(p.hintMark)
	set := func(hex string, kinds ...editor.TokenKind) {
		for _, k := range kinds {
			th.Tokens[k] = editor.TokenStyle{Color: s.Hex(hex)}
		}
	}
	// Plain names are the text's colour, as Markdown's emphasis is: what's
	// told apart is what stands out.
	for _, k := range []editor.TokenKind{editor.TokenText, editor.TokenVariable, editor.TokenEmphasis, editor.TokenStrong} {
		th.Tokens[k] = editor.TokenStyle{Color: app.Text}
	}
	set(p.keyword, editor.TokenKeyword)
	set(p.function, editor.TokenFunction)
	set(p.typ, editor.TokenType)
	set(p.property, editor.TokenProperty, editor.TokenAttribute)
	// A page's tags are the words that steer it, and its headings name
	// what's under them, as a definition does: one kind each (define.go).
	set(p.control, Control)
	set(p.definition, Definition)
	set(p.meta, editor.TokenMeta)
	set(p.str, editor.TokenString)
	set(p.escape, editor.TokenEscape)
	set(p.regexp, editor.TokenRegexp)
	set(p.number, editor.TokenNumber)
	set(p.constant, editor.TokenConstant)
	set(p.code, editor.TokenCode)
	set(p.comment, editor.TokenComment)
	set(p.operator, editor.TokenOperator)
	set(p.punctuation, editor.TokenPunctuation)
	set(p.link, editor.TokenLink)
	set(p.inserted, editor.TokenInserted)
	set(p.deleted, editor.TokenDeleted)
	set(p.invalid, editor.TokenInvalid)
	th.Tokens[editor.TokenComment].Italic = true
	th.Tokens[Definition].Bold = true
	th.Tokens[editor.TokenStrong].Bold = true
	th.Tokens[editor.TokenEmphasis].Italic = true
	th.Tokens[editor.TokenLink].Underline = true
	return th
}

// Look gives an editor of the buffer it has the app's look: the font, the
// colours, and what MyGo's editor draws beyond the text at no cost while
// nothing moves. Brackets are coloured by how deep they nest, in code, and
// the caret glides over a short move (not with the system's reduced motion).
// MyGo's own defaults stay as they are: the scopes around the view's top
// stay there, indentation has guides, folds have markers under the pointer,
// a selection shows its spaces and tabs, and the scroll bar marks the
// changes and what find found.
func Look(st *editor.State, dark bool) *editor.State {
	st.Font, st.LineHeight, st.Theme = Font, LineHeight, Theme(dark)
	st.BracketColors = BracketColors(st.Buffer.Language())
	st.SmoothCaret = true
	return st
}

// BracketColors says whether a language's nested brackets are coloured by
// their depth (Theme.Brackets): code's are. In prose (Markdown, plain text) a
// bracket is a mark of punctuation like the others, and stays one colour.
func BracketColors(l *editor.Language) bool {
	return l != nil && l.Name != "Markdown"
}
