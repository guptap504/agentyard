//go:build !windows

package proc

import "os/exec"

// StartTied is cmd.Start: elsewhere a child that writes to this process
// ends by itself when it's gone.
func StartTied(cmd *exec.Cmd) error { return cmd.Start() }
