package kit

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Hidden says that a character doesn't show, or changes how those around it
// read: controls, zero-width and filler characters, and those that turn the
// direction of text. Tabs and line ends aren't. ZWJ and the variation
// selectors of emoji are, though they may belong where they stand (Visible).
func Hidden(r rune) bool {
	switch {
	case r == '\t' || r == '\n' || r == '\r':
		return false
	case r < 0x20, r >= 0x7f && r <= 0x9f:
		return true
	case r < 0xad:
		return false
	case r == 0x2028, r == 0x2029, r == 0x2800: // line ends of their own; an empty Braille cell
		return true
	}
	return unicode.In(r, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) && !unicode.Is(unicode.Prepended_Concatenation_Mark, r)
}

const (
	maxMarks  = 8  // on one letter; no writing has more, and thousands take the system minutes to lay out
	maxBlank  = 3  // empty lines in a row
	maxSpaces = 64 // spaces in a row, but at a line's start
)

// Visible writes out what a text hides: the characters that don't show or that
// change how what's around them reads, and empty room that pushes the rest out
// of sight. What the user approves must read as what the agent gets.
func Visible(text string) string {
	return rewrite(text, true)
}

// Calm is a text of an agent's as it is, but for what would turn the text
// after it around, or take long to lay out.
func Calm(text string) string {
	return rewrite(text, false)
}

func turns(r rune) bool { return r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 }

func rewrite(text string, all bool) string {
	var b strings.Builder
	b.Grow(len(text))
	last, marks := rune(0), 0                       // the last character written, and the marks on it
	lines, spaces, blank, inside := 0, 0, "", false // line ends and spaces not yet written; whether the line has text
	flush := func() {
		switch {
		case !all:
		case lines > maxBlank+1:
			fmt.Fprintf(&b, "\n‹%d empty lines›\n", lines-1)
		default:
			b.WriteString(strings.Repeat("\n", lines))
		}
		if spaces > maxSpaces && inside {
			fmt.Fprintf(&b, " ‹%d spaces› ", spaces)
		} else {
			b.WriteString(blank)
		}
		lines, spaces, blank = 0, 0, ""
	}
	drop := func() {
		if marks > maxMarks {
			fmt.Fprintf(&b, "‹%d more marks›", marks-maxMarks)
		}
		marks = 0
	}
	room := 0 // where the spaces under way begin
	for i, r := range text {
		if all && (r == '\n' || r == ' ' || r == '\t' || r != '\r' && unicode.Is(unicode.Zs, r)) {
			drop()
			if r == '\n' {
				lines, spaces, blank, inside = lines+1, 0, "", false
			} else {
				if spaces == 0 {
					room = i
				}
				spaces++
				blank = text[room : i+len(string(r))]
			}
			last = r
			continue
		}
		if all && (lines > 0 || spaces > 0) {
			flush()
		}
		inside = true
		if unicode.Is(unicode.M, r) && !unicode.Is(unicode.Variation_Selector, r) && r != 0x34f {
			if marks++; marks <= maxMarks {
				b.WriteRune(r)
			}
			continue
		}
		drop()
		emoji := last > 0x2000 && !Hidden(last)
		switch {
		case r == '\u200d' && (emoji || last == '\ufe0f'), // joins an emoji's parts
			(r == '\ufe0e' || r == '\ufe0f') && (emoji || last == '#' || last == '*' || last == '©' || last == '®' || last >= '0' && last <= '9'):
			b.WriteRune(r)
		case all && (Hidden(r) || r == '\r'), turns(r):
			fmt.Fprintf(&b, "‹U+%04X›", r)
		default:
			b.WriteRune(r)
		}
		last = r
	}
	drop()
	if all && lines > maxBlank+1 {
		fmt.Fprintf(&b, "\n‹%d empty lines›", lines)
	} else if all {
		flush()
	}
	return b.String()
}

// longBlock is how much text one element lays out: what a paragraph takes
// grows faster than its length, to minutes for a megabyte without a line end.
const longBlock = 8 << 10

// Blocks cuts a text into parts short enough to lay out, at a line's end where
// there is one, else at a space.
func Blocks(text string) []string {
	var out []string
	for len(text) > longBlock {
		n, skip := longBlock, 0
		if i := strings.LastIndexByte(text[:longBlock], '\n'); i > 0 {
			n, skip = i, 1 // the next block starts a line anyway
		} else if i := strings.LastIndexByte(text[:longBlock], ' '); i > longBlock/2 {
			n = i + 1
		} else {
			for n > 1 && !utf8.RuneStart(text[n]) {
				n--
			}
		}
		out = append(out, text[:n])
		text = text[n+skip:]
	}
	return append(out, text)
}

// Long shows a text that may be of any length, to be selected and copied.
func Long(text string, styles ...s.Attr) {
	parts := Blocks(text)
	if len(parts) == 1 {
		ui.Text(text).Selectable().Style(styles...)
		return
	}
	ui.Column().Style(Wide).Children(func() {
		for _, x := range parts {
			ui.Text(x).Selectable().Style(append([]s.Attr{Wide}, styles...)...)
		}
	})
}
