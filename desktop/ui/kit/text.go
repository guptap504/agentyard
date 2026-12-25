package kit

import (
	"strconv"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/guptap504/agentyard/internal/plaintext"
)

// Hidden says that a character doesn't show, or changes how those around it
// read (plaintext.Hidden).
func Hidden(r rune) bool { return plaintext.Hidden(r) }

// Visible writes out what a text hides: the characters that don't show or that
// change how what's around them reads, and empty room that pushes the rest out
// of sight. What the user approves must read as what the agent gets.
func Visible(text string) string { return plaintext.Visible(text) }

// Calm is a text of an agent's as it is, but for what would turn the text
// after it around, or take long to lay out.
func Calm(text string) string { return plaintext.Calm(text) }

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

// Thousands writes a count with commas: 100,000.
func Thousands(n int) string {
	t := strconv.Itoa(n)
	for i := len(t) - 3; i > 0; i -= 3 {
		t = t[:i] + "," + t[i:]
	}
	return t
}
