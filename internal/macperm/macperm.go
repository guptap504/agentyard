// Package macperm says who macOS gives Screen Recording and Accessibility
// to for agentyard's agents, and whether that app has them.
//
// macOS asks those of the app responsible for a process, and a process
// inherits its starter's: whatever started agentyard's daemon (the app, or
// the terminal `agentyard up` ran in) is responsible for the daemon, the
// Rex server it starts and every agent in it. So the grants go to that
// app, not to Claude Code or Rex.
package macperm

import (
	"os"
	"path/filepath"
	"strings"
)

// EnvApp carries the responsible app from whatever starts the daemon to
// the daemon: the starter may exit before the daemon could find it.
const EnvApp = "AGENTYARD_MAC_APP"

// Status is what macOS says about the agents' permissions on this Mac.
type Status struct {
	// App is the bundle macOS judges the agents by ("" if unknown), and
	// Name its name.
	App  string `json:"app,omitempty"`
	Name string `json:"name,omitempty"`
	// AdHoc: the app isn't signed with a Developer ID, so macOS takes
	// each update for a new app and a grant stops working.
	AdHoc bool `json:"ad_hoc,omitempty"`
	// Checked: the answers below are macOS's (the check ran).
	Checked         bool   `json:"checked"`
	Accessibility   bool   `json:"accessibility"`
	ScreenRecording bool   `json:"screen_recording"`
	Error           string `json:"error,omitempty"`
}

// bundleOf is the .app bundle an executable is in, or "".
func bundleOf(exe string) string {
	i := strings.Index(exe, ".app/Contents/")
	if i < 0 {
		return ""
	}
	return exe[:i+len(".app")]
}

// nameOf is a bundle's name: its file name without .app.
func nameOf(app string) string { return strings.TrimSuffix(filepath.Base(app), ".app") }

// App is the app responsible for this process: EnvApp if a starter set
// it, else the first of this process and its parents that runs from an
// .app bundle. "" when there's none (started by launchd, or over ssh).
func App() string {
	if a := os.Getenv(EnvApp); a != "" {
		return a
	}
	return appOf(os.Getpid())
}
