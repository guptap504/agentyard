package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestGuestBeside(t *testing.T) {
	d := t.TempDir()
	sub := "linux-" + runtime.GOARCH // VMs run the host's architecture
	// a build: bin/agentyard and bin/linux-<arch>/agentyard; on Linux,
	// with none beside it, the CLI is its own guest
	want := filepath.Join(d, "bin", sub, "agentyard")
	if runtime.GOOS == "linux" {
		want = filepath.Join(d, "bin", "agentyard")
	}
	if got := guestBeside(filepath.Join(d, "bin", "agentyard")); got != want {
		t.Errorf("build: %s, want %s", got, want)
	}
	// the app bundle: Contents/MacOS/agentyard, the guest in Contents/Resources
	exe := filepath.Join(d, "agentyard.app", "Contents", "MacOS", "agentyard")
	if got, want := guestBeside(exe), filepath.Join(d, "agentyard.app", "Contents", "Resources", sub, "agentyard"); got != want {
		t.Errorf("bundle: %s, want %s", got, want)
	}
	// one beside it still wins
	p := filepath.Join(filepath.Dir(exe), sub, "agentyard")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("x"), 0o755)
	if got := guestBeside(exe); got != p {
		t.Errorf("bundle with one beside: %s, want %s", got, p)
	}
}
