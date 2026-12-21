// Package screen reads Claude Code's input box from a Rex capture (PLAN.md
// §3 guard 3). It is the Go port of spike P2's claude-box.py.
//
// What Claude Code 2.1.351 draws at the bottom of its screen:
//
//	────────────────────  full-width rule (U+2500)          <- box top
//	❯ <input line 1>       U+276F, then a no-break space (text) or space (vt)
//	  <input line 2..>     continuation lines, indented 2
//	────────────────────  full-width rule                   <- box bottom
//	  ⏵⏵ bypass permissions on (shift+tab to cycle)        <- footer
//
// Dialogs (permission, AskUserQuestion, trust, Rewind) draw one rule above
// themselves and no box under it.
package screen

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/guptap504/agentyard/internal/state"
)

// Result is one classification.
type Result struct {
	Box    state.Box
	Text   string // what's in the box, for BoxText
	Reason string // why, for BoxNone
	Hint   string // faint placeholder text in an empty box
}

var (
	csiRe    = regexp.MustCompile("\x1b\\[([0-9;?]*)([A-Za-z@])")
	oscRe    = regexp.MustCompile("\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")
	cursorRe = regexp.MustCompile("\x1b\\[(\\d+);(\\d+)H\\s*$")
)

// Prompt is how a harness draws the first line of its input box: a mark,
// then a space (or a no-break space), then the input; with the box
// empty, the cursor sits at CursorCol (1-based) of that line.
type Prompt struct {
	Mark      string
	CursorCol int
	re        *regexp.Regexp
}

// NewPrompt is the prompt with mark whose empty box has the cursor at
// col (a harness's Status.Prompt).
func NewPrompt(mark string, col int) Prompt {
	key := fmt.Sprint(col, mark)
	if p, ok := prompts.Load(key); ok {
		return p.(Prompt)
	}
	p := Prompt{Mark: mark, CursorCol: col, re: regexp.MustCompile("^" + regexp.QuoteMeta(mark) + "([ \u00a0]|$)")}
	prompts.Store(key, p)
	return p
}

var prompts sync.Map // NewPrompt's, by col and mark

// defaultPrompt is Classify's: "❯ ", above (Claude Code's).
var defaultPrompt = NewPrompt("❯", 3)

// SplitCursor takes the cursor position off the end of a VT capture made
// with extra_cursor (a final CSI row;col H, 1-based, relative to the
// screen). row and col are 0 when there's none.
func SplitCursor(vt string) (rest string, row, col int) {
	m := cursorRe.FindStringSubmatchIndex(vt)
	if m == nil {
		return vt, 0, 0
	}
	row, _ = strconv.Atoi(vt[m[2]:m[3]])
	col, _ = strconv.Atoi(vt[m[4]:m[5]])
	return vt[:m[0]], row, col
}

// Classify reads the box from a capture: VT (escape sequences kept) or
// plain text. A capture can hold more lines than the screen, so only the
// last rows lines count (all of them if rows is 0). cursorRow and
// cursorCol are 1-based screen coordinates, or 0 when unknown.
func Classify(capture string, rows, cursorRow, cursorCol int) Result {
	return ClassifyWith(defaultPrompt, capture, rows, cursorRow, cursorCol)
}

// ClassifyWith is Classify for a harness's prompt.
func ClassifyWith(p Prompt, capture string, rows, cursorRow, cursorCol int) Result {
	lines := strings.Split(capture, "\n")
	if rows > 0 && len(lines) > rows {
		lines = lines[len(lines)-rows:]
	}
	cells := make([][]cell, len(lines))
	text := make([]string, len(lines))
	for i, l := range lines {
		cells[i] = parseLine(l)
		text[i] = strings.TrimRight(plain(cells[i]), " \t")
	}
	var rules []int
	for i, t := range text {
		if isRule(t) {
			rules = append(rules, i)
		}
	}
	if len(rules) < 2 {
		return Result{Box: state.BoxNone, Reason: "no input box (dialog or menu up)"}
	}
	top, bot := rules[len(rules)-2], rules[len(rules)-1]
	if bot == top+1 || !p.re.MatchString(text[top+1]) {
		return Result{Box: state.BoxNone, Reason: "the last two rules don't frame the prompt"}
	}
	for _, t := range text[bot+1:] {
		if strings.Contains(t, "❯") {
			return Result{Box: state.BoxNone, Reason: "a menu or selection list below the box"}
		}
	}
	if bot-top > 2 {
		parts := make([]string, 0, bot-top-1)
		for _, t := range text[top+1 : bot] {
			parts = append(parts, strings.TrimSpace(t))
		}
		return Result{Box: state.BoxText, Text: strings.Join(parts, " / ")}
	}
	var typed, hint strings.Builder
	if first := cells[top+1]; len(first) > 1+len([]rune(p.Mark)) {
		for _, c := range first[1+len([]rune(p.Mark)):] { // after the mark and its space
			if c.faint {
				hint.WriteRune(c.r)
			} else {
				typed.WriteRune(c.r)
			}
		}
	}
	if strings.TrimSpace(typed.String()) != "" {
		return Result{Box: state.BoxText, Text: strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(text[top+1], p.Mark), "\u00a0"))}
	}
	// The capture starts at the top of the screen, so line i is row i+1.
	if cursorRow != 0 && (cursorRow != top+2 || cursorCol != p.CursorCol) {
		return Result{Box: state.BoxNone, Reason: "the cursor isn't at the start of the prompt (Claude is redrawing, or focus left the input)"}
	}
	return Result{Box: state.BoxEmpty, Hint: strings.TrimSpace(hint.String())}
}

// isRule reports whether a line is one of the input box's borders: a
// line of ─, which may have a label in it (Claude Code writes the
// conversation's title into the top one: "──── Fix the login bug ─").
func isRule(t string) bool {
	if len([]rune(t)) < 20 || !strings.HasPrefix(t, "──") || !strings.HasSuffix(t, "─") {
		return false
	}
	if strings.Trim(t, "─") == "" {
		return true
	}
	label := strings.Trim(t, "─")
	return strings.HasPrefix(label, " ") && strings.HasSuffix(label, " ") && !strings.ContainsAny(label, "─│┼╭╮╰╯")
}

type cell struct {
	r     rune
	faint bool // dim or grey: a hint or placeholder, not typed text
}

func plain(cs []cell) string {
	var b strings.Builder
	for _, c := range cs {
		b.WriteRune(c.r)
	}
	return b.String()
}

// parseLine turns one VT line into cells, tracking which are faint. Only
// cursor-forward (CSI n C) and SGR (CSI … m) matter; other sequences are
// dropped.
func parseLine(raw string) []cell {
	raw = strings.ReplaceAll(oscRe.ReplaceAllString(raw, ""), "\r", "")
	var out []cell
	faint := false
	pos := 0
	emit := func(s string) {
		for _, r := range s {
			out = append(out, cell{r, faint})
		}
	}
	for _, m := range csiRe.FindAllStringSubmatchIndex(raw, -1) {
		emit(raw[pos:m[0]])
		pos = m[1]
		params, cmd := raw[m[2]:m[3]], raw[m[4]:m[5]]
		switch cmd {
		case "C":
			n, err := strconv.Atoi(params)
			if err != nil || n < 1 {
				n = 1
			}
			for range n {
				out = append(out, cell{' ', faint})
			}
		case "m":
			faint = sgrFaint(params, faint)
		}
	}
	emit(raw[pos:])
	return out
}

// sgrFaint applies one SGR sequence to the faint flag: dim (2), bright
// black (90), and grey 256-colour or truecolour foregrounds are faint;
// reset, normal intensity and default foreground clear it.
func sgrFaint(params string, faint bool) bool {
	if params == "" {
		params = "0"
	}
	var ps []int
	for p := range strings.SplitSeq(params, ";") {
		n, _ := strconv.Atoi(p)
		ps = append(ps, n)
	}
	for i := 0; i < len(ps); i++ {
		switch p := ps[i]; {
		case p == 0 || p == 22 || p == 39:
			faint = false
		case p == 2 || p == 90:
			faint = true
		case p == 38 && i+4 < len(ps) && ps[i+1] == 2:
			r, g, b := ps[i+2], ps[i+3], ps[i+4]
			hi, lo := max(r, g, b), min(r, g, b)
			faint = hi-lo < 16 && hi < 200 // grey, not white
			i += 4
		case p == 38 && i+2 < len(ps) && ps[i+1] == 5:
			faint = (ps[i+2] >= 240 && ps[i+2] <= 250) || ps[i+2] == 8
			i += 2
		case (p == 48 || p == 58) && i+1 < len(ps) && ps[i+1] == 2:
			i += 4 // a background or underline colour: its 2 is no dim (as in vt)
		case (p == 48 || p == 58) && i+1 < len(ps) && ps[i+1] == 5:
			i += 2
		}
	}
	return faint
}

// Text is a capture as plain lines, blank ones at the end dropped: what a
// person would read on the screen. Only the last rows lines count (all of
// them if rows is 0).
func Text(capture string, rows int) []string {
	lines := strings.Split(capture, "\n")
	if rows > 0 && len(lines) > rows {
		lines = lines[len(lines)-rows:]
	}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, strings.TrimRight(plain(parseLine(l)), " \t\u00a0"))
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return out
}
