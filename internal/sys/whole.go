package sys

import (
	"os/exec"
)

// RunWhole is cmd.Run for a program whose helpers have nothing to do once it's
// over: on Windows, where they'd run on when it's killed, they end with it.
func RunWhole(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	defer jobOf(cmd)()
	return cmd.Wait()
}
