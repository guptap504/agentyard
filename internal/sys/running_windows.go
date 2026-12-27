package sys

import (
	"context"
	"os"
)

// Running reports whether a program in dir runs now: Windows doesn't let its
// folder be renamed then.
func Running(_ context.Context, dir string) (bool, error) {
	away := dir + ".unused"
	if err := os.Rename(dir, away); err != nil {
		return true, nil
	}
	return false, os.Rename(away, dir)
}
