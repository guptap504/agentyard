// Atomic writes: WriteAtomic and WriteAtomicIn replace files in one step (temp file, sync, rename),
// confined to a directory with os.Root so a symlink planted by a guest in a
// shared state dir can never redirect a host write or read outside it.

package sys

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrInUse: another program has the file open, so Windows won't have it
// replaced.
var ErrInUse = errors.New("another program has it open")

// WriteAtomic replaces path with data at mode perm (the mode is always set,
// whatever the old file had). The parent dir is created 0700 if missing.
func WriteAtomic(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return WriteAtomicIn(root, filepath.Base(path), data, perm)
}

// WriteAtomicIn replaces name, relative to root, with data at mode perm. A
// symlink at name is replaced, never followed.
func WriteAtomicIn(root *os.Root, name string, data []byte, perm fs.FileMode) error {
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(name), "."+filepath.Base(name)+".tmp-"+hex.EncodeToString(rnd[:]))
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	defer root.Remove(tmp) // a no-op after the rename
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(perm) // umask may have narrowed it; never widened
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return rename(root, tmp, name)
}

// ReadRegular reads name under root if it is a regular file. A missing
// file, or anything that isn't a regular file (a symlink, a fifo), reads
// as (nil, false, nil): callers treat it as absent and replace it.
func ReadRegular(root *os.Root, name string) ([]byte, bool, error) {
	fi, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, false, nil
	}
	b, err := root.ReadFile(name)
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}
