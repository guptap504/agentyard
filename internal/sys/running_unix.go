//go:build !windows

package sys

import (
	"context"
	"path/filepath"
	"strings"
)

// Running reports whether a program in dir runs now, of this account.
func Running(ctx context.Context, dir string) (bool, error) {
	out, err := CommandContext(ctx, "ps", "-x", "-ww", "-o", "command=").Output()
	if err != nil {
		return false, err
	}
	d, err := filepath.EvalSymlinks(dir)
	return strings.Contains(string(out), dir+"/") || err == nil && strings.Contains(string(out), d+"/"), nil
}
