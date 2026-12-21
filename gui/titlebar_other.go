//go:build !darwin

package main

import "github.com/wailsapp/wails/v3/pkg/application"

// windowControls: on Windows and Linux the window keeps the system's own
// title bar (main.go sets no frameless window), so its buttons are above
// the page, never over it.
func windowControls(application.Window) (controls, bool) {
	return controls{}, false
}
