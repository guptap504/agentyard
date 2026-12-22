//go:build unix

package rex

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// processAlive reports whether pid runs (EPERM: it does, as someone else).
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// processOurs reports whether pid is a rex server of stateDir: its command
// line says so (ps), so a reused pid is never stopped.
func processOurs(pid int, stateDir string) bool {
	out, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	cmd := strings.TrimSpace(string(out))
	return strings.Contains(cmd, "server run") && strings.Contains(cmd, "--state-dir "+stateDir)
}

// processKill stops pid: SIGTERM (Rex saves its sessions), then SIGKILL
// if it's still there after 5 s.
func processKill(pid int) error {
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return err
	}
	for range 50 {
		time.Sleep(100 * time.Millisecond)
		if !processAlive(pid) {
			return nil
		}
	}
	return syscall.Kill(pid, syscall.SIGKILL)
}
