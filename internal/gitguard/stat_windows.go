package gitguard

import "os"

// statID on Windows: size, mode and modification time (no inode or ctime
// here), so an edit that keeps all three is seen only when they change.
func statID(fi os.FileInfo) (fileID, bool) {
	return fileID{size: fi.Size(), mode: uint32(fi.Mode()), mtimeNs: fi.ModTime().UnixNano()}, true
}
