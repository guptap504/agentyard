//go:build unix

package smolvm

import (
	"fmt"
	"syscall"
)

// packIdentity is the identity smolvm hashes for a pack (dev, inode, size,
// mtime, ctime), as a Rust [u64; 7].
func packIdentity(path string) (string, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return "", err
	}
	mt, ct := statTimes(&st)
	return fmt.Sprintf("[%d, %d, %d, %d, %d, %d, %d]", uint64(st.Dev), uint64(st.Ino), uint64(st.Size), uint64(mt.Sec), uint64(mt.Nsec), uint64(ct.Sec), uint64(ct.Nsec)), nil
}
