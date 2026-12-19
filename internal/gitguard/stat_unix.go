//go:build unix

package gitguard

import (
	"os"
	"syscall"
)

func statID(fi os.FileInfo) (fileID, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, false
	}
	return fileID{
		dev: uint64(st.Dev), ino: st.Ino, size: st.Size, mode: uint32(st.Mode),
		mtimeNs: fi.ModTime().UnixNano(), ctimeNs: ctimeNs(st),
	}, true
}
