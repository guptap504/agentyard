//go:build unix

package disk

import (
	"fmt"
	"io/fs"
	"syscall"
)

func free(p string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(p, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

func volumeID(p string) (string, bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(p, &st) != nil {
		return "", false
	}
	return fmt.Sprint(st.Fsid), true // Val on darwin, X__val on linux
}

// allocated is the blocks a file takes (a sparse file counts what it uses).
func allocated(_ string, fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Blocks * 512
	}
	return fi.Size()
}

// hardLink is a file's identity when other names link to it, so it counts
// once.
func hardLink(_ string, fi fs.FileInfo) ([2]uint64, bool) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 && !fi.IsDir() {
		return [2]uint64{uint64(st.Dev), st.Ino}, true
	}
	return [2]uint64{}, false
}
