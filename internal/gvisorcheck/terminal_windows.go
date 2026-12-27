package gvisorcheck

import (
	"errors"
	"os/exec"
)

// gVisor runs only on Linux.
func onTerminal(*exec.Cmd, uint16, uint16, []string, [][2]string) error { return errors.ErrUnsupported }
