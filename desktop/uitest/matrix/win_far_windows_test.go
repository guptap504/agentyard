package matrix

import (
	"os/exec"
	"syscall"
)

// asSshd has cmd run command as Windows' sshd does: by cmd.exe, unquoted.
func asSshd(cmd *exec.Cmd, command string) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /c "` + command + `"`, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

// quietly has cmd start with no window of its own, and give way to what the
// machine's user does.
func quietly(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= 0x08000000 | 0x4000 // CREATE_NO_WINDOW, BELOW_NORMAL_PRIORITY_CLASS
}
