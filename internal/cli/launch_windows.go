package cli

import (
	"errors"
	"os/exec"
	"slices"
	"syscall"
)

// errNoExec: Windows can't replace a process, so runLaunch runs argv as a
// child instead.
var errNoExec = errors.New("no exec on Windows")

func execLaunch(string, []string) error { return errNoExec }

// rawShellLine has cmd.exe /d /s /c LINE get LINE as it's written: cmd.exe
// takes what's between the first quote and the last, and knows no \" in it,
// which is how a program's arguments are quoted otherwise.
func rawShellLine(cmd *exec.Cmd) {
	if a := cmd.Args; len(a) == 5 && slices.Equal(a[:4], []string{"cmd.exe", "/d", "/s", "/c"}) {
		if cmd.SysProcAttr == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{}
		}
		cmd.SysProcAttr.CmdLine = `cmd.exe /d /s /c "` + a[4] + `"`
	}
}
