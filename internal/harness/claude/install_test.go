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

// Where the installer can't be fetched, installing fails with curl's reason;
// else it runs with the version.
func TestInstallSaysWhyNot(t *testing.T) {
	in, err := Adapter{}.Install(harness.InstallInput{})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct{ curl, says string }{
		{"echo 'curl: (7) Failed to connect' >&2; exit 7", ""},
		{`echo 'echo "installs $1"'`, "installs 1.2.3\n"},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "curl"), []byte("#!/bin/sh\n"+x.curl+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		c := exec.Command("/bin/sh", "-c", in.Host.Script, "install-claude", "1.2.3")
		c.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
		var bad strings.Builder
		c.Stderr = &bad
		out, err := c.Output()
		if x.says == "" && (err == nil || !strings.Contains(bad.String(), "Failed to connect")) {
			t.Errorf("curl failed, and the installer said %q, %v", bad.String(), err)
		}
		if x.says != "" && (err != nil || string(out) != x.says) {
			t.Errorf("%q, %v %s", out, err, bad.String())
		}
	}
}
