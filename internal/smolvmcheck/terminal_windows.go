package smolvmcheck

import (
	"errors"
	"os/exec"
)

// onTerminal isn't done on Windows: an agent's window is a console there.
func onTerminal(*exec.Cmd) ([]byte, error) { return nil, errors.ErrUnsupported }
