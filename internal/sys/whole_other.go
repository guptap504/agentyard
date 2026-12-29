//go:build !windows

package sys

import "os/exec"

func jobOf(*exec.Cmd) (end func()) { return func() {} }
