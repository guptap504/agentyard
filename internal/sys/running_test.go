package sys

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRunning(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "smolvm-1.2.3")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	is := func(want bool) {
		t.Helper()
		if got, err := Running(t.Context(), dir); err != nil || got != want {
			t.Errorf("running: %v, %v", got, err)
		}
	}
	is(false)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "it")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if err := os.WriteFile(bin, b, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-test.run=^TestRunningChild$")
	cmd.Env = append(os.Environ(), "AGENTYARD_TEST_CHILD=1")
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_, _ = out.Read(make([]byte, 1))
	is(true)
	in.Close()
	_ = cmd.Wait()
	is(false)
	if _, err := os.Stat(bin); err != nil {
		t.Error("looking moved the folder:", err)
	}
	dir = filepath.Join(dir, "gone")
	is(false)
}

func TestRunningChild(t *testing.T) {
	if os.Getenv("AGENTYARD_TEST_CHILD") == "" {
		t.Skip("for TestRunning")
	}
	os.Stdout.WriteString("x")
	_, _ = os.Stdin.Read(make([]byte, 1))
}
