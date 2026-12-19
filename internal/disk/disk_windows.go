package disk

import (
	"io/fs"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func free(p string) (int64, error) {
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return 0, err
	}
	var avail, total, all uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &avail, &total, &all); err != nil {
		return 0, err
	}
	return int64(avail), nil
}

// volumeID is the path's drive or share (C:, \\server\share).
func volumeID(p string) (string, bool) {
	v := filepath.VolumeName(p)
	return v, v != ""
}

// allocated is a file's size: Windows doesn't say its blocks here.
func allocated(fi fs.FileInfo) int64 { return fi.Size() }

func hardLink(fs.FileInfo) ([2]uint64, bool) { return [2]uint64{}, false }
