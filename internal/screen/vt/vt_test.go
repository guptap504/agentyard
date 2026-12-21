package vt

import "testing"

func TestLinesTellFaintFromTyped(t *testing.T) {
	capt := "  \x1b[38;2;118;153;254m┃\x1b[38;2;128;128;128m  Ask anything\x1b[0m\n  ┃  \x1b[38;2;255;255;255m\x1b[48;2;32;32;32mhello\x1b[2C!\n\n"
	ls := Lines(capt, 0)
	if len(ls) != 4 {
		t.Fatalf("%d lines", len(ls))
	}
	if ls[0].Text != "  ┃  Ask anything" || ls[0].Typed != "  ┃" {
		t.Errorf("faint line: %+v", ls[0])
	}
	if ls[1].Text != "  ┃  hello  !" || ls[1].Typed != ls[1].Text {
		t.Errorf("typed line: %+v", ls[1])
	}
	if got := Lines(capt, 2); len(got) != 2 || got[0].Text != "" {
		t.Errorf("last rows: %+v", got)
	}
}
