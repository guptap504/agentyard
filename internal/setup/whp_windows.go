package setup

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// whpPresent asks the Windows Hypervisor Platform whether a hypervisor is
// there: its DLL exists only while the feature is on.
func whpPresent() bool {
	dll := windows.NewLazySystemDLL("WinHvPlatform.dll")
	if dll.Load() != nil {
		return false
	}
	var present int32
	var written uint32
	// WHvGetCapability(WHvCapabilityCodeHypervisorPresent = 0, ...)
	hr, _, _ := dll.NewProc("WHvGetCapability").Call(0, uintptr(unsafe.Pointer(&present)), unsafe.Sizeof(present), uintptr(unsafe.Pointer(&written)))
	return hr == 0 && present != 0
}
