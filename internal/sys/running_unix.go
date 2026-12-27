//go:build !windows

package sys

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// Running reports whether a program in dir runs now, of this account.
func Running(ctx context.Context, dir string) (bool, error) {
	d, derr := filepath.EvalSymlinks(dir)
	// Linux knows the program itself, whatever it says of its command line
	// (gVisor's say another).
	exes, _ := filepath.Glob("/proc/[0-9]*/exe")
	for _, e := range exes {
		if p, err := os.Readlink(e); err == nil && derr == nil && strings.HasPrefix(p, d+"/") {
			return true, nil
		}
	}
	out, err := CommandContext(ctx, "ps", "-x", "-ww", "-o", "command=").Output()
	if err != nil {
		return false, err
	}
	return strings.Contains(string(out), dir+"/") || derr == nil && strings.Contains(string(out), d+"/"), nil
}
