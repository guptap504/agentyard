package rexhome

import (
	"os/exec"
	"testing"
	"time"
)

// Ended and never waited for, as under a container's sleep infinity.
func TestAZombieIsNotAlive(t *testing.T) {
	c := exec.Command("sleep", "60")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	if !Alive(c.Process.Pid) {
		t.Error("a running process isn't alive")
	}
	c.Process.Kill()
	for end := time.Now().Add(5 * time.Second); Alive(c.Process.Pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("ended, and still alive")
		}
	}
	c.Wait()
}
