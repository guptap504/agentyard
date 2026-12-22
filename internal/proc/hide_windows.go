package proc

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// hasConsole reports whether this process is attached to a console, with
// a window or without one (a test swaps it).
var hasConsole = func() bool {
	_, err := windows.GetConsoleCP()
	return err == nil
}

func hide(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags = creationFlags(hasConsole(), cmd.SysProcAttr.CreationFlags)
}
