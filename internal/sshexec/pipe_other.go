//go:build !windows

package sshexec

import (
	"os"
	"os/exec"
)

func pipe(childReads bool) (ours, child *os.File, err error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	if childReads {
		return w, r, nil
	}
	return r, w, nil
}

func hide(*exec.Cmd) {}
