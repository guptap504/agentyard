package sys

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Running reports whether a program in dir runs now: Windows lets nobody
// write to a program or a library that's in use. (Its folder can be renamed.)
func Running(ctx context.Context, dir string) (used bool, err error) {
	err = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && ctx.Err() == nil {
			return nil // nothing runs in a folder that isn't there
		}
		if err != nil || ctx.Err() != nil {
			return errors.Join(err, ctx.Err())
		}
		if ext := strings.ToLower(filepath.Ext(p)); !e.Type().IsRegular() || ext != ".exe" && ext != ".dll" {
			return nil
		}
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			used = true
			return fs.SkipAll
		}
		return f.Close()
	})
	return used, err
}
