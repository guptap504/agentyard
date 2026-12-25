package plaintext

import (
	"strings"
	"testing"
)

func TestRoom(t *testing.T) {
	n := strings.Repeat
	for _, c := range []struct{ text, visible, calm string }{
		{"a  b\n\n  c \n", "a  b\n\n  c\n", "a  b\n\n  c \n"},
		{"a" + n(" ", 100) + "b", "a ‹100 spaces› b", "a" + n(" ", 100) + "b"},
		{"a\n" + n(" ", 100) + "b", "a\n" + n(" ", 100) + "b", "a\n" + n(" ", 100) + "b"},
		{"a\n" + n(" ", 4000) + "- b", "a\n ‹4000 spaces› - b", "a\n ‹4000 spaces› - b"},
		{"a" + n("\t", 4000) + "b", "a ‹4000 spaces› b", "a ‹4000 spaces› b"},
		{"a" + n(" ", 4000) + "\nb", "a\nb", "a ‹4000 spaces› \nb"},
		{"a" + n("\n", 9) + "b", "a\n‹8 empty lines›\nb", "a" + n("\n", 9) + "b"},
	} {
		if got := Visible(c.text); got != c.visible {
			t.Errorf("Visible(%.20q) = %.80q, want %.80q", c.text, got, c.visible)
		}
		if got := Calm(c.text); got != c.calm {
			t.Errorf("Calm(%.20q) = %.80q, want %.80q", c.text, got, c.calm)
		}
	}
}
