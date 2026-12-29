package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
)

// On Windows the engine is a DLL: Chromium's sandbox works only in a program
// that CEF made, its bootstrap.exe, which loads the DLL of its own name beside
// it (dll_windows.go). A DLL's main never runs.
func main() {}

func run(o options) error {
	if c.SandboxInfo == 0 {
		return errors.New("it wasn't started by CEF's bootstrap.exe")
	}
	return serve(o, map[uintptr]string{
		c.CefSettings_ResourcesDirPath: o.framework, c.CefSettings_LocalesDirPath: filepath.Join(o.framework, "locales"),
	})
}

func sandbox() c.P { return c.SandboxInfo }

// shut says where Chromium is, for a helper: beside bootstrap.exe, which has
// shut it in Chromium's sandbox already.
func shut() (framework string, err error) {
	exe, err := os.Executable()
	return filepath.Dir(exe), err
}

var kernel32 = syscall.NewLazyDLL("kernel32.dll") // every process has it

// prepare keeps Windows from slowing this program down as one that's in the
// background without a window: its pages are in the app's.
func prepare() error {
	const powerThrottling, speed, timer = 4, 1, 4 // ProcessPowerThrottling, PROCESS_POWER_THROTTLING_*
	state := struct{ version, control, state uint32 }{1, speed | timer, 0}
	self, _ := syscall.GetCurrentProcess()
	_, _, _ = kernel32.NewProc("SetProcessInformation").Call(uintptr(self), powerThrottling, uintptr(unsafe.Pointer(&state)), unsafe.Sizeof(state))
	return nil
}

// now runs f, which gives a page an event of the app's. CEF has those of now
// on Windows.
func now(f func()) { f() }

// languages are the user's, for pages to choose from.
func languages() string {
	const names = 8 // MUI_LANGUAGE_NAME
	var n, size uint32
	get := kernel32.NewProc("GetUserPreferredUILanguages")
	if r, _, _ := get.Call(names, ptr(&n), 0, ptr(&size)); r == 0 || size == 0 {
		return ""
	}
	b := make([]uint16, size)
	if r, _, _ := get.Call(names, ptr(&n), ptr(&b[0]), ptr(&size)); r == 0 {
		return ""
	}
	l := strings.FieldsFunc(string(utf16.Decode(b)), func(r rune) bool { return r == 0 })
	return strings.Join(l[:min(len(l), 5)], ",")
}

// downloads is the user's Downloads folder, which may be elsewhere than usual.
func downloads() string {
	id := syscall.GUID{Data1: 0x374de290, Data2: 0x123f, Data3: 0x4565, Data4: [8]byte{0x91, 0x64, 0x39, 0xc4, 0x92, 0x5e, 0x46, 0x7b}} // FOLDERID_Downloads
	var p c.P
	r, _, _ := c.System("shell32.dll").NewProc("SHGetKnownFolderPath").Call(ptr(&id), 0, 0, ptr(&p))
	defer c.System("ole32.dll").NewProc("CoTaskMemFree").Call(p)
	if int32(r) < 0 || p == 0 {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, "Downloads")
	}
	var u []uint16
	for i := uintptr(0); c.Get[uint16](p, i) != 0; i += 2 {
		u = append(u, c.Get[uint16](p, i))
	}
	return syscall.UTF16ToString(u)
}

// display is the main screen's size, in points.
func display() (w, h int) {
	screen.Do(func() {
		u := c.System("user32.dll")
		x, _, _ := u.NewProc("GetSystemMetrics").Call(0)
		y, _, _ := u.NewProc("GetSystemMetrics").Call(1)
		dpi, _, _ := u.NewProc("GetDpiForSystem").Call()
		screen.w, screen.h = 1440, 900
		if x != 0 && y != 0 && dpi != 0 {
			screen.w, screen.h = int(x*96/dpi), int(y*96/dpi)
		}
	})
	return screen.w, screen.h
}

var screen struct {
	sync.Once
	w, h int
}

// framed makes a window of Chromium's own one with a frame and a title.
func framed(w c.P) {
	const overlapped, clip, visible = 0xcf0000, 0x6000000, 0x10000000 // WS_OVERLAPPEDWINDOW, WS_CLIPCHILDREN and WS_CLIPSIBLINGS, WS_VISIBLE
	c.Set(w, c.CefWindowInfo_Style, uint32(overlapped|clip|visible))
}

// switches are Chromium's that only Windows needs: the GPU that the app shows
// its windows with, as one can't open another's pictures, and the dark look.
func switches(o options) map[string]string {
	m := map[string]string{}
	if o.dark {
		m["force-dark-mode"] = ""
	}
	if gpu.luid != (luid{}) {
		m["use-adapter-luid"] = fmt.Sprintf("%d,%d", gpu.luid.high, gpu.luid.low)
	}
	return m
}

// look makes pages that ask see a dark or a light system, whatever Windows'
// own is.
func (e *engine) look(dark bool) {
	e.dark = dark
	for _, p := range e.pages {
		e.looks(p)
	}
}

// looks tells a page. CEF has a setting only for its own windows, so it's the
// DevTools protocol's. That one leaves out frames from other sites, which have
// what the engine started with (switches).
func (e *engine) looks(p *page) {
	type feature struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	f := feature{"prefers-color-scheme", "light"}
	if e.dark {
		f.Value = "dark"
	}
	p.send("Emulation.setEmulatedMedia", map[string]any{"features": []feature{f}})
}

// wheels is what CEF counts for a point that the wheel scrolls: a touchpad's
// pixels. A mouse's wheel has its own measure.
func wheels(p *page, precise bool) float64 {
	if precise {
		return p.scale
	}
	return 1
}

// notched is a turn of a mouse's wheel with Ctrl. The page hears of it, as of a
// pinch, and if it does nothing with it, it gets larger or smaller.
func (e *engine) notched(p *page, dy int) {
	if p.notch != 0 || dy == 0 {
		return // one is asked about
	}
	p.notch = 1
	if dy < 0 {
		p.notch = -1
	}
	p.notches++
	n := p.notches
	e.unanswered(p, func() bool { return p.notch != 0 && p.notches == n })
}
