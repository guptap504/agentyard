// Package vt reads a terminal capture's lines as text, telling typed text
// from faint text (a hint or placeholder), for a harness adapter that
// reads its own input box (harness.Status.Screen). It imports nothing of
// agentyard's, so an adapter can. Its colour rules are internal/screen's.
package vt

import (
	"regexp"
	"strconv"
	"strings"
)

// Line is one screen line as plain text, and as what's typed: faint cells
// are spaces in Typed.
type Line struct {
	Text, Typed string
}

var (
	csiRe = regexp.MustCompile("\x1b\\[([0-9;?]*)([A-Za-z@])")
	oscRe = regexp.MustCompile("\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")
)

// Lines is a capture's last rows lines (all of them if rows is 0), each as
// plain and typed text, trailing blanks trimmed. Only cursor-forward (CSI
// n C) and SGR (CSI … m) matter; other sequences are dropped.
func Lines(capture string, rows int) []Line {
	lines := strings.Split(capture, "\n")
	if rows > 0 && len(lines) > rows {
		lines = lines[len(lines)-rows:]
	}
	out := make([]Line, len(lines))
	for i, l := range lines {
		var text, typed strings.Builder
		parse(l, func(r rune, faint bool) {
			text.WriteRune(r)
			if faint {
				r = ' '
			}
			typed.WriteRune(r)
		})
		out[i] = Line{Text: strings.TrimRight(text.String(), " \t\u00a0"), Typed: strings.TrimRight(typed.String(), " \t\u00a0")}
	}
	return out
}

func parse(raw string, emit func(r rune, faint bool)) {
	raw = strings.ReplaceAll(oscRe.ReplaceAllString(raw, ""), "\r", "")
	faint := false
	pos := 0
	for _, m := range csiRe.FindAllStringSubmatchIndex(raw, -1) {
		for _, r := range raw[pos:m[0]] {
			emit(r, faint)
		}
		pos = m[1]
		params, cmd := raw[m[2]:m[3]], raw[m[4]:m[5]]
		switch cmd {
		case "C":
			n, err := strconv.Atoi(params)
			if err != nil || n < 1 {
				n = 1
			}
			for range n {
				emit(' ', faint)
			}
		case "m":
			faint = sgrFaint(params, faint)
		}
	}
	for _, r := range raw[pos:] {
		emit(r, faint)
	}
}

// sgrFaint applies one SGR sequence to the faint flag: dim (2), bright
// black (90), and grey 256-colour or truecolour foregrounds are faint;
// reset, normal intensity and default foreground clear it. Background
// colours change nothing.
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
		case (p == 48 || p == 58) && i+1 < len(ps):
			// A background or underline colour: its own parameters (a 2
			// in them is no dim).
			if ps[i+1] == 2 {
				i += 4
			} else if ps[i+1] == 5 {
				i += 2
			}
		}
	}
	return faint
}
