//go:build !windows

package matrix

import "os/exec"

func asSshd(*exec.Cmd, string) {}
