//go:build !darwin

package main

import "github.com/wailsapp/wails/v3/pkg/application"

// setAppearance: on Windows and Linux the window's title bar is the
// system's, in the system's theme.
func setAppearance(application.Window, application.MacAppearanceType) {}
