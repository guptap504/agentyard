package disk

import (
	"os"

	"golang.org/x/sys/windows"
)

// makeSparse marks f sparse, as smolvm's disk images are: NTFS allocates
// a plain file's whole length when it's extended.
func makeSparse(f *os.File) error {
	var n uint32
	return windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &n, nil)
}
