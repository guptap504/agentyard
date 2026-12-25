//go:build !windows

package matrix

import "os/exec"

func asSshd(*exec.Cmd, string) {}

func quietly(*exec.Cmd) {}

func gitPath() string { return "/usr/bin" }
