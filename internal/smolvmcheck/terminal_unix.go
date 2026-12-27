//go:build !windows

package smolvmcheck

import (
	"io"
	"os/exec"

	"github.com/creack/pty"
)

// OnTerminal runs cmd on a terminal and returns what it showed.
func OnTerminal(cmd *exec.Cmd) ([]byte, error) {
	f, err := pty.Start(cmd)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out, _ := io.ReadAll(f) // ends with an error when the program does
	return out, cmd.Wait()
}
