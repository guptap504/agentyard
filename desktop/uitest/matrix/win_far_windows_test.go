package matrix

import (
	"os/exec"
	"syscall"
)

// asSshd has cmd run command as Windows' sshd does: by cmd.exe, unquoted.
func asSshd(cmd *exec.Cmd, command string) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /c "` + command + `"`, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}
