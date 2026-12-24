package main

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/guptap504/agentyard/internal/rexattach"
)

// termThemeJSON and termThemeLightJSON are the terminal's colors, dark
// and light, the frontend's own (term/widget.ts draws with the one the
// app's theme picks, lib/theme.ts).
var (
	//go:embed frontend/src/term/theme.json
	termThemeJSON []byte
	//go:embed frontend/src/term/theme-light.json
	termThemeLightJSON []byte
)

// termTheme and termThemeLight are what the app gives Rex for each window
// it shows (the one its terminal draws with), so Rex answers programs'
// color queries (bat, delta, neovim, less) and the light or dark scheme
// from the colors the app draws, at once and on the program's machine.
var (
	termTheme      = mustTermTheme(termThemeJSON, "dark")
	termThemeLight = mustTermTheme(termThemeLightJSON, "light")
)

// ansi is theme.json's names for palette colors 0 to 15.
var ansi = []string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white",
	"brightBlack", "brightRed", "brightGreen", "brightYellow", "brightBlue", "brightMagenta", "brightCyan", "brightWhite"}

func mustTermTheme(b []byte, scheme string) *rexattach.Theme {
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		panic("frontend/src/term: the " + scheme + " theme: " + err.Error())
	}
	th := &rexattach.Theme{Background: m["background"], Foreground: m["foreground"], Cursor: m["cursor"], Scheme: scheme}
	for i, name := range ansi {
		if c := m[name]; c != "" {
			th.Palette = append(th.Palette, fmt.Sprintf("%d=%s", i, c))
		}
	}
	return th
}
