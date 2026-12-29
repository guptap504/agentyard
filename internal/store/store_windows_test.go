package store

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestInstalled(t *testing.T) {
	if in, err := installed("dev.agentyard.nosuch_0123456789abc"); in || err != nil {
		t.Error(in, err)
	}
	if _, ok := Current(); ok {
		t.Error("a test has a package")
	}
}

// A program that runs is moved aside, runs on, and is deleted later.
func TestCopiedWhileItRuns(t *testing.T) {
	ping, err := exec.LookPath("ping.exe")
	if err != nil {
		t.Skip(err)
	}
	from := pkg(t, "one")
	b, err := os.ReadFile(ping)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(from, command), b, 0o755)
	dir := Dir(t.TempDir())
	exe, err := copied(one, from, dir)
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(exe, "-n", "60", "127.0.0.1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	defer func() { c.Process.Kill(); <-done }()
	if _, err := copied(two, pkg(t, "two"), dir); err != nil {
		t.Fatal(err)
	}
	holds(t, dir, "two")
	select {
	case <-done:
		t.Error("it ended")
	default:
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".agentyard.exe.old-*")); len(left) != 1 {
		t.Errorf("aside: %v", left)
	}
	c.Process.Kill()
	<-done
	if _, err := copied(one, pkg(t, "three"), dir); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".agentyard.exe.old-*")); len(left) != 0 {
		t.Errorf("still aside: %v", left)
	}
}
