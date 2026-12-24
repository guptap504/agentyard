package main

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"testing"
)

// wailsFork is the Wails the app builds on: a release with one patch, on
// the agentyard-<release> branch of github.com/guptap504/wails (now
// agentyard-v3.2.0). Released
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

// TestWailsCLIIsTheLibrarysVersion: the wails3 that generates the bindings
// and the Windows resources, in CI, the release and make gui, is the
// version gui/go.mod requires, and the page's @wailsio/runtime is too, so
// none of them is left behind when Wails moves.
func TestWailsCLIIsTheLibrarysVersion(t *testing.T) {
	gomod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^\s*github\.com/wailsapp/wails/v3 (v\S+)`).FindSubmatch(gomod)
	if m == nil {
		t.Fatal("no wailsapp/wails/v3 require in go.mod")
	}
	want := string(m[1])
	pin := regexp.MustCompile(`wails/v3/cmd/wails3@(v[0-9][^\s)&]*|\$\(WAILS_VERSION\))`)
	for _, f := range []string{"../.github/workflows/ci.yml", "../.github/workflows/release.yml", "../Makefile"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		pins := pin.FindAllSubmatch(b, -1)
		if len(pins) == 0 {
			t.Errorf("%s installs no wails3", f)
		}
		for _, p := range pins {
			v := string(p[1])
			if v == "$(WAILS_VERSION)" {
				mv := regexp.MustCompile(`(?m)^WAILS_VERSION := (\S+)`).FindSubmatch(b)
				if mv == nil {
					t.Fatalf("%s: no WAILS_VERSION", f)
				}
				v = string(mv[1])
			}
			if v != want {
				t.Errorf("%s installs wails3@%s; go.mod has Wails %s", f, v, want)
			}
		}
	}
	pkg, err := os.ReadFile(filepath.Join("frontend", "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	if rt := regexp.MustCompile(`"@wailsio/runtime": "([^"]+)"`).FindSubmatch(pkg); rt == nil || "v"+string(rt[1]) != want {
		t.Errorf("frontend/package.json's @wailsio/runtime is %q; go.mod has Wails %s", rt, want)
	}
}
