package cli

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ownProcs are the running agentyard.exe and agentyard-gui.exe started
// from dir (this install), this process left out: never another install's,
// nor any other program.
func ownProcs(dir string) ([]ownProc, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var out []ownProc
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	self := uint32(os.Getpid())
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		name := windows.UTF16ToString(pe.ExeFile[:])
		if pe.ProcessID == self || !ownName(name) {
			continue
		}
		if path := imagePath(pe.ProcessID); path != "" && strings.EqualFold(filepath.Clean(filepath.Dir(path)), filepath.Clean(dir)) {
			out = append(out, ownProc{PID: int(pe.ProcessID), Name: name})
		}
	}
	return out, nil
}

func ownName(name string) bool {
	return strings.EqualFold(name, "agentyard.exe") || strings.EqualFold(name, "agentyard-gui.exe")
}

// imagePath is the program file pid runs ("" if it can't be read).
func imagePath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}
