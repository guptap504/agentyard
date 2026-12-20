//go:build unix

package cli

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// notifyResize sends on ch when the terminal is resized.
func notifyResize(ch chan<- os.Signal) { signal.Notify(ch, syscall.SIGWINCH) }

// startDetached starts cmd in its own session, so it outlives this
// process and its terminal; it returns the command it started (cmd).
func startDetached(cmd *exec.Cmd) (*exec.Cmd, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd, cmd.Start()
}

// terminate asks pid to stop (SIGTERM: a daemon shuts down cleanly).
func terminate(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }
