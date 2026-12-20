package smolvm

import (
	"fmt"
	"syscall"

	"golang.org/x/sys/windows"
)

// packIdentity is the file's identity in the form smolvm hashes on macOS
// (volume, file index, size, write time, change time): smolvm keeps pack
// seeds, and the .digests cache keyed by it, only on macOS (1.42.0's
// pack_seed.rs), so on Windows it finds only what agentyard's own tests
// put there.
func packIdentity(path string) (string, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		return "", err
	}
	ns := func(t windows.Filetime) (uint64, uint64) { n := uint64(t.Nanoseconds()); return n / 1e9, n % 1e9 }
	ms, mn := ns(fi.LastWriteTime)
	cs, cn := ns(fi.CreationTime)
	size := uint64(fi.FileSizeHigh)<<32 | uint64(fi.FileSizeLow)
	return fmt.Sprintf("[%d, %d, %d, %d, %d, %d, %d]", uint64(fi.VolumeSerialNumber), uint64(fi.FileIndexHigh)<<32|uint64(fi.FileIndexLow), size, ms, mn, cs, cn), nil
}
