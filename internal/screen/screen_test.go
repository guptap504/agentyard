package screen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/state"
)

// Real captures from the walking skeleton (skeleton/logs/runN/pane-*.txt,
// `rex capture --format text`): plain text, no cursor.
func TestRealCaptures(t *testing.T) {
	for _, tc := range []struct {
		file string
		box  state.Box
		text string
	}{
		{"run1-backend-empty.txt", state.BoxEmpty, ""},
		{"run5-frontend-empty.txt", state.BoxEmpty, ""},
		{"run3-frontend-text.txt", state.BoxText, "also, could you add a --reverse flag later"},
		{"run4-frontend-typing.txt", state.BoxText, "quick question: how is the backend part going?"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("testdata", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			got := Classify(string(b), 0, 0, 0)
			if got.Box != tc.box || got.Text != tc.text {
				t.Fatalf("Classify = %+v, want box %v text %q", got, tc.box, tc.text)
			}
		})
	}
}

const rule = "────────────────────────────────────────────────────────────"

// vt builds a VT capture: scrollback lines, then the screen's lines, then
// the extra_cursor position.
func vt(scrollback int, screen []string, row, col int) string {
	var lines []string
	for i := range scrollback {
		lines = append(lines, fmt.Sprintf("old output %d", i))
	}
	lines = append(lines, screen...)
	s := strings.Join(lines, "\n")
	if row > 0 {
		s += fmt.Sprintf("\x1b[%d;%dH", row, col)
	}
	return s
}

func classifyVT(capture string, rows int) Result {
	rest, row, col := SplitCursor(capture)
	return Classify(rest, rows, row, col)
}

func TestVTCaptures(t *testing.T) {
	footer := "  \x1b[38;2;153;153;153m⏸ manual mode on · ? for shortcuts\x1b[39m"
	box := func(lines ...string) []string {
		return append(append([]string{"\x1b[1m⏺\x1b[0m Done.", "", "\x1b[38;2;80;80;80m" + rule + "\x1b[39m"}, lines...), rule, footer)
	}
	cases := []struct {
		name     string
		screen   []string
		row, col int
		box      state.Box
		text     string
	}{
		{"empty, cursor at 4;3", box("❯ "), 4, 3, state.BoxEmpty, ""},
		{"empty, no cursor", box("❯ "), 0, 0, state.BoxEmpty, ""},
		{"empty, bare glyph", box("❯"), 4, 3, state.BoxEmpty, ""},
		{"typed, cursor after the text", box("❯ half typed"), 4, 13, state.BoxText, "half typed"},
		{"typed, Ctrl-A moved the cursor to the start", box("❯ half typed"), 4, 3, state.BoxText, "half typed"},
		{"typed with colour", box("❯ \x1b[38;2;255;255;255mhello\x1b[39m"), 4, 8, state.BoxText, "hello"},
		{"cursor-forward gap", box("❯\x1b[1Cx\x1b[2Cy"), 4, 8, state.BoxText, "x  y"},
		{"paste chip", box("❯ [Pasted text #12 +3 lines]"), 4, 30, state.BoxText, "[Pasted text #12 +3 lines]"},
		{"slash menu prefix", box("❯ /"), 4, 4, state.BoxText, "/"},
		{"multi-line input", box("❯ line one", "  line two"), 5, 11, state.BoxText, "❯ line one / line two"},
		{"faint hint in an empty box", box("❯ \x1b[2mTry \"fix lint errors\"\x1b[22m"), 4, 3, state.BoxEmpty, ""},
		{"grey 256-colour hint", box("❯ \x1b[38;5;244msuggestion\x1b[39m"), 4, 3, state.BoxEmpty, ""},
		{"OSC in the line is ignored", box("❯ \x1b]8;;http://x\x1b\\\x1b]8;;\x1b\\"), 4, 3, state.BoxEmpty, ""},
		{"empty, cursor elsewhere (redraw)", box("❯ "), 2, 1, state.BoxNone, ""},
		{"permission dialog", []string{"⏺ Bash(touch x)", rule, " Bash command", "   touch /workspace/x", " Do you want to proceed?", " ❯ 1. Yes", "   2. Yes, and don't ask again", "   3. No"}, 6, 2, state.BoxNone, ""},
		{"AskUserQuestion", []string{rule, " ☐ Drink", " Tea or coffee?", " ❯ 1. Tea", "   2. Coffee", "   3. Type something else"}, 4, 2, state.BoxNone, ""},
		{"Rewind", []string{rule, " Rewind", "   fix the tests", " ❯ (current)", " enter to continue"}, 4, 2, state.BoxNone, ""},
		{"menu under the box (classic renderer)", append(box("❯ /"), " ❯ /clear   Clear conversation history", "   /compact  Compact"), 4, 4, state.BoxNone, ""},
		{"auto-mode dialog after SessionStart (skeleton surprise 1)", []string{rule, " Make auto mode your default permission mode?", " ❯ Yes, set auto mode as my default permission mode", "   No, keep bypass permissions"}, 3, 2, state.BoxNone, ""},
		{"no rules at all (first-run theme screen)", []string{"Choose the text style that looks best with your terminal", "❯ 1. Dark mode"}, 2, 1, state.BoxNone, ""},
		{"short dashes aren't rules", []string{"────", "❯ ", "────"}, 2, 3, state.BoxNone, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// 150 lines of scrollback before a screen of len(screen) rows, as
			// Rex's active area holds more lines than the screen.
			got := classifyVT(vt(150, c.screen, c.row, c.col), len(c.screen))
			if got.Box != c.box || (c.text != "" && got.Text != c.text) {
				t.Fatalf("Classify = %+v, want box %v text %q", got, c.box, c.text)
			}
			if got.Box == state.BoxNone && got.Reason == "" {
				t.Error("none needs a reason")
			}
		})
	}
}

// Claude Code writes the conversation's title into the box's top border;
// the box is still there (it read as a dialog, so the agent showed as
// blocked and messages weren't typed in).
func TestTitledBox(t *testing.T) {
	top := strings.Repeat("─", 100) + " Fix the login bug ─"
	screen := []string{"⏺ Done.", "", "  ⎿  the tests pass", "", top, "❯ ", rule, "  ⏸ manual mode on · ? for shortcuts"}
	if got := classifyVT(vt(3, screen, 6, 3), len(screen)); got.Box != state.BoxEmpty {
		t.Fatalf("empty box with a title: %+v", got)
	}
	screen[5] = "❯ hello there"
	if got := classifyVT(vt(0, screen, 6, 16), len(screen)); got.Box != state.BoxText || got.Text != "hello there" {
		t.Fatalf("typed text with a title: %+v", got)
	}
	// Lines that only look a bit like a border aren't one.
	for _, l := range []string{
		"──" + strings.Repeat("x", 30) + "─",                           // no spaces round the label
		"──── a │ b ────────────────────────",                          // a table
		"text ───────────────────────────────",                         // doesn't start with the line
		strings.Repeat("─", 20) + " a ─── b " + strings.Repeat("─", 5), // two labels
	} {
		if isRule(l) {
			t.Errorf("isRule(%q) = true", l)
		}
	}
}

func TestSplitCursor(t *testing.T) {
	rest, row, col := SplitCursor("a\nb\x1b[38;3H\n")
	if rest != "a\nb" || row != 38 || col != 3 {
		t.Errorf("SplitCursor = %q %d %d", rest, row, col)
	}
	if rest, row, _ := SplitCursor("no cursor"); rest != "no cursor" || row != 0 {
		t.Errorf("no cursor: %q %d", rest, row)
	}
}

func TestHint(t *testing.T) {
	screen := []string{rule, "❯ \x1b[90mTry something\x1b[0m", rule}
	got := Classify(strings.Join(screen, "\n"), 3, 2, 3)
	if got.Box != state.BoxEmpty || got.Hint != "Try something" {
		t.Errorf("got %+v", got)
	}
}

// agy 1.5.32's box, captured by the agy IT (internal/harness/agy), with
// the cursor appended as the capture reports it.
func TestClassifyAgy(t *testing.T) {
	for _, tc := range []struct {
		file string
		box  state.Box
		text string
	}{
		{"agy-1.5.32-empty.vt", state.BoxEmpty, ""},
		{"agy-1.5.32-text.vt", state.BoxText, "hello agy"},
	} {
		b, err := os.ReadFile(filepath.Join("testdata", tc.file))
		if err != nil {
			t.Fatal(err)
		}
		vt, row, col := SplitCursor(string(b))
		if got := ClassifyWith(NewPrompt(">", 3), vt, 24, row, col); got.Box != tc.box || got.Text != tc.text {
			t.Errorf("%s: %+v", tc.file, got)
		}
		if got := Classify(vt, 24, row, col); got.Box != state.BoxNone {
			t.Errorf("%s read as Claude's box: %+v", tc.file, got)
		}
	}
	// The cursor off the prompt (agy redrawing) isn't an empty box.
	b, _ := os.ReadFile(filepath.Join("testdata", "agy-1.5.32-empty.vt"))
	vt, row, _ := SplitCursor(string(b))
	if got := ClassifyWith(NewPrompt(">", 3), vt, 24, row, 9); got.Box != state.BoxNone {
		t.Errorf("cursor elsewhere: %+v", got)
	}
}

// A truecolour or 256-colour background has a 2 or 5 among its
// parameters: neither is dim.
func TestBackgroundIsNoDim(t *testing.T) {
	for params, want := range map[string]bool{
		"48;2;20;27;34": false, "58;2;1;2;3": false, "48;5;2": false,
		"2": true, "38;5;244": true, "48;2;20;27;34;2": true,
	} {
		if got := sgrFaint(params, false); got != want {
			t.Errorf("sgrFaint(%q) = %v, want %v", params, got, want)
		}
	}
}
