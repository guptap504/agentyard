package proc

import (
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// StartTied starts a child that ends with this process, however that ends:
// for one that only serves it, as rex events does the daemon. Windows leaves
// a child running, and one with nothing to write never finds out.
func StartTied(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	j := job()
	if j == 0 {
		return nil // as before there were jobs: it may outlive us
	}
	if h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); err == nil {
		windows.AssignProcessToJobObject(j, h)
		windows.CloseHandle(h)
	}
	return nil
}

// job ends its processes when its last handle, this process's, closes.
var job = sync.OnceValue(func() windows.Handle {
	j, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE}}
	if _, err := windows.SetInformationJobObject(j, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(j)
		return 0
	}
	return j
})
