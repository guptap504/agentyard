package copilot

import (
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/screen/vt"
)

// ReadBox reads Copilot's input box from a capture (harness.Status.Screen).
// 1.0.129 draws it two ways, by what the terminal answers to its colour
// queries:
//
//   - under Rex, with half blocks: "╻▄▄…", "┃ text", "╹▀▀…" (earlier
//     prompts in the scrollback are framed by ▄ and ▀ alone, no corner);
//   - elsewhere (tmux), between two rules of ─, the line starting "❯".
//
// Text on the input line in a normal colour is typed; faint text is the
// placeholder. An empty box counts only with the cursor where Copilot
// puts it, two columns after the mark.
func ReadBox(capture string, rows, cursorRow, cursorCol int) harness.Box {
	lines := vt.Lines(capture, rows)
	top, bot := -1, -1
	for i := len(lines) - 1; i >= 0 && top < 0; i-- {
		t := border(lines[i].Text)
		switch {
		case bot < 0 && (t == "╹▀" || t == "─"):
			bot = i
		case bot >= 0 && (t == "╻▄" && border(lines[bot].Text) == "╹▀" || t == "─" && border(lines[bot].Text) == "─"):
			top = i
		}
	}
	if top < 0 {
		return harness.Box{State: harness.BoxNone, Reason: "no input box (a dialog or menu is up)"}
	}
	if bot == top+1 {
		return harness.Box{State: harness.BoxNone, Reason: "the box's borders don't frame an input line"}
	}
	in := lines[top+1]
	text, mark := afterMark(in.Text)
	if !mark {
		return harness.Box{State: harness.BoxNone, Reason: "the box's first line has no ┃ or ❯ (a dialog is up)"}
	}
	if bot-top > 2 { // more than one line typed
		parts := []string{strings.TrimSpace(text)}
		for _, l := range lines[top+2 : bot] {
			t, _ := afterMark(l.Text)
			parts = append(parts, strings.TrimSpace(t))
		}
		return harness.Box{State: harness.BoxText, Text: strings.Join(parts, " / ")}
	}
	if typed, _ := afterMark(in.Typed); strings.TrimSpace(typed) != "" {
		return harness.Box{State: harness.BoxText, Text: strings.TrimSpace(text)}
	}
	// The capture's lines are the screen's, so line i is row i+1.
	if cursorRow != 0 && (cursorRow != top+2 || cursorCol != promptCol) {
		return harness.Box{State: harness.BoxNone, Reason: "the cursor isn't on the input line (Copilot is redrawing, or focus left it)"}
	}
	return harness.Box{State: harness.BoxEmpty, Hint: strings.TrimSpace(text)}
}

// promptCol is the cursor's column in an empty box (1-based).
const promptCol = 3

// border says which border a line is: "╻▄" or "╹▀" (a corner, then at
// least 19 of the half block), "─" (a rule of at least 20), else "".
// A sidebar's │ or ┃ at the right edge is no part of it.
func border(t string) string {
	r := []rune(strings.TrimSpace(trimEdge(t)))
	if len(r) < 20 {
		return ""
	}
	fill := func(c rune, from int) bool {
		for _, x := range r[from:] {
			if x != c {
				return false
			}
		}
		return true
	}
	switch {
	case r[0] == '╻' && fill('▄', 1):
		return "╻▄"
	case r[0] == '╹' && fill('▀', 1):
		return "╹▀"
	case fill('─', 0):
		return "─"
	}
	return ""
}

// afterMark is a box line's text after its mark (┃ or ❯, at its start
// after blanks), and whether it has one.
func afterMark(t string) (string, bool) {
	t = trimEdge(t)
	s := strings.TrimLeft(t, " ")
	for _, m := range []string{"┃", "❯"} {
		if rest, ok := strings.CutPrefix(s, m); ok {
			return rest, true
		}
	}
	return t, false
}

// trimEdge drops a sidebar's border at a line's right edge: a │ or ┃
// after two blanks or more.
func trimEdge(t string) string {
	s := strings.TrimRight(t, " ")
	for _, e := range []string{"┃", "│"} {
		if rest, ok := strings.CutSuffix(s, e); ok && strings.HasSuffix(rest, "  ") {
			return strings.TrimRight(rest, " ")
		}
	}
	return t
}
