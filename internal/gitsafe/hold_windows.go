package gitsafe

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// keepWait is how long a config that something is writing is waited for.
const keepWait = 3 * time.Second

// keep opens path for reading, sharing it with readers alone: until it's
// closed, nothing can write to it, replace, move or delete it, nor move a
// folder it's in. create makes one that isn't there. No part of path inside
// top may be a link: what a link leads to can change with the file held.
func keep(ctx context.Context, top, path string, create bool) (io.Closer, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	how := uint32(windows.OPEN_EXISTING)
	if create {
		how = windows.OPEN_ALWAYS
	}
	end := time.Now().Add(keepWait)
	for {
		h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, how, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err == nil {
			f := os.NewFile(uintptr(h), path)
			if err := plain(f, top, path); err != nil {
				f.Close()
				return nil, err
			}
			return f, nil
		}
		busy := errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
		if !busy || time.Now().After(end) {
			if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
				return nil, errors.New("another program is writing it; try again")
			}
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// plain says whether f is a file reached by path through no link inside top.
func plain(f *os.File, top, path string) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return errors.New("it isn't a regular file")
	}
	rel, err := filepath.Rel(top, path)
	if err != nil || !filepath.IsLocal(rel) {
		return nil // outside the project: the file alone
	}
	at := top
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		at = filepath.Join(at, part)
		fi, err := os.Lstat(at)
		if err != nil {
			return err
		}
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return errors.New("it's reached through a link")
		}
	}
	return nil
}
