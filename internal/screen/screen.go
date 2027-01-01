// Package screen turns a Rex capture into what a person would read: plain
// lines, escape sequences dropped. agentyard never reads a harness's state
// or its input box from the screen (the harness's hooks and status say
// those); it reads the last lines a launch left when it died, to say why, and
// shows the user a prompt in their chat.
package screen

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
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

var wordRE = regexp.MustCompile(`[\pL\pN]`)

// run is a part of a line with one background.
type run struct {
	at, end int // in characters
	back    string
	text    string
}

// runs are a VT line's parts by their background.
func runs(raw string) []run {
	raw = strings.ReplaceAll(oscRe.ReplaceAllString(raw, ""), "\r", "")
	var out []run
	back, turned, at := "", false, 0
	add := func(s string) {
		if s == "" {
			return
		}
		b, n := back, utf8.RuneCountInString(s)
		if turned {
			b += " turned"
		}
		if i := len(out) - 1; i >= 0 && out[i].back == b {
			out[i].text += s
			out[i].end += n
		} else {
			out = append(out, run{at, at + n, b, s})
		}
		at += n
	}
	pos := 0
	for _, m := range csiRe.FindAllStringSubmatchIndex(raw, -1) {
		add(raw[pos:m[0]])
		pos = m[1]
		switch args := raw[m[2]:m[3]]; raw[m[4]:m[5]] {
		case "C":
			n, _ := strconv.Atoi(args)
			add(strings.Repeat(" ", min(max(n, 1), 1000)))
		case "m":
			p := strings.Split(args, ";")
			for i := 0; i < len(p); i++ {
				n, _ := strconv.Atoi(p[i])
				switch {
				case n == 0:
					back, turned = "", false
				case n == 7:
					turned = true
				case n == 27:
					turned = false
				case n == 49:
					back = ""
				case n >= 40 && n <= 47, n >= 100 && n <= 107:
					back = p[i]
				case n == 38 || n == 48:
					end := i + 1
					if i+1 < len(p) && p[i+1] == "5" {
						end = i + 3
					} else if i+1 < len(p) && p[i+1] == "2" {
						end = i + 5
					}
					end = min(end, len(p))
					if n == 48 {
						back = strings.Join(p[i:end], ";")
					}
					i = end - 1
				}
			}
		}
	}
	add(raw[pos:])
	return out
}

// Marks are the last rows lines of a capture that have a choice marked by its
// background alone, as they read with that in brackets: by the line as Text
// has it. What's marked stands out from both its sides, and isn't part of a
// block of several lines.
func Marks(capture string, rows int) map[string]string {
	lines := strings.Split(strings.TrimRight(capture, "\r\n \t"), "\n")
	lines = lines[max(0, len(lines)-rows):]
	all := make([][]run, len(lines))
	for i, l := range lines {
		all[i] = runs(l)
	}
	beside := func(i int, r run) bool { // the line i goes on with it
		if i < 0 || i >= len(all) {
			return false
		}
		for _, x := range all[i] {
			if x.back == r.back && x.at < r.end && r.at < x.end {
				return true
			}
		}
		return false
	}
	out := map[string]string{}
	for i, rs := range all {
		var b, was strings.Builder
		marked := false
		for j, r := range rs {
			was.WriteString(r.text)
			left, right := "", ""
			if j > 0 {
				left = rs[j-1].back
			}
			if j < len(rs)-1 {
				right = rs[j+1].back
			}
			if r.back == "" || !wordRE.MatchString(r.text) || r.back == left || r.back == right || left != right || beside(i-1, r) || beside(i+1, r) {
				b.WriteString(r.text)
				continue
			}
			marked = true
			text := strings.TrimSpace(r.text)
			before, after, _ := strings.Cut(r.text, text)
			b.WriteString(before[:max(0, len(before)-1)] + "[" + text + "]" + after[min(1, len(after)):])
		}
		if marked {
			out[strings.TrimRight(was.String(), " \t\u00a0")] = strings.TrimRight(b.String(), " \t\u00a0")
		}
	}
	return out
}
