package screen

import (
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
