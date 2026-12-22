// Package macperm says who macOS gives Screen Recording and Accessibility
// to for agentyard's agents, and whether that app has them.
//
// macOS asks those of the program responsible for a process. Every agent
// runs in a terminal of agentyard's Rex server, and Rex makes its server
// responsible for itself (it disclaims its starter) and for every program
// in its terminals: so the grants go to Rex Server, the helper inside
// Rex.app that the server runs from, whoever started the daemon, and not
// to Claude Code or the agentyard app. The daemon asks the server
// (server.apple.privacy_status) which program that is, and runs the check
// as a program of the server, so the answer is an agent's.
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
	// Rex: App is the Rex server's (the program hosting every agent's
	// terminal), as the server said; false: the app that started the
	// daemon, a guess from an older daemon or none.
	Rex bool `json:"rex,omitempty"`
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

// nameOf is a bundle's name: its file name without its extension (.app,
// or .rex for Rex's server).
func nameOf(app string) string {
	return strings.TrimSuffix(filepath.Base(app), filepath.Ext(app))
}

// ServerBundle is the innermost bundle an executable is in (Rex Server.rex
// for Rex's server, inside Rex.app): the one macOS's privacy lists name.
// "" if it isn't in one.
func ServerBundle(exe string) string {
	i := strings.LastIndex(exe, "/Contents/MacOS/")
	if i <= 0 {
		return ""
	}
	return exe[:i]
}

// CheckArgv asks macOS whether the program running it may record the
// screen and use Accessibility (it only asks: macOS never prompts for it).
// Its output is for ParseCheck.
func CheckArgv() []string { return []string{"osascript", "-l", "JavaScript", "-e", check} }

// check prints ax=<bool> sr=<bool>.
const check = `ObjC.import("ApplicationServices");
ObjC.bindFunction("CGPreflightScreenCaptureAccess", ["bool", []]);
"ax=" + $.AXIsProcessTrusted() + " sr=" + $.CGPreflightScreenCaptureAccess()`

// ParseCheck reads CheckArgv's output into st.
func ParseCheck(st *Status, out string) {
	r := strings.TrimSpace(out)
	if i := strings.LastIndex(r, "ax="); i >= 0 {
		r = r[i:]
	}
	st.Checked = strings.HasPrefix(r, "ax=")
	st.Accessibility = strings.Contains(r, "ax=true")
	st.ScreenRecording = strings.Contains(r, "sr=true")
}

// App is the app responsible for this process: EnvApp if a starter set
// it, else the first of this process and its parents that runs from an
// .app bundle. "" when there's none (started by launchd, or over ssh).
func App() string {
	if a := os.Getenv(EnvApp); a != "" {
		return a
	}
	return appOf(os.Getpid())
}
