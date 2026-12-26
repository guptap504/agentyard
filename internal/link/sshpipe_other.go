//go:build !windows

package link

import "os"

func sshPipe(childReads bool) (ours, child *os.File, err error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	if childReads {
		return w, r, nil
	}
	return r, w, nil
}
