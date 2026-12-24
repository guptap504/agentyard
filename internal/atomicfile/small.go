package atomicfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// ErrNotRegular: a file to read whole is a folder, a pipe or a device.
var ErrNotRegular = errors.New("it isn't a regular file")

// ReadSmall reads the regular file at path, of at most limit bytes. It's for
// files others can put in place, an agent in its project's folder above
// all: os.ReadFile waits forever for a pipe there to be written, and reads a
// link to /dev/zero until memory runs out. A link to a regular file is
// followed.
func ReadSmall(path string, limit int64) ([]byte, error) {
	wrong := func(err error) error { return &fs.PathError{Op: "read", Path: path, Err: err} }
	if fi, err := os.Stat(path); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, wrong(ErrNotRegular) // before opening it, which a device may notice
	}
	f, err := os.OpenFile(path, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() { // swapped since
		return nil, wrong(ErrNotRegular)
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, wrong(fmt.Errorf("it's over %d KB", limit>>10))
	}
	return b, nil
}
