package projectfs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// ReadSmall reads one of the files that agentyard itself takes from a
// project's folder: rel, a regular file of up to max bytes, which isn't led
// out of the folder by a link. An agent writes them: a named pipe would hold
// the reader up for good, and a link to /dev/zero fill its memory. A file that
// isn't there is fs.ErrNotExist.
func ReadSmall(dir, rel string, max int64) ([]byte, error) {
	if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
		return nil, err
	}
	f, err := Open(dir)
	if err != nil {
		return nil, err
	}
	return f.ReadSmall(rel, max)
}

// ReadSmall is ReadSmall of a file in f.
func (f *FS) ReadSmall(rel string, max int64) ([]byte, error) {
	real, shown, err := f.resolve(rel)
	if err != nil {
		return nil, err
	}
	root, err := f.openRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	fh, err := root.OpenFile(real, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", shown, unwrapPath(err))
	}
	return readSmall(fh, shown, max)
}

// ReadSmallAt is ReadSmall for a file at a path of its own, wherever its
// links lead.
func ReadSmallAt(path string, max int64) ([]byte, error) {
	fh, err := OpenRegular(path)
	if err != nil {
		return nil, err
	}
	return readSmall(fh, path, max)
}

// OpenRegular opens a regular file, never waiting for a named pipe.
func OpenRegular(path string) (*os.File, error) {
	fh, err := os.OpenFile(path, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return nil, err
	}
	if fi, err := fh.Stat(); err != nil || !fi.Mode().IsRegular() {
		fh.Close()
		if err == nil {
			err = &fs.PathError{Op: "open", Path: path, Err: errNotRegular}
		}
		return nil, err
	}
	return fh, nil
}

var errNotRegular = errors.New("not a regular file")

func readSmall(fh *os.File, shown string, max int64) ([]byte, error) {
	defer fh.Close()
	if fi, err := fh.Stat(); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, &fs.PathError{Op: "read", Path: shown, Err: errNotRegular}
	}
	b, err := io.ReadAll(io.LimitReader(fh, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%s is larger than %s", shown, size(max))
	}
	return b, nil
}
