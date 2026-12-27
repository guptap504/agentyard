//go:build unix

package claude

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

// Where the build can't be fetched, installing fails with curl's reason; one
// that isn't the publisher's isn't run.
func TestInstallSaysWhyNot(t *testing.T) {
	in, err := Adapter{}.Install(harness.InstallInput{})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct{ curl, says string }{
		{"echo 'curl: (7) Failed to connect' >&2; exit 7", "Failed to connect"},
		{`echo 'touch "$HOME/ran"' >"$3"`, "did NOT match"},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "curl"), []byte("#!/bin/sh\n"+x.curl+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		c := exec.Command("/bin/sh", "-c", in.Host.Script, "install-claude", Version)
		c.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "HOME=" + dir}
		var bad strings.Builder
		c.Stderr = &bad
		if err := c.Run(); err == nil || !strings.Contains(bad.String(), x.says) {
			t.Errorf("the installer said %q, %v", bad.String(), err)
		}
		if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
			t.Error("a build that isn't the publisher's ran")
		}
	}
}
