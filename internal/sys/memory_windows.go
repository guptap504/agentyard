package sys

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGlobalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// memoryNow is what can still be committed: memory and the page file.
func memoryNow() (Memory, bool) {
	var s struct { // MEMORYSTATUSEX
		length, load                               uint32
		totalPhys, availPhys, totalPage, availPage uint64
		totalVirtual, availVirtual, availExtended  uint64
	}
	s.length = uint32(unsafe.Sizeof(s))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&s))); r == 0 {
		return Memory{}, false
	}
	return Memory{Free: int64(s.availPage), Total: int64(s.totalPage)}, true
}

// MemoryShort is for a Mac: MemoryNow tells here.
func MemoryShort() bool { return false }
