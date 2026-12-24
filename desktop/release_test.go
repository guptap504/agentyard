package main

import (
	"os/exec"
	"strings"
	"testing"
)

// Nothing in the app that users get lets another program drive it.
func TestNoAutomation(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Skip(err) // no Go here
	}
	deps := strings.Fields(string(out))
	for _, d := range deps {
		for _, bad := range []string{"mygo/plugins/automation", "mygo/apptest", "desktop/uitest", "desktop/core/coretest"} {
			if strings.HasSuffix(d, bad) {
				t.Errorf("the app has %s in it: that's for -tags e2e", d)
			}
		}
	}
	if len(deps) < 100 {
		t.Errorf("only %d packages listed", len(deps))
	}
}
