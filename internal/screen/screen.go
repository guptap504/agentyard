// Package screen turns a Rex capture into what a person would read: plain
// lines, escape sequences dropped. agentyard never reads a harness's state
// or its input box from the screen (the harness's hooks and status say
// those); it reads the last lines a launch left when it died, to say why.
package screen

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	csiRe    = regexp.MustCompile("\x1b\\[([0-9;?]*)([A-Za-z@])")
	oscRe    = regexp.MustCompile("\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")
	cursorRe = regexp.MustCompile("\x1b\\[(\\d+);(\\d+)H\\s*$")
)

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
		out = append(out, strings.TrimRight(plain(l), " \t\u00a0"))
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return out
}

// plain is one VT line's text. Only cursor-forward (CSI n C) moves
// anything; other sequences are dropped.
func plain(raw string) string {
	raw = strings.ReplaceAll(oscRe.ReplaceAllString(raw, ""), "\r", "")
	var b strings.Builder
	pos := 0
	for _, m := range csiRe.FindAllStringSubmatchIndex(raw, -1) {
		b.WriteString(raw[pos:m[0]])
		pos = m[1]
		if raw[m[4]:m[5]] == "C" {
			n, err := strconv.Atoi(raw[m[2]:m[3]])
			if err != nil || n < 1 {
				n = 1
			}
			b.WriteString(strings.Repeat(" ", n))
		}
	}
	b.WriteString(raw[pos:])
	return b.String()
}
