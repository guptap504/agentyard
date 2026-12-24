//go:build e2e

package main

import (
	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/plugins/automation" // never in a release: it lets another process drive the app
)

// The end-to-end tests' build (go build -tags e2e) is driven over
// $MYGO_AUTOMATION, and stays out of the user's way: no Dock icon, no focus.
func init() {
	quiet = true
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
}
