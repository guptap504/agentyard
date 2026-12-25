package code_test

import (
	"math"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/syntax"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// kinds are MyGo's kinds of tokens, every one (syntax.TokenKinds).
var kinds = map[editor.TokenKind]string{
	editor.TokenText: "text", editor.TokenKeyword: "keyword", editor.TokenType: "type", editor.TokenFunction: "function", editor.TokenVariable: "variable",
	editor.TokenProperty: "property", editor.TokenConstant: "constant", editor.TokenNumber: "number", editor.TokenString: "string", editor.TokenEscape: "escape",
	editor.TokenRegexp: "regexp", editor.TokenComment: "comment", editor.TokenOperator: "operator", editor.TokenPunctuation: "punctuation", editor.TokenTag: "tag",
	editor.TokenAttribute: "attribute", editor.TokenMeta: "meta", editor.TokenHeading: "heading", editor.TokenEmphasis: "emphasis", editor.TokenStrong: "strong",
	editor.TokenLink: "link", editor.TokenCode: "code", editor.TokenInserted: "inserted", editor.TokenDeleted: "deleted", editor.TokenInvalid: "invalid",
}

// over is a colour as it shows on an opaque one.
func over(c, bg s.Color) s.Color {
	a := float64(c.A) / 255
	mix := func(x, y uint8) uint8 { return uint8(math.Round(float64(x)*a + float64(y)*(1-a))) }
	return s.RGB(mix(c.R, bg.R), mix(c.G, bg.G), mix(c.B, bg.B))
}

// contrast is WCAG's ratio of two opaque colours, from 1 to 21.
func contrast(a, b s.Color) float64 {
	lum := func(c s.Color) float64 {
		ch := func(v uint8) float64 {
			x := float64(v) / 255
			if x <= 0.04045 {
				return x / 12.92
			}
			return math.Pow((x+0.055)/1.055, 2.4)
		}
		return 0.2126*ch(c.R) + 0.7152*ch(c.G) + 0.0722*ch(c.B)
	}
	la, lb := lum(a), lum(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// Every kind of token MyGo has is given a colour, in light and in dark: one
// MyGo adds fails this until the theme has it.
func TestThemeHasEveryKind(t *testing.T) {
	if len(kinds) != syntax.TokenKinds {
		t.Fatalf("MyGo has %d kinds of tokens, the test knows %d", syntax.TokenKinds, len(kinds))
	}
	for _, dark := range []bool{false, true} {
		th := code.Theme(dark)
		for k, name := range kinds {
			if c := th.Tokens[k].Color; c.A != 255 {
				t.Errorf("dark %v: %s has no colour of its own (%v)", dark, name, c)
			}
		}
		for i, c := range th.Brackets {
			if c.A != 255 {
				t.Errorf("dark %v: bracket %d has no colour", dark, i)
			}
		}
	}
	if code.Theme(false) == code.Theme(true) || code.Theme(true) != code.Theme(true) {
		t.Error("a theme is one value for light and one for dark")
	}
}

// What's told apart looks apart: the kinds that stand side by side in code
// don't share a colour.
func TestThemeTellsApart(t *testing.T) {
	apart := []editor.TokenKind{editor.TokenText, editor.TokenKeyword, editor.TokenType, editor.TokenFunction, editor.TokenProperty, editor.TokenNumber,
		editor.TokenString, editor.TokenComment, editor.TokenOperator, editor.TokenPunctuation, editor.TokenTag, editor.TokenMeta}
	for _, dark := range []bool{false, true} {
		th := code.Theme(dark)
		seen := map[s.Color]string{}
		for _, k := range apart {
			c := th.Tokens[k].Color
			if was, ok := seen[c]; ok {
				t.Errorf("dark %v: %s and %s are the same colour", dark, was, kinds[k])
			}
			seen[c] = kinds[k]
		}
		if th.Tokens[editor.TokenHeading].Color == th.Tokens[editor.TokenLink].Color || th.Tokens[editor.TokenTag].Color == th.Tokens[editor.TokenAttribute].Color {
			t.Errorf("dark %v: a heading and a link, or a tag and its attribute, are the same colour", dark)
		}
	}
}

// A name stands out where it's defined, by its weight and its shade; a word
// that steers is told from one that declares, and true from a number.
func TestThemeSetsApart(t *testing.T) {
	for _, dark := range []bool{false, true} {
		th := code.Theme(dark)
		def, call := th.Tokens[code.Definition], th.Tokens[editor.TokenFunction]
		if !def.Bold || call.Bold || def.Color == call.Color {
			t.Errorf("dark %v: a definition (%v, bold %v) isn't set off from a call (%v, bold %v)", dark, def.Color, def.Bold, call.Color, call.Bold)
		}
		// The more of the two against the background: the one that stands out.
		if contrast(def.Color, th.Background) <= contrast(call.Color, th.Background) {
			t.Errorf("dark %v: a call stands out more than a definition", dark)
		}
		if th.Tokens[code.Control].Color == th.Tokens[editor.TokenKeyword].Color {
			t.Errorf("dark %v: if and func are one colour", dark)
		}
		if th.Tokens[editor.TokenConstant].Color == th.Tokens[editor.TokenNumber].Color {
			t.Errorf("dark %v: true and 1 are one colour", dark)
		}
		for _, k := range []editor.TokenKind{editor.TokenKeyword, editor.TokenFunction, editor.TokenType, editor.TokenConstant, editor.TokenNumber, editor.TokenString} {
			if k != code.Control && th.Tokens[k].Color == th.Tokens[code.Control].Color || th.Tokens[k].Color == def.Color {
				t.Errorf("dark %v: %s has a definition's colour, or a steering word's", dark, kinds[k])
			}
		}
	}
}

// Code is readable on the app's background, on the line with the caret, in a
// selection and on a changed line of a diff: 4.5:1 for all of it on the
// first two (WCAG's AA for text), comments included.
func TestThemeContrast(t *testing.T) {
	for _, dark := range []bool{false, true} {
		th, app := code.Theme(dark), kit.Light
		if dark {
			app = kit.Dark
		}
		if th.Background != app.Background || th.Text != app.Text {
			t.Errorf("dark %v: the editor isn't on the app's background", dark)
		}
		bg := th.Background
		grounds := []struct {
			name  string
			on    s.Color
			least float64
		}{
			{"the background", bg, 4.5},
			{"the caret's line", over(th.ActiveLine, bg), 4.5},
			{"a selection", over(th.Selection, bg), 3},
			{"a find match", over(th.Match, bg), 3},
			{"an added line", over(th.Added.Alpha(0.2), bg), 3},
			{"a deleted line", over(th.Deleted.Alpha(0.2), bg), 3},
		}
		for _, g := range grounds {
			for k, name := range kinds {
				if got := contrast(th.Tokens[k].Color, g.on); got < g.least {
					t.Errorf("dark %v: %s on %s is %.2f:1, under %.1f", dark, name, g.name, got, g.least)
				} else if testing.Verbose() {
					t.Logf("dark %v: %-12s on %-16s %5.2f", dark, name, g.name, got)
				}
			}
			for i, c := range th.Brackets {
				if got := contrast(c, g.on); got < g.least {
					t.Errorf("dark %v: bracket %d on %s is %.2f:1, under %.1f", dark, i, g.name, got, g.least)
				}
			}
		}
		// What isn't read but must be seen: 3:1 (WCAG's for marks), and the
		// numbers of the other lines a little under.
		for name, c := range map[string]s.Color{"the caret": th.Cursor, "an added mark": th.Added, "a deleted mark": th.Deleted, "a changed mark": th.Modified,
			"the caret's line number": th.ActiveLineNumber} {
			if got := contrast(over(c, bg), bg); got < 3 {
				t.Errorf("dark %v: %s is %.2f:1 on the background", dark, name, got)
			}
		}
		if got := contrast(over(th.LineNumber, bg), bg); got < 2.5 {
			t.Errorf("dark %v: line numbers are %.2f:1", dark, got)
		}
		if got := contrast(over(th.Selection, bg), bg); got < 1.2 {
			t.Errorf("dark %v: a selection is %.2f:1 on the background, too faint to see", dark, got)
		}
	}
}

// An editor has the app's look: its font and colours, a caret that glides,
// and brackets coloured by their depth in code, not in prose.
func TestLook(t *testing.T) {
	for file, brackets := range map[string]bool{"a.go": true, "a.py": true, "a.tsx": true, "a.json": true, "a.ps1": true, "a.md": false, "notes": false} {
		_, l := code.LanguageOf(file, "")
		b := editor.NewBuffer("f(x[0])\n")
		b.SetLanguage(l)
		for _, dark := range []bool{false, true} {
			st := code.Look(&editor.State{Buffer: b, SoftWrap: true}, dark)
			if st.Theme != code.Theme(dark) || st.Font != code.Font || st.LineHeight != code.LineHeight || !st.SmoothCaret || !st.SoftWrap {
				t.Errorf("%s: font %v, line height %v, gliding caret %v, wrap %v, or not the theme", file, st.Font, st.LineHeight, st.SmoothCaret, st.SoftWrap)
			}
			if st.BracketColors != brackets {
				t.Errorf("%s: brackets coloured %v", file, st.BracketColors)
			}
			// What MyGo has on by itself stays on.
			if st.NoStickyScroll || st.NoIndentGuides || st.NoFolding || st.NoActiveLine || st.NoScrollbars || st.Whitespace != editor.WhitespaceSelection {
				t.Errorf("%s: something MyGo shows by itself is off", file)
			}
			if d := code.NewDiff(keys.Map{}, file, "f(x)\n", "f(x[0])\n", dark); d.BracketColors != brackets || d.Theme != code.Theme(dark) {
				t.Errorf("%s: a diff's brackets coloured %v", file, d.BracketColors)
			}
		}
	}
}
