//go:build e2e

package main

import (
	"os"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"
	_ "github.com/egoist/mygo/plugins/automation" // never in a release: it lets another process drive the app
	"github.com/guptap504/agentyard/desktop/native"
)

// The end-to-end tests' build (go build -tags e2e) is driven over
// $MYGO_AUTOMATION, and stays out of the user's way: no Dock icon, no focus.
// On a virtual display AGENTYARD_E2E_FOCUS=1 has it behave as the app does,
// with the launcher's shortcut.
func init() {
	if os.Getenv("AGENTYARD_E2E_FOCUS") != "" {
		return
	}
	quiet, native.Quiet = true, true
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	if os.Getenv("AGENTYARD_E2E_DESKTOP") == "fake" {
		// Windows, menus, dialogs, links, the clipboard and notifications of
		// MyGo's fake desktop: nothing of the app reaches the user's. For
		// tests that click everything. A dialog is cancelled.
		apptest.Install()
	}
}
