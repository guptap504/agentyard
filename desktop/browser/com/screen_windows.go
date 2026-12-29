package com

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	dxgi              = syscall.NewLazyDLL("dxgi.dll")
	createFactory     = dxgi.NewProc("CreateDXGIFactory1")
	user32            = syscall.NewLazyDLL("user32.dll")
	monitorFromWindow = user32.NewProc("MonitorFromWindow")
	displaySettings   = user32.NewProc("EnumDisplaySettingsW")
	factory1          = &syscall.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
)

// OutputDesc is DXGI_OUTPUT_DESC, what a screen is.
type OutputDesc struct {
	Name                     [32]uint16
	Left, Top, Right, Bottom int32
	Attached                 int32
	Rotation                 uint32
	Monitor                  uintptr
}

// FindScreen gives the first screen that is wanted (IDXGIOutput) and what
// paints it (IDXGIAdapter1), or none. The caller releases both.
func FindScreen(is func(*OutputDesc) bool) (output, adapter Object) {
	var factory Object
	if createFactory.Find() != nil {
		return 0, 0
	}
	if r, _, _ := createFactory.Call(uintptr(unsafe.Pointer(factory1)), uintptr(unsafe.Pointer(&factory))); int32(r) < 0 {
		return 0, 0
	}
	defer factory.Release()
	for i := uintptr(0); int32(factory.Call(12, i, uintptr(unsafe.Pointer(&adapter)))) >= 0; i++ { // EnumAdapters1
		for j := uintptr(0); int32(adapter.Call(7, j, uintptr(unsafe.Pointer(&output)))) >= 0; j++ { // EnumOutputs
			var d OutputDesc
			if int32(output.Call(7, uintptr(unsafe.Pointer(&d)))) >= 0 && d.Attached != 0 && is(&d) { // GetDesc
				return output, adapter
			}
			output.Release()
		}
		adapter.Release()
	}
	return 0, 0
}

// MonitorOf is the screen (HMONITOR) with the most of a window.
func MonitorOf(window uintptr) uintptr {
	const nearest = 2
	m, _, _ := monitorFromWindow.Call(window, nearest)
	return m
}

// ScreenOf is the screen that a monitor is (IDXGIOutput), or none.
func ScreenOf(monitor uintptr) Object {
	screen, gpu := FindScreen(func(d *OutputDesc) bool { return d.Monitor == monitor })
	gpu.Release()
	return screen
}

// Refreshes is how many times a second a screen does.
func Refreshes(screen Object) int {
	var d OutputDesc
	if screen == 0 || int32(screen.Call(7, uintptr(unsafe.Pointer(&d)))) < 0 {
		return 60
	}
	var mode struct { // DEVMODEW
		name                  [32]uint16
		spec, driver          uint16
		size, extra           uint16
		fields                uint32
		more                  [16]byte
		color, duplex, y, tt  int16
		collate               int16
		form                  [32]uint16
		log                   uint16
		bits, w, h, flags, hz uint32
		rest                  [8]uint32
	}
	mode.size = uint16(unsafe.Sizeof(mode))
	const current = 0xffffffff
	if ok, _, _ := displaySettings.Call(uintptr(unsafe.Pointer(&d.Name)), current, uintptr(unsafe.Pointer(&mode))); ok == 0 || mode.hz < 2 { // 1 is "the usual"
		return 60
	}
	return int(mode.hz)
}

// WaitForRefresh returns as a screen refreshes, whether or not anything on it
// changed: DwmFlush waits for a change. One that's asleep says that it did at
// once, so for that and none it's sixty times a second.
func WaitForRefresh(screen Object) {
	begin := time.Now()
	if screen == 0 || int32(screen.Call(10)) < 0 || time.Since(begin) < 100*time.Microsecond { // WaitForVBlank
		time.Sleep(time.Second / 60)
	}
}
