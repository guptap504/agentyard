package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// startTree starts sh running script as a session leader (as a
// sandbox's exec starts a harness), and returns it once its children are
// up.
func startTree(t *testing.T, script string, children int) *exec.Cmd {
	t.Helper()
	c := exec.Command("sh", "-c", script)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, pid := range tree(c.Process.Pid) {
			syscall.Kill(pid, syscall.SIGKILL)
		}
		c.Process.Kill()
		c.Wait()
	})
	deadline := time.Now().Add(5 * time.Second)
	for len(tree(c.Process.Pid)) < children+1 {
		if time.Now().After(deadline) {
			t.Fatalf("the tree never came up: %v", tree(c.Process.Pid))
		}
		time.Sleep(20 * time.Millisecond)
	}
	return c
}

func writePid(t *testing.T, file string, pid int) {
	t.Helper()
	st, ok := procStat(pid)
	if !ok {
		t.Fatalf("no stat for %d", pid)
	}
	os.WriteFile(file, []byte(fmt.Sprintf("%d %d\n", pid, st.start)), 0o600)
}

func alive(pid int) bool { return !zombie(pid) }

// The harness the last launch recorded is ended with everything under it
// (a child that ignores SIGTERM too, by SIGKILL), and this launch is
// recorded in its place.
func TestReplaceEndsThePreviousTree(t *testing.T) {
	old := replaceGrace
	replaceGrace = 500 * time.Millisecond
	t.Cleanup(func() { replaceGrace = old })
	c := startTree(t, `sleep 300 & (trap "" TERM HUP; sleep 301) & wait`, 2)
	pids := tree(c.Process.Pid)
	file := filepath.Join(t.TempDir(), "harness.pid")
	writePid(t, file, c.Process.Pid)
	if err := replacePrevious(file); err != nil {
		t.Fatal(err)
	}
	for _, pid := range pids {
		if alive(pid) {
			t.Errorf("%d still runs", pid)
		}
	}
	b, _ := os.ReadFile(file)
	if f := strings.Fields(string(b)); len(f) != 2 || f[0] != strconv.Itoa(os.Getpid()) {
		t.Errorf("pidfile %q", b)
	}
}

// A harness that exited leaving a child behind (reparented away from it):
// its session still names it, so the child is ended too.
func TestReplaceEndsAnOrphanedChild(t *testing.T) {
	c := startTree(t, `sleep 302 & sleep 0.5; exit 0`, 2)
	root := c.Process.Pid
	var orphan int
	for _, pid := range tree(root) {
		if b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline"); pid != root && strings.HasPrefix(string(b), "sleep\x00302") {
			orphan = pid
		}
	}
	if orphan == 0 {
		t.Fatal("no child")
	}
	file := filepath.Join(t.TempDir(), "harness.pid")
	writePid(t, file, root)
	c.Wait() // root gone (and reaped): only the session says whose the child is
	if !alive(orphan) {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(orphan) + "/stat")
		t.Fatalf("the child went with its parent: %q %v", b, err)
	}
	if err := replacePrevious(file); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for alive(orphan) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if alive(orphan) {
		t.Error("the orphaned child still runs")
	}
}

// A pid reused by another process (its start time differs), or this
// process itself, is never signalled.
func TestReplaceSparesOthers(t *testing.T) {
	c := startTree(t, `sleep 303`, 0)
	file := filepath.Join(t.TempDir(), "harness.pid")
	st, _ := procStat(c.Process.Pid)
	os.WriteFile(file, []byte(fmt.Sprintf("%d %d\n", c.Process.Pid, st.start+1)), 0o600)
	if err := replacePrevious(file); err != nil {
		t.Fatal(err)
	}
	if !alive(c.Process.Pid) {
		t.Error("a process that isn't the recorded one was ended")
	}
	writePid(t, file, os.Getpid())
	if err := replacePrevious(file); err != nil { // this test is still here to see it
		t.Fatal(err)
	}
}
