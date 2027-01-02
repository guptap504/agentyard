package projectfs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// MaxPart is the most of a file that one Part has: encoded, it fits in a
// message with room to spare.
const MaxPart = 4 << 20

// Part is some of a file's bytes, whatever it holds, for an app that opens it
// elsewhere than in the editor.
type Part struct {
	Stat
	Dir  bool   `json:"dir,omitempty"` // it's a folder: there are no bytes
	Data []byte `json:"data,omitempty"`
}

// Part reads up to most bytes of a file from off on (at most MaxPart; 0 is that
// too). One that isn't there has Exists false.
func (f *FS) Part(rel string, off int64, most int) (Part, error) {
	if off < 0 || most < 0 {
		return Part{}, errors.New("a part of a file starts in it")
	}
	if most == 0 || most > MaxPart {
		most = MaxPart
	}
	real, shown, err := f.resolve(rel)
	if err != nil {
		return Part{}, err
	}
	root, err := f.openRoot()
	if err != nil {
		return Part{}, err
	}
	defer root.Close()
	fi, err := root.Stat(real)
	if errors.Is(err, fs.ErrNotExist) {
		return Part{Stat: Stat{Path: shown}}, nil
	}
	if err != nil {
		return Part{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	if fi.IsDir() {
		return Part{Stat: statOf(shown, fi), Dir: true}, nil
	}
	if !fi.Mode().IsRegular() { // opening a named pipe would wait for its writer
		return Part{}, fmt.Errorf("%s isn't a regular file", shown)
	}
	fh, err := root.OpenFile(real, os.O_RDONLY|nonblock, 0) // it may have become one since
	if err != nil {
		return Part{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	defer fh.Close()
	if fi, err = fh.Stat(); err != nil {
		return Part{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	if !fi.Mode().IsRegular() {
		return Part{}, fmt.Errorf("%s isn't a regular file", shown)
	}
	b := make([]byte, min(int64(most), max(fi.Size()-off, 0)))
	n, err := fh.ReadAt(b, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return Part{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	return Part{Stat: statOf(shown, fi), Data: b[:n]}, nil
}
