package main

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/guptap504/agentyard/internal/rexattach"
)

// termThemeJSON is the terminal's colors, the frontend's own (term/widget.ts
// draws with them).
//
//go:embed frontend/src/term/theme.json
var termThemeJSON []byte

// termTheme is what the app gives Rex for each window it shows, so Rex
// answers programs' color queries (bat, delta, neovim, less) from the
// colors the app draws, at once and on the program's machine.
var termTheme = mustTermTheme(termThemeJSON)

// ansi is the xterm.js theme's names for palette colors 0 to 15.
var ansi = []string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white",
	"brightBlack", "brightRed", "brightGreen", "brightYellow", "brightBlue", "brightMagenta", "brightCyan", "brightWhite"}

func mustTermTheme(b []byte) *rexattach.Theme {
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		panic("frontend/src/term/theme.json: " + err.Error())
	}
	th := &rexattach.Theme{Background: m["background"], Foreground: m["foreground"], Cursor: m["cursor"], Scheme: "dark"}
	for i, name := range ansi {
		if c := m[name]; c != "" {
			th.Palette = append(th.Palette, fmt.Sprintf("%d=%s", i, c))
		}
	}
	return th
}
