package main

import (
	"runtime/debug"
	"testing"
)

// wailsFork is the Wails the app builds on: v3.1.0 with one patch, on the
// agentyard-every-frame branch of github.com/guptap504/wails. Released
// Wails registers its WebView2 resource filter with the deprecated
// AddWebResourceRequestedFilter, which Microsoft documents as raising
// WebResourceRequested only for the main frame and its same-origin iframes,
// so on Windows the canvas's sandboxed (opaque-origin) frame never got its
// page or scripts. The patch registers it with
// AddWebResourceRequestedFilterWithRequestSourceKinds when the runtime has
// it. Drop the replace in go.mod for a Wails release that does the same.
const wailsFork = "github.com/guptap504/wails/v3"

func TestWailsIsThePatchedFork(t *testing.T) {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		t.Skip("no build info")
	}
	for _, m := range bi.Deps {
		if m.Path != "github.com/wailsapp/wails/v3" {
			continue
		}
		if m.Replace == nil || m.Replace.Path != wailsFork {
			t.Fatalf("Wails is %s %s, not %s: the canvas won't load on Windows (see wails_test.go)", m.Path, m.Version, wailsFork)
		}
		return
	}
	t.Fatal("Wails isn't in the build")
}
