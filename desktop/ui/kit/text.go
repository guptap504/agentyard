package kit

import (
	"fmt"
	"strings"
	"unicode"
)

// Visible writes out the characters of a text that don't show or that
// change how what's around them reads: controls, zero-width characters, and
// those that turn the direction of text. What the user approves must read as
// what the agent gets.
func Visible(text string) string {
	hidden := func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' || unicode.Is(unicode.Cf, r) }
	if strings.IndexFunc(text, hidden) < 0 {
		return text
	}
	var b strings.Builder
	last := rune(0)
	for _, r := range text {
		switch {
		case r == '\u200d' && (last > 0x2000 || last == '\ufe0f'): // joins an emoji's parts
			b.WriteRune(r)
		case hidden(r):
			fmt.Fprintf(&b, "‹U+%04X›", r)
		default:
			b.WriteRune(r)
		}
		last = r
	}
	return b.String()
}
