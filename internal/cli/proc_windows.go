package cli

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/guptap504/agentyard/internal/proc"
)

// notifyResize: Windows has no resize signal; the size is read once.
func notifyResize(chan<- os.Signal) {}

// startDetached starts cmd with a console of its own that has no window
// (CREATE_NO_WINDOW), in its own process group, so it outlives this
// process and its terminal. Not DETACHED_PROCESS, which leaves it with no
// console at all: then every console program it starts (rex, smolvm, git,
// PowerShell) would get a new console window on the desktop. With a
// hidden console of its own, its children share that one and show
// nothing, whoever started them (internal/proc). It also leaves this
// process's job: an ssh session's job ends every process in it when the
// session closes, as Win32-OpenSSH's does. A job that forbids leaving
// refuses that, and then a copy of cmd starts in it. It returns the
// command it started.
func startDetached(cmd *exec.Cmd) (*exec.Cmd, error) {
	flags := uint32(windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags | windows.CREATE_BREAKAWAY_FROM_JOB}
	err := cmd.Start()
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return cmd, err
	}
	in := proc.Command(cmd.Path, cmd.Args[1:]...)
	in.Env, in.Dir, in.Stdin, in.Stdout, in.Stderr = cmd.Env, cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr
	in.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
	return in, in.Start()
}

// terminate stops pid. Windows has no SIGTERM: the process ends at once.
func terminate(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
