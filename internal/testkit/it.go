// RequireIT gates the tests that drive a real smolvm. They run only with
// AGENTYARD_IT=1, so `go test ./...` stays fast and hermetic.
//
// They share one agentyard home, so the default template (about a minute to
// build) is built once: $AGENTYARD_IT_HOME, else <TMPDIR>/agentyard-it. It's
// kept short, since agent socket paths must fit in 104 bytes. VMs they make
// are named smtest-*.

package testkit

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// RequireIT skips t unless AGENTYARD_IT=1 and smolvm is on PATH.
func RequireIT(t testing.TB) {
	t.Helper()
	if os.Getenv("AGENTYARD_IT") != "1" {
		t.Skip("real-VM test: set AGENTYARD_IT=1 to run it")
	}
	if _, err := exec.LookPath("smolvm"); err != nil {
		t.Skip("real-VM test: smolvm isn't on PATH")
	}
}

// ITHome is the shared agentyard home for integration tests.
func ITHome(t testing.TB) string {
	t.Helper()
	dir := os.Getenv("AGENTYARD_IT_HOME")
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "agentyard-it")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}
