package smolvmcheck

import (
	"errors"
	"os/exec"
)

// OnTerminal isn't done on Windows: an agent's window is a console there.
func OnTerminal(*exec.Cmd) ([]byte, error) { return nil, errors.ErrUnsupported }
