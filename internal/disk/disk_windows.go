package disk

import (
	"io/fs"
	"path/filepath"
	"unsafe"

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

// allocated is what a file takes on disk: for a sparse or compressed
// file (a VM's disk image), the clusters it holds, not its length.
func allocated(p string, fi fs.FileInfo) int64 {
	if !fi.Mode().IsRegular() {
		return 0
	}
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return fi.Size()
	}
	var high uint32
	low, err := getCompressedFileSize(ptr, &high)
	if low == 0xffffffff && err != nil {
		return fi.Size()
	}
	return int64(high)<<32 | int64(low)
}

var procGetCompressedFileSize = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetCompressedFileSizeW")

func getCompressedFileSize(name *uint16, high *uint32) (uint32, error) {
	r, _, err := procGetCompressedFileSize.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(high)))
	if uint32(r) != 0xffffffff {
		err = nil
	}
	return uint32(r), err
}

// hardLink is a file's volume and index, when it has more than one name,
// so each counts once.
func hardLink(p string, fi fs.FileInfo) ([2]uint64, bool) {
	if !fi.Mode().IsRegular() {
		return [2]uint64{}, false
	}
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return [2]uint64{}, false
	}
	h, err := windows.CreateFile(ptr, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return [2]uint64{}, false
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks < 2 {
		return [2]uint64{}, false
	}
	return [2]uint64{uint64(info.VolumeSerialNumber), uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)}, true
}
