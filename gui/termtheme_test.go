package main

import "testing"

// Rex gets the colors the terminal draws: all of them, as #RRGGBB.
func TestTermTheme(t *testing.T) {
	th := termTheme
	if th.Background != "#0b0b0e" || th.Foreground == "" || th.Cursor == "" || th.Scheme != "dark" {
		t.Errorf("theme %+v", th)
	}
	if len(th.Palette) != 16 || th.Palette[1] != "1=#f2777a" || th.Palette[15] != "15=#ffffff" {
		t.Errorf("palette %q", th.Palette)
	}
	lt := termThemeLight
	if lt.Background != "#ffffff" || lt.Foreground == "" || lt.Cursor == "" || lt.Scheme != "light" {
		t.Errorf("light theme %+v", lt)
	}
	if len(lt.Palette) != 16 {
		t.Errorf("light palette %q", lt.Palette)
	}
}
