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

// detach starts cmd in its own session, so it outlives this process and
// its terminal.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// terminate asks pid to stop (SIGTERM: a daemon shuts down cleanly).
func terminate(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }
