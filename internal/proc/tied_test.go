package proc

import (
	"os/exec"
	"testing"
	"time"
)

// A child tied to this process is killed before it exits, and none starts
// after.
func TestEndTied(t *testing.T) {
	sleep := func() *exec.Cmd {
		if exe, err := exec.LookPath("sleep"); err == nil {
			return Command(exe, "60")
		}
		return Command("ping.exe", "-n", "60", "127.0.0.1")
	}
	defer func() { tied.ended = false }()
	c := sleep()
	if err := StartTied(c); err != nil {
		t.Fatal(err)
	}
	EndTied()
	done := make(chan error, 1)
	go func() { done <- WaitTied(c) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		c.Process.Kill()
		t.Fatal("it runs on")
	}
	if len(tied.cmds) != 0 {
		t.Error("it's still known")
	}
	if c := sleep(); StartTied(c) == nil {
		c.Process.Kill()
		t.Error("one started after")
	}
}
