package store

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/guptap504/agentyard/internal/sys"
)

var (
	kernel32                    = windows.NewLazySystemDLL("kernel32.dll")
	procCurrentPackageFullName  = kernel32.NewProc("GetCurrentPackageFullName")
	procCurrentPackageFamily    = kernel32.NewProc("GetCurrentPackageFamilyName")
	procPackagesByPackageFamily = kernel32.NewProc("GetPackagesByPackageFamily")
	procRegisterRestart         = kernel32.NewProc("RegisterApplicationRestart")
)

// Current is this program's own Store package.
func Current() (Package, bool) {
	p := current()
	return p, p.FullName != ""
}

var current = sync.OnceValue(func() Package {
	full, family := packageString(procCurrentPackageFullName), packageString(procCurrentPackageFamily)
	if full == "" || family == "" {
		return Package{}
	}
	return Package{FullName: full, Family: family}
})

// packageString is a name of this process's package, "" for none
// (APPMODEL_ERROR_NO_PACKAGE).
func packageString(p *windows.LazyProc) string {
	if p.Find() != nil {
		return ""
	}
	buf := make([]uint16, 256) // PACKAGE_FULL_NAME_MAX_LENGTH is 127
	n := uint32(len(buf))
	if r, _, _ := p.Call(uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&buf[0]))); r != 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

// installed reports whether this user has a package of the family.
func installed(family string) (bool, error) {
	if err := procPackagesByPackageFamily.Find(); err != nil {
		return false, err
	}
	name, err := windows.UTF16PtrFromString(family)
	if err != nil {
		return false, err
	}
	var count, length uint32
	r, _, _ := procPackagesByPackageFamily.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&count)), 0, uintptr(unsafe.Pointer(&length)), 0)
	if e := syscall.Errno(r); r != 0 && e != windows.ERROR_INSUFFICIENT_BUFFER {
		return false, e
	}
	return count > 0, nil
}

// Run runs the command from its copy, with args, and gives its exit code:
// for the agentyard.exe of the package itself, which the user's terminals
// find. ran is false for any other, which goes on by itself.
func Run(exe string, args []string, userHome string) (code int, ran bool, err error) {
	if _, ok := Current(); !ok {
		return 0, false, nil
	}
	to, err := Command(exe, userHome)
	if err != nil {
		return 1, true, err
	}
	cmd := sys.Command(to, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// Ctrl+C goes to both, and is the copy's to answer.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt, syscall.SIGTERM)
	if err := cmd.Start(); err != nil {
		return 1, true, err
	}
	bind(cmd)
	err = cmd.Wait()
	if x := (*exec.ExitError)(nil); errors.As(err, &x) {
		return x.ExitCode(), true, nil
	} else if err != nil {
		return 1, true, err
	}
	return 0, true, nil
}

// bind has cmd end when this process does, and nothing that cmd starts: the
// daemon stays.
func bind(cmd *exec.Cmd) {
	j, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
		LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK | windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK}}
	if _, err := windows.SetInformationJobObject(j, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(j)
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		windows.CloseHandle(j)
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.AssignProcessToJobObject(j, h) // j's handle closes with this process
}

// RestartAfterUpdate has Windows open the app again after a Store update,
// which closes it. Not after a crash, a hang or a restart of the computer.
func RestartAfterUpdate() {
	if _, ok := Current(); !ok || procRegisterRestart.Find() != nil {
		return
	}
	const noCrash, noHang, noReboot = 1, 2, 8
	_, _, _ = procRegisterRestart.Call(0, noCrash|noHang|noReboot)
}

// AliasOn reports whether Windows has the package's agentyard on the PATH:
// the user can turn it off.
func AliasOn() bool {
	_, err := os.Lstat(filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WindowsApps", command))
	return err == nil
}
