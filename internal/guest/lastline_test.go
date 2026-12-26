package guest

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// A long last line is cut between characters, not inside one: the cut
// falls in the middle of an é here (two bytes, from byte 199).
func TestLastLineCutsWholeCharacters(t *testing.T) {
	var b tailBuffer
	b.Write([]byte("first\n" + strings.Repeat("x", 199) + strings.Repeat("é", 50) + "\n"))
	got := b.lastLine()
	if !utf8.ValidString(got) {
		t.Fatalf("cut inside a character: %q", got)
	}
	if want := strings.Repeat("x", 199) + "…"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	// One that fits is as it was.
	b = tailBuffer{}
	b.Write([]byte(strings.Repeat("é", 100)))
	if got := b.lastLine(); got != strings.Repeat("é", 100) {
		t.Errorf("200 bytes were cut: %q", got)
	}
}
