package update

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestIsRelease(t *testing.T) {
	for v, want := range map[string]bool{
		"0.9.0": true, "v0.9.0": true, "0.10.3": true, "1.0.0-rc.1": true, " 0.9.0\n": true,
		"20261219-dev": false, // a development build
		"junk":         false, "": false, "0.9": false, "0.9.0.1": false, "0.-1.0": false, "0..0": false, "vv0.9.0": false,
	} {
		if got := IsRelease(v); got != want {
			t.Errorf("IsRelease(%q) = %v, want %v", v, got, want)
		}
	}
}

// install makes a fake installed app of version v: on macOS a bundle,
// elsewhere a folder, with release.json and its executable. It returns
// the root and the executable's path.
func install(t *testing.T, parent, v string) (root, exe string) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		root = filepath.Join(parent, "agentyard.app")
		exe = filepath.Join(root, "Contents", "MacOS", "agentyard-gui")
	} else {
		root = filepath.Join(parent, "agentyard")
		exe = filepath.Join(root, "agentyard-gui")
	}
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteRelease(root, Release{Version: v, Platform: runtime.GOOS + "-" + runtime.GOARCH}); err != nil {
		t.Fatal(err)
	}
	return root, exe
}

func TestRoot(t *testing.T) {
	root, exe := install(t, t.TempDir(), "0.1.0")
	root, _ = filepath.EvalSymlinks(root) // macOS: /var is /private/var
	got, r, err := Root(exe)
	if err != nil || got != root || r.Version != "0.1.0" || r.Platform != runtime.GOOS+"-"+runtime.GOARCH {
		t.Fatalf("Root = %s, %+v, %v", got, r, err)
	}
}

func TestRootNeedsARelease(t *testing.T) {
	root, exe := install(t, t.TempDir(), "0.1.0")
	os.Remove(releaseFile(root))
	if _, _, err := Root(exe); !errors.Is(err, ErrNotRelease) {
		t.Fatalf("Root of a build with no release.json: %v", err)
	}
	// One whose file names no release version isn't a release either.
	if err := WriteRelease(root, Release{Version: "20261219-dev"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Root(exe); !errors.Is(err, ErrNotRelease) {
		t.Fatalf("Root of a development build: %v", err)
	}
}
