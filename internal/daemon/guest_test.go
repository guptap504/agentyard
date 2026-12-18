package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGuestBeside(t *testing.T) {
	d := t.TempDir()
	// a build: bin/smolmesh and bin/linux-arm64/smolmesh
	if got, want := guestBeside(filepath.Join(d, "bin", "smolmesh")), filepath.Join(d, "bin", "linux-arm64", "smolmesh"); got != want {
		t.Errorf("build: %s, want %s", got, want)
	}
	// the app bundle: Contents/MacOS/smolmesh, the guest in Contents/Resources
	exe := filepath.Join(d, "smolmesh.app", "Contents", "MacOS", "smolmesh")
	if got, want := guestBeside(exe), filepath.Join(d, "smolmesh.app", "Contents", "Resources", "linux-arm64", "smolmesh"); got != want {
		t.Errorf("bundle: %s, want %s", got, want)
	}
	// one beside it still wins
	p := filepath.Join(filepath.Dir(exe), "linux-arm64", "smolmesh")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("x"), 0o755)
	if got := guestBeside(exe); got != p {
		t.Errorf("bundle with one beside: %s, want %s", got, p)
	}
}
