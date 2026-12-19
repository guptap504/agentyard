package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGuestBeside(t *testing.T) {
	d := t.TempDir()
	// a build: bin/agentyard and bin/linux-arm64/agentyard
	if got, want := guestBeside(filepath.Join(d, "bin", "agentyard")), filepath.Join(d, "bin", "linux-arm64", "agentyard"); got != want {
		t.Errorf("build: %s, want %s", got, want)
	}
	// the app bundle: Contents/MacOS/agentyard, the guest in Contents/Resources
	exe := filepath.Join(d, "agentyard.app", "Contents", "MacOS", "agentyard")
	if got, want := guestBeside(exe), filepath.Join(d, "agentyard.app", "Contents", "Resources", "linux-arm64", "agentyard"); got != want {
		t.Errorf("bundle: %s, want %s", got, want)
	}
	// one beside it still wins
	p := filepath.Join(filepath.Dir(exe), "linux-arm64", "agentyard")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("x"), 0o755)
	if got := guestBeside(exe); got != p {
		t.Errorf("bundle with one beside: %s, want %s", got, p)
	}
}
