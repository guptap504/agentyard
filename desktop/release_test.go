package main

import (
	"encoding/json"
	"os"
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

// Without this key macOS may scale the whole display to fit below the
// camera while the app is in full screen, which leaves a margin around
// everything; with it, only the strip beside the camera stays black.
func TestFullScreenKeepsTheDisplay(t *testing.T) {
	b, err := os.ReadFile("mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		MacOS struct {
			InfoPlist map[string]any `json:"infoPlist"`
		} `json:"macos"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	if v, ok := c.MacOS.InfoPlist["NSPrefersDisplaySafeAreaCompatibilityMode"].(bool); !ok || v {
		t.Error("NSPrefersDisplaySafeAreaCompatibilityMode isn't false")
	}
}
