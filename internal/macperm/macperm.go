// Package macperm checks, and asks macOS for, the two permissions macOS
// never asks for by itself: Screen Recording and Accessibility.
//
// macOS grants them to the app responsible for a process, not to the
// process: for a Mac shell or an agent without isolation that's the Rex
// server its session runs on ("Rex Server", inside Rex.app). So the check
// only means something run from a Rex session there; agentyard runs it so
// (agentyard macos-permissions, from the app's Machines page).
package macperm

// The permissions, as the command and the app name them.
const (
	Screen        = "screen-recording"
	Accessibility = "accessibility"
)

// State is what this process (so, its responsible app) is allowed.
type State struct {
	Supported     bool `json:"supported"` // macOS, built with cgo
	Screen        bool `json:"screen_recording"`
	Accessibility bool `json:"accessibility"`
}
