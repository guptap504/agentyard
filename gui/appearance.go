package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// The app's theme is the frontend's (lib/theme.ts keeps the choice in
// localStorage and applies it before the page's first paint). The window
// has colors of its own too: its background, which shows before the page
// paints and where a resize uncovers it, and on macOS its appearance. The
// frontend gives the app its theme (SetTheme), which keeps a copy, so the
// window opens in it next time.

// themeFile is the copy of the frontend's choice.
func themeFile() string {
	d, err := os.UserCacheDir()
	if err != nil {
		d = os.TempDir()
	}
	return filepath.Join(d, "agentyard", "theme")
}

func validTheme(choice string) bool {
	return choice == "system" || choice == "light" || choice == "dark"
}

// savedTheme is the theme last chosen: "system", "light" or "dark".
func savedTheme() string {
	b, _ := os.ReadFile(themeFile())
	if c := strings.TrimSpace(string(b)); validTheme(c) {
		return c
	}
	return "system"
}

// windowBackground is the window's color in the light or dark theme: the
// terminal's background in the dark one (where the terminal fills most of
// the window), white in the light one.
func windowBackground(dark bool) application.RGBA {
	if dark {
		return application.NewRGB(11, 11, 14)
	}
	return application.NewRGB(255, 255, 255)
}

// themeIsDark resolves a choice: "system" is the system's.
func themeIsDark(choice string, systemDark bool) bool {
	return choice == "dark" || (choice != "light" && systemDark)
}

// macAppearance is the window's appearance on macOS for a choice: the
// system's (unset) for "system".
func macAppearance(choice string) application.MacAppearanceType {
	switch choice {
	case "light":
		return application.NSAppearanceNameAqua
	case "dark":
		return application.NSAppearanceNameDarkAqua
	}
	return application.DefaultAppearance
}

// SetTheme is the app's theme, from the frontend, when the page loads and
// whenever it changes: the choice ("system", "light" or "dark") and
// whether that's dark now. The window takes its colors, and the choice is
// kept for the next start.
func (s *Service) SetTheme(ctx context.Context, choice string, dark bool) {
	if !validTheme(choice) {
		return
	}
	if savedTheme() != choice {
		f := themeFile()
		if os.MkdirAll(filepath.Dir(f), 0o700) == nil {
			_ = os.WriteFile(f, []byte(choice+"\n"), 0o600)
		}
	}
	w, _ := ctx.Value(application.WindowKey).(application.Window)
	if w == nil {
		return
	}
	w.SetBackgroundColour(windowBackground(dark))
	setAppearance(w, macAppearance(choice))
}
