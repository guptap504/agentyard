//go:build !windows

package proc

import "os/exec"

func startTied(cmd *exec.Cmd) error { return cmd.Start() }
