//go:build !windows

package cli

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// errNoExec is never returned here: exec replaces the process.
var errNoExec = errors.New("no exec")

// execLaunch replaces this process with argv, in dir: the harness is
// then Rex's own child, as if started directly.
func execLaunch(dir string, argv []string) error {
	if dir != "" {
		if err := os.Chdir(dir); err != nil {
			return err
		}
	}
	path, err := exec.LookPath(argv[0]) // on the PATH it now has
	if err != nil {
		return err
	}
	return syscall.Exec(path, argv, os.Environ())
}

// rawShellLine: exec never gets here.
func rawShellLine(*exec.Cmd) {}
