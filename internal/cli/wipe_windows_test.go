package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The folder of a space goes although a program in it still runs, which is
// ended; one in a folder beside it with a longer name isn't touched.
func TestWipeEndsWhatRunsInIt(t *testing.T) {
	if os.Getenv("AGENTYARD_TEST_STAY") != "" {
		time.Sleep(time.Minute)
		return
	}
	user := t.TempDir()
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	runs := map[string]*exec.Cmd{}
	for _, dir := range []string{".agentyard-abc123", ".agentyard-abc123x"} {
		exe := filepath.Join(user, dir, "bin", "agentyard.exe")
		if err := os.MkdirAll(filepath.Dir(exe), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, self, 0o700); err != nil {
			t.Fatal(err)
		}
		c := exec.Command(exe, "-test.run=^"+t.Name()+"$")
		c.Env = append(os.Environ(), "AGENTYARD_TEST_STAY=1")
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
		runs[dir] = c
	}
	f := strings.Fields(winRemote{user: user, arch: "amd64", dir: ".agentyard-abc123"}.wipe())
	if out, err := exec.Command(f[0], f[1:]...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(user, ".agentyard-abc123")); !os.IsNotExist(err) {
		t.Errorf("it's still there: %v", err)
	}
	ended := make(chan error, 1)
	go func() { ended <- runs[".agentyard-abc123x"].Wait() }()
	select {
	case err := <-ended:
		t.Errorf("the other's program was ended too: %v", err)
	case <-time.After(time.Second):
	}
}
