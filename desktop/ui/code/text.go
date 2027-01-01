package code

import (
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"
)

// TextOf is a buffer's text as it's saved, with its own line ends.
func TextOf(b *editor.Buffer) string {
	var out strings.Builder
	_, _ = b.Snapshot().WriteTo(&out)
	return out.String()
}

// Put makes a buffer's text another one, changing as little as it can: the
// caret and what's on screen stay.
func Put(b *editor.Buffer, text string) {
	from, to := b.String(), editor.NewBuffer(text).String()
	head := 0
	for head < len(from) && head < len(to) && from[head] == to[head] {
		head++
	}
	for head > 0 && (head < len(from) && !utf8.RuneStart(from[head]) || head < len(to) && !utf8.RuneStart(to[head])) {
		head--
	}
	tail := 0
	for tail < len(from)-head && tail < len(to)-head && from[len(from)-1-tail] == to[len(to)-1-tail] {
		tail++
	}
	for tail > 0 && !utf8.RuneStart(to[len(to)-tail]) {
		tail--
	}
	b.EndGroup()
	b.Edit(editor.Edit{Start: head, End: len(from) - tail, Text: to[head : len(to)-tail]})
	if TextOf(b) != text { // the line endings are others
		b.Reset(text)
	}
}
