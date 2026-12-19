package cli

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// notifyResize: Windows has no resize signal; the size is read once.
func notifyResize(chan<- os.Signal) {}

// detach starts cmd without a console, in its own process group, so it
// outlives this process and its terminal.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS}
}

// terminate stops pid. Windows has no SIGTERM: the process ends at once.
func terminate(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
