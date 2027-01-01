package screen

import (
	"maps"
	"slices"
	"testing"
)

func TestSplitCursor(t *testing.T) {
	rest, row, col := SplitCursor("a\nb\x1b[38;3H\n")
	if rest != "a\nb" || row != 38 || col != 3 {
		t.Errorf("SplitCursor = %q %d %d", rest, row, col)
	}
	if rest, row, _ := SplitCursor("no cursor"); rest != "no cursor" || row != 0 {
		t.Errorf("no cursor: %q %d", rest, row)
	}
}

func TestText(t *testing.T) {
	capt := "scrollback\n\x1b]0;title\x07\x1b[1;31merror:\x1b[0m\x1b[2Cno such file\r\n  \x1b[2mhint\x1b[0m   \n\n \n"
	if got, want := Text(capt, 0), []string{"scrollback", "error:  no such file", "  hint"}; !slices.Equal(got, want) {
		t.Errorf("Text = %q, want %q", got, want)
	}
	if got, want := Text(capt, 5), []string{"error:  no such file", "  hint"}; !slices.Equal(got, want) {
		t.Errorf("Text(5) = %q, want %q", got, want)
	}
}

// A choice that's marked by its background alone is put in brackets, and no
// block of text that has one is.
func TestMarks(t *testing.T) {
	const edge, panel, mark, end = "\x1b[48;2;8;8;8m", "\x1b[38;2;1;1;1m\x1b[48;2;32;32;32m", "\x1b[0m\x1b[48;2;35;52;75m", "\x1b[0m"
	capt := "old " + panel + " x" + mark + " Old " + panel + " y\n" +
		edge + "  " + panel + "  you said this  " + edge + "  \r\n" +
		edge + "  " + panel + "  and this       " + edge + "  \r\n" +
		edge + "  " + end + "\r\n" +
		edge + "  ┃" + panel + "  " + mark + " Allow once " + panel + "  Always allow   Reject  " + edge + "  " + end + "\r\n" +
		"\x1b[7m Yes \x1b[27m  No\n\n" +
		"  \x1b[7mNo\x1b[0m.\n" +
		"a \x1b[38;5;48mgreen\x1b[0m word, a \x1b[7m \x1b[0m cursor\n"
	got := Marks(capt, 8)
	want := map[string]string{
		"  ┃   Allow once   Always allow   Reject": "  ┃  [Allow once]  Always allow   Reject",
		" Yes   No": "[Yes]  No",
		"  No.":     "  [No].",
	}
	if !maps.Equal(got, want) {
		t.Errorf("%q", got)
	}
	for plain := range got {
		if !slices.Contains(Text(capt, 0), plain) {
			t.Errorf("Text has no %q", plain)
		}
	}
	Marks("\x1b[48m\x1b[48;2m\x1b[48;5mx\x1b[m\x1b[;;m", 3)
}
