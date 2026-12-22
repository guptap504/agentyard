//go:build !windows

package proc

import "os/exec"

// hide: only Windows opens windows for console programs.
func hide(*exec.Cmd) {}
