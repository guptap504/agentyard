package testkit

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/sys"
)

// StartRex starts a Rex server of the test's own, in a ShortDir, and
// returns its address once it answers. The server is stopped (SIGTERM)
// and its folder removed after the test. It needs rex on the PATH: the
// tests that use it are the ones that drive real programs.
func StartRex(t testing.TB) string {
	t.Helper()
	dir := ShortDir(t)
	addr := "unix://" + filepath.Join(dir, "rx.sock")
	_ = os.WriteFile(filepath.Join(dir, "init.lua"), []byte("-- test\n"), 0o600)
	srv := sys.Command("rex", "server", "run", "--listen", addr, "--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "init.lua"))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Process.Signal(syscall.SIGTERM); srv.Wait() })
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		out, _ := sys.Command("rex", "-S", addr, "--autostart=false", "api", "call", "server.status").CombinedOutput()
		if strings.Contains(string(out), "instance_id") {
			return addr
		}
		if time.Now().After(end) {
			t.Fatalf("rex server didn't start: %s", out)
		}
	}
}
