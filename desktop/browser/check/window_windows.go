//go:build e2e

package main

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/browser"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/internal/sys"
)

// What a person does is given to the window as Windows would, with messages
// inside this process: nothing reaches another app, and the window takes no
// focus.

var (
	user32 = syscall.NewLazyDLL("user32.dll")
	gdi32  = syscall.NewLazyDLL("gdi32.dll")

	sendMessage      = user32.NewProc("SendMessageW")
	getWindow        = user32.NewProc("GetWindow")
	getWindowRect    = user32.NewProc("GetWindowRect")
	getClientRect    = user32.NewProc("GetClientRect")
	clientToScreen   = user32.NewProc("ClientToScreen")
	setWindowPos     = user32.NewProc("SetWindowPos")
	setKeyboardState = user32.NewProc("SetKeyboardState")
	vkKeyScan        = user32.NewProc("VkKeyScanW")
	mapVirtualKey    = user32.NewProc("MapVirtualKeyW")
	dpiForWindow     = user32.NewProc("GetDpiForWindow")
	foreground       = user32.NewProc("GetForegroundWindow")
	printWindow      = user32.NewProc("PrintWindow")
	getDC            = user32.NewProc("GetDC")
	releaseDC        = user32.NewProc("ReleaseDC")

	createCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	createDIBSection   = gdi32.NewProc("CreateDIBSection")
	selectObject       = gdi32.NewProc("SelectObject")
	deleteObject       = gdi32.NewProc("DeleteObject")
	deleteDC           = gdi32.NewProc("DeleteDC")
)

type bounds struct{ left, top, right, bottom int32 }

func main32() uintptr { return win.NativeHandle() }

// content is the window's child that hears of the mouse and the keys.
func content() uintptr {
	const child = 5
	h, _, _ := getWindow.Call(main32(), child)
	return h
}

func tell(to uintptr, message uint32, wp, lp uintptr) { sendMessage.Call(to, uintptr(message), wp, lp) }

// seen tells the window alone that it's the active one.
func seen(*mygo.Window) {
	const activate, setFocus = 0x0006, 0x0007
	do(func() {
		tell(main32(), activate, 1, 0)
		var r bounds
		getClientRect.Call(main32(), uintptr(unsafe.Pointer(&r)))
		grow(900-float64(r.right)/dots(), 640-float64(r.bottom)/dots()) // as large inside as on macOS
		if f, _, _ := foreground.Call(); f == main32() {
			fmt.Println("FAIL  the check's window took the focus")
			os.Exit(1)
		}
	})
}

const (
	shift   = 1
	control = 2
	option  = 4
	command = control
)

// holding has the keys of flags down for f: this thread's state of them alone.
func holding(flags uint, f func()) {
	var state [256]byte
	for bit, vk := range map[uint]byte{shift: 0x10, control: 0x11, option: 0x12} {
		if flags&bit != 0 {
			state[vk] = 0x80
		}
	}
	setKeyboardState.Call(uintptr(unsafe.Pointer(&state)))
	f()
	state = [256]byte{}
	setKeyboardState.Call(uintptr(unsafe.Pointer(&state)))
}

func viewOf(p app.Page) browser.Driven {
	if x, ok := p.(*seenPage); ok {
		p = x.Page
	}
	return browser.ViewOf(p)
}

func at(p app.Page, x, y float64) uintptr {
	px, py := viewOf(p).At(x, y)
	return uintptr(uint16(px)) | uintptr(uint16(py))<<16
}

const (
	mouseMove              = 0x200
	leftDown, leftUp       = 0x201, 0x202
	rightDown, rightUp     = 0x204, 0x205
	mouseWheel             = 0x20a
	keyDown, keyUp, typed  = 0x100, 0x101, 0x102
	sysKeyDown, sysKeyUp   = 0x104, 0x105
	holdsControl, holdLeft = 8, 1
)

func click(p app.Page, x, y float64, flags uint) {
	do(func() {
		holding(flags, func() {
			tell(content(), mouseMove, 0, at(p, x, y))
			tell(content(), leftDown, holdLeft, at(p, x, y))
			tell(content(), leftUp, 0, at(p, x, y))
		})
	})
}

// tap clicks where a point of the page is, on whatever is in front there: as
// click does, by a message to the window.
func tap(p app.Page, x, y float64) { click(p, x, y, 0) }

const canTap = true

func rightClick(p app.Page, x, y float64) {
	do(func() {
		tell(content(), rightDown, 2, at(p, x, y))
		tell(content(), rightUp, 0, at(p, x, y))
	})
}

// hover asks the view: Windows would tell the window at once that the pointer,
// which is elsewhere, left it.
func hover(p app.Page, x, y float64) { do(func() { viewOf(p).Hover(x, y) }) }

type named uintptr // a virtual key

const (
	enter     named = 0x0d
	backspace named = 0x08
	escape    named = 0x1b
	down      named = 0x28
	letterK   named = 'K'
)

// lParam is what a key's message has: its scan code, and whether that's an
// extended one.
func lParam(vk named) uintptr {
	code, _, _ := mapVirtualKey.Call(uintptr(vk), 4) // MAPVK_VK_TO_VSC_EX
	l := 1 | (code&0xff)<<16
	if code>>8 == 0xe0 || vk >= 0x21 && vk <= 0x2e {
		l |= 1 << 24
	}
	return l
}

// stroke is one key with what it types, if anything.
func stroke(vk named, flags uint, text ...uint16) {
	do(func() {
		holding(flags, func() {
			a, b := uint32(keyDown), uint32(keyUp)
			if flags&(option|control) == option {
				a, b = sysKeyDown, sysKeyUp
			}
			tell(content(), a, uintptr(vk), lParam(vk))
			for _, u := range text {
				tell(content(), typed, uintptr(u), lParam(vk))
			}
			tell(content(), b, uintptr(vk), lParam(vk)|3<<30)
		})
	})
}

func press(p app.Page, k named, flags uint) {
	switch k { // what TranslateMessage makes of them
	case enter, backspace, escape:
		stroke(k, flags, uint16(k))
	case letterK:
		if flags&control != 0 {
			stroke(k, flags, 'K'-'@')
			return
		}
		stroke(k, flags, 'k')
	default:
		stroke(k, flags)
	}
}

func wordLeft(p app.Page)  { stroke(0x25, control) }
func lineStart(p app.Page) { stroke(0x24, 0) }

func types(p app.Page, s string) {
	for _, r := range s {
		u := utf16.Encode([]rune(string(r)))
		k, _, _ := vkKeyScan.Call(uintptr(u[0]))
		if len(u) > 1 || uint16(k) == 0xffff { // no key has it: a program or a touch keyboard typed it
			stroke(0xe7, 0, u...) // VK_PACKET
			continue
		}
		var flags uint
		for bit, f := range map[uintptr]uint{1: shift, 2: control, 4: option} {
			if k>>8&bit != 0 {
				flags |= f
			}
		}
		stroke(named(k&0xff), flags, u...)
	}
}

func setMarked(p app.Page, s string) {
	do(func() { viewOf(p).Text().Compose(s, len([]rune(s)), false, 0, 0) })
}

func insert(p app.Page, s string) {
	do(func() { viewOf(p).Text().InsertText(s, false, 0, 0) })
}

// picture is what the window shows, though others cover it.
func picture(w *mygo.Window, file string) image.Image {
	time.Sleep(50 * time.Millisecond) // its next frame
	var m *image.RGBA
	do(func() {
		var r bounds
		getClientRect.Call(main32(), uintptr(unsafe.Pointer(&r)))
		wide, high := int(r.right), int(r.bottom)
		head := struct {
			size          uint32
			w, h          int32
			planes, depth uint16
			more          [6]uint32
		}{size: 40, w: int32(wide), h: -int32(high), planes: 1, depth: 32}
		screen, _, _ := getDC.Call(0)
		dc, _, _ := createCompatibleDC.Call(screen)
		var bits unsafe.Pointer
		bmp, _, _ := createDIBSection.Call(dc, uintptr(unsafe.Pointer(&head)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
		if bmp == 0 {
			return
		}
		old, _, _ := selectObject.Call(dc, bmp)
		const clientOnly, whole = 1, 2 // PW_CLIENTONLY, PW_RENDERFULLCONTENT
		printWindow.Call(main32(), dc, clientOnly|whole)
		m = image.NewRGBA(image.Rect(0, 0, wide, high))
		b := unsafe.Slice((*byte)(bits), wide*high*4)
		for i := 0; i < len(b); i += 4 {
			m.Pix[i], m.Pix[i+1], m.Pix[i+2], m.Pix[i+3] = b[i+2], b[i+1], b[i], 255
		}
		selectObject.Call(dc, old)
		deleteObject.Call(bmp)
		deleteDC.Call(dc)
		releaseDC.Call(0, screen)
	})
	if m == nil {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	if f, err := os.Create(file); err == nil {
		_ = png.Encode(f, m)
		f.Close()
	}
	return m
}

// running says whether the engine that keeps its profile in data does.
func running(data string) bool {
	out, _ := sys.Command("powershell", "-NoProfile", "-Command", "Get-CimInstance Win32_Process -Filter \"Name like 'agentyard-browser%'\" | % { $_.CommandLine }").Output()
	return strings.Contains(string(out), data)
}

// wheelAt turns a mouse's wheel, up if by is over 0; a notch is 120.
func wheelAt(p app.Page, by int, flags uint, x, y float64) {
	do(func() {
		px, py := viewOf(p).At(x, y)
		pt := struct{ x, y int32 }{int32(px), int32(py)}
		clientToScreen.Call(main32(), uintptr(unsafe.Pointer(&pt)))
		var held uintptr
		if flags&control != 0 {
			held = holdsControl
		}
		holding(flags, func() {
			tell(content(), mouseWheel, held|uintptr(uint16(int16(by)))<<16, uintptr(uint16(pt.x))|uintptr(uint16(pt.y))<<16)
		})
	})
}

func scrollBy(p *seenPage, phase ui.ScrollPhase, fling bool, x, y, dx, dy float64) {
	do(func() {
		viewOf(p).Scroll(ui.ScrollEvent{X: float32(x), Y: float32(y), DX: float32(-dx), DY: float32(-dy), Precise: true, Momentum: fling, Phase: phase})
	})
}
