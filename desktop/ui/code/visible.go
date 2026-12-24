package code

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Agents write the names and the files shown here. A character that shows as
// nothing, or that turns the text around it (Trojan Source), is shown as what
// it is.

// hidden says that a character doesn't show by itself, or changes how others
// do. Tabs and line ends aren't.
func hidden(r rune) bool {
	switch {
	case r == '\t' || r == '\n' || r == '\r':
		return false
	case r < 0x20, r >= 0x7f && r <= 0x9f:
		return true
	case r < 0xad:
		return false
	}
	switch r {
	case 0xad, 0x61c, 0x180e, 0x200b, 0x200e, 0x200f, 0x2028, 0x2029, 0x3164, 0xfeff, 0xffa0:
		return true
	}
	return r >= 0x202a && r <= 0x202e || r >= 0x2060 && r <= 0x206f || r >= 0xfff9 && r <= 0xfffc || r >= 0xe0000 && r <= 0xe007f
}

func shown(r rune) string { return fmt.Sprintf("[U+%04X]", r) }

// Text is a text with what's hidden in it shown. Use it for what is only
// read; an editor keeps its text and has Marks.
func Text(text string) string {
	if strings.IndexFunc(text, hidden) < 0 && utf8.ValidString(text) {
		return text
	}
	var b strings.Builder
	for _, r := range text { // a byte that isn't UTF-8 becomes U+FFFD
		if hidden(r) {
			b.WriteString(shown(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Name is a file's name, a path or a branch on one line.
func Name(name string) string {
	return breaks.Replace(Text(name))
}

var breaks = strings.NewReplacer("\t", shown('\t'), "\n", shown('\n'), "\r", shown('\r'))

// Short is Name for a dialog: a very long one loses its middle.
func Short(name string) string {
	r := []rune(Name(name))
	if len(r) <= 120 {
		return string(r)
	}
	return string(r[:50]) + "…" + string(r[len(r)-69:])
}

// Error is an error fit to show: it may quote a file's name.
func Error(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(Text(err.Error()))
}

// maxMarks is how many hidden characters are marked. A text with more is no
// text to read.
const maxMarks = 5000

// Marks show a text's hidden characters in an editor, whose text stays as it
// is; more says that there are others past those marked.
func Marks(text editor.Snapshot) (marks []editor.Replacement, more bool) {
	at := 0
	text.Chunks(0, text.Len(), func(part string) bool {
		for i, r := range part {
			if !hidden(r) {
				continue
			}
			if len(marks) == maxMarks {
				more = true
				return false
			}
			marks = append(marks, editor.Replacement{Start: at + i, End: at + i + utf8.RuneLen(r), Text: shown(r), Color: kit.Red})
		}
		at += len(part)
		return true
	})
	return marks, more
}

// Hides says that one of the changes of an edit brought hidden characters.
func Hides(now editor.Snapshot, changes []editor.Change) bool {
	return slices.ContainsFunc(changes, func(c editor.Change) bool {
		return strings.IndexFunc(now.Slice(c.NewStart, c.NewEnd), hidden) >= 0
	})
}
