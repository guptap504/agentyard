//go:build !windows

package sys

import "os/exec"

func startTied(cmd *exec.Cmd) error { return cmd.Start() }
