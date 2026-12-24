//go:build e2e

package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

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
		// tests that click everything. A dialog is cancelled, unless
		// $AGENTYARD_E2E_ANSWER says otherwise.
		apptest.Install()
		if file := os.Getenv("AGENTYARD_E2E_ANSWER"); file != "" {
			go answers(file)
		}
	}
}

// answers has the next message dialogs press the buttons whose numbers (from
// 0) a test writes to file, which goes once it's read; <file>.log has what
// was asked.
func answers(file string) {
	for told := 0; ; time.Sleep(50 * time.Millisecond) {
		if b, err := os.ReadFile(file); err == nil && os.Remove(file) == nil {
			for f := range strings.FieldsSeq(string(b)) {
				if n, err := strconv.Atoi(f); err == nil {
					apptest.AnswerMessage(mygo.MessageResult{Button: n})
				}
			}
		}
		all := apptest.Dialogs()
		if told == len(all) {
			continue
		}
		if f, err := os.OpenFile(file+".log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			for _, d := range all[told:] {
				if m := d.Message; m != nil {
					fmt.Fprintf(f, "%q %q %q answered=%v\n", m.Message, m.Detail, m.Buttons, d.Answered)
				}
			}
			f.Close()
		}
		told = len(all)
	}
}
