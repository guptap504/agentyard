package sys

import (
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// startTied: Windows leaves a child running, and one with nothing to write
// never finds out, so it goes in a job that ends with this process.
func startTied(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	put(job(), cmd) // none, as before there were jobs: it may outlive us
	return nil
}

// put puts a child and all that it starts from now on in a job.
func put(j windows.Handle, cmd *exec.Cmd) {
	if j == 0 {
		return
	}
	if h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); err == nil {
		_ = windows.AssignProcessToJobObject(j, h) // as without jobs: it may outlive us
		windows.CloseHandle(h)
	}
}

// jobOf puts a child in a job of its own; end ends what's left of it.
func jobOf(cmd *exec.Cmd) (end func()) {
	j := newJob()
	put(j, cmd)
	return func() {
		if j != 0 {
			windows.CloseHandle(j)
		}
	}
}

// job is this process's: it ends with it.
var job = sync.OnceValue(newJob)

// newJob is a job that ends its processes when its last handle closes, or 0.
func newJob() windows.Handle {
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
}
