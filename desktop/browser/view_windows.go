package browser

import (
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	gpu "github.com/egoist/mygo/native"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/guptap504/agentyard/desktop/browser/com"
	"github.com/guptap504/agentyard/desktop/browser/wire"
	"github.com/guptap504/agentyard/internal/crash"
)

// Picture is a handle to a texture of Direct3D's.
type Picture = uintptr

// shelf is the pictures that the engine paints.
type shelf struct {
	pictures map[int32]picture // by number
	order    [2][]int32        // the page's and the list's, oldest first
}

// picture is a texture that the engine paints.
type picture struct {
	handle uintptr
	shared *gpu.SharedTexture
}

func release(handle uintptr) {
	if handle != 0 {
		_ = syscall.CloseHandle(syscall.Handle(handle))
	}
}

// paper shows one of them.
type paper struct{ t *gpu.Texture }

func newPaper() paper                 { return paper{gpu.NewTexture()} }
func (p paper) image() ui.ImageSource { return p.t }

// keep has a picture that's new.
func (v *view) keep(f wire.Frame, given uintptr) {
	if given == 0 {
		return
	}
	if v.pictures == nil {
		v.pictures = map[int32]picture{}
	}
	o := &v.order[min(f.Kind, 1)]
	v.pictures[f.Picture] = picture{given, gpu.ShareTexture(given)}
	// The engine has three of a kind, and makes new ones for another size.
	if *o = append(*o, f.Picture); len(*o) > 3 {
		release(v.pictures[(*o)[0]].handle)
		delete(v.pictures, (*o)[0])
		*o = (*o)[1:]
	}
}

// put shows the picture of f, if it's here.
func (v *view) put(f wire.Frame) (Picture, bool) {
	pic, ok := v.pictures[f.Picture]
	if ok = ok && f.Scale != 0; ok {
		v.paper[f.Kind].t.PresentDXGI(pic.shared, int(f.Wide), int(f.High), nil)
	}
	return pic.handle, ok
}

func (v *view) wipe(kind int) { v.paper[kind].t.Clear() }

func (v *view) drop() {
	for _, x := range v.pictures {
		release(x.handle)
	}
	v.shelf = shelf{}
}

var (
	user32 = syscall.NewLazyDLL("user32.dll") // the app has it loaded

	getAsyncKeyState     = user32.NewProc("GetAsyncKeyState")
	getKeyState          = user32.NewProc("GetKeyState")
	mapVirtualKey        = user32.NewProc("MapVirtualKeyW")
	getCursorPos         = user32.NewProc("GetCursorPos")
	screenToClient       = user32.NewProc("ScreenToClient")
	getSystemMetrics     = user32.NewProc("GetSystemMetrics")
	systemParametersInfo = user32.NewProc("SystemParametersInfoW")
)

// dragged reports whether the mouse holds something: an edge, if a size
// changes. Checks say so themselves.
var dragged = func() bool {
	left := uintptr(1) // VK_LBUTTON, by the hand
	if swapped, _, _ := getSystemMetrics.Call(23); swapped != 0 {
		left = 2
	}
	r, _, _ := getAsyncKeyState.Call(left)
	return r&0x8000 != 0
}

type clock struct{ stop *atomic.Bool } // of what has the page paint

func (v *view) draws() {}
func (v *view) drawn() {}

// refresh keeps the page's pictures in step with the screen it's on, while it's
// seen. The engine's timer drifts against it, so it's told of a refresh now and
// then.
func (v *view) refresh(seen bool) {
	if seen == v.seen {
		return
	}
	v.seen, v.hz = seen, 0
	if v.clock.stop != nil {
		v.clock.stop.Store(true)
		v.clock.stop = nil
	}
	if !seen {
		return
	}
	stop := &atomic.Bool{}
	v.clock.stop = stop
	to, k, window := v.p.on, command(wire.Tick, v.p.id), uintptr(0)
	if w := v.p.e.o.Window; w != nil && w() != nil {
		window = w().NativeHandle()
	}
	crash.Go(func() {
		const often = 30
		var screen com.Object
		var of uintptr
		for !stop.Load() {
			if on := com.MonitorOf(window); on != of || screen == 0 {
				screen.Release()
				screen, of = com.ScreenOf(on), on
			}
			k.Hz = com.Refreshes(screen)
			com.WaitForRefresh(screen)
			to.send(k)
			time.Sleep((often - 1) * time.Second / time.Duration(k.Hz))
		}
		screen.Release()
	})
}

// wheelLines is how many lines a notch of the wheel scrolls, by the user's
// settings.
func wheelLines() float64 {
	var n uint32
	systemParametersInfo.Call(0x68, 0, uintptr(unsafe.Pointer(&n)), 0) // SPI_GETWHEELSCROLLLINES
	if n == 0 || n > 100 {
		return 3 // none, or a screen
	}
	return float64(n)
}

// notch is what CEF has for a wheel's scroll of 1: 120 a notch, back from the
// app's 33 points a line. Chromium counts the lines itself.
func notch() float64 { return 120 / (33 * wheelLines()) }

// swipes: Windows has no setting that takes two fingers from the browsers.
func swipes() bool { return true }

type drags struct{ files []string }

func (v *view) takesFiles(el ui.Element) {
	el.OnDataDrop(transfer.DropOptions{Formats: []transfer.Format{transfer.FileList}}, v.dropped).OnDataDragOver(v.dragged)
}

// dragged is files over the page, from elsewhere. Windows says so once, so where
// they are is asked for again and again; and which they are only as they're
// dropped. Pages don't hear that before either: they get one without a name.
func (v *view) dragged(_ transfer.Offer, over bool) {
	if over {
		v.drags.files = []string{`C:\file`}
		underPointer(v)
		v.drag("enter")
		v.follow()
	} else if v.drags.files != nil {
		v.drags.files = nil
		v.drag("leave")
	}
}

func (v *view) follow() {
	if v.drags.files == nil || v.c == nil {
		return
	}
	underPointer(v)
	v.drag("over")
	v.c.After(30*time.Millisecond, v.follow)
}

// dropped comes after dragged's last.
func (v *view) dropped(d transfer.Drop) {
	files, err := d.Data.Files()
	if err != nil || len(files) == 0 || v.c == nil {
		return
	}
	v.drags.files = files
	underPointer(v)
	v.drag("enter")
	v.drag("over")
	v.drags.files = nil
	v.c.After(60*time.Millisecond, func() { v.drag("drop") }) // the page says meanwhile that it takes them
}

var underPointer = (*view).under // checks say another

// under notes where the pointer is while Windows tells only of what it drags.
func (v *view) under() {
	if v.c == nil || v.p.e.o.Window == nil {
		return
	}
	w := v.p.e.o.Window()
	if w == nil {
		return
	}
	var at struct{ X, Y int32 }
	if ok, _, _ := getCursorPos.Call(uintptr(unsafe.Pointer(&at))); ok == 0 {
		return
	}
	if ok, _, _ := screenToClient.Call(w.NativeHandle(), uintptr(unsafe.Pointer(&at))); ok != 0 {
		v.last = point{float64(at.X)/v.dots - float64(v.box.X)*v.zoom, float64(at.Y)/v.dots - float64(v.box.Y)*v.zoom}
	}
}

type typing struct{ mods uint32 } // of the last key

// The text that's typed (ui.TextClient). Windows tells of a key first, and of
// the text it types, if any, after it.

func (v *view) InsertText(text string, _ bool, _, _ int) {
	if v.p == nil {
		return
	}
	u := utf16.Encode([]rune(text))
	if v.marked != "" || len(u) > 1 { // an input method's, or a character that no key has
		v.commit(text)
		return
	}
	for _, x := range u {
		v.typed(x)
	}
}

func (v *view) Compose(text string, caret int, _ bool, _, _ int) {
	if v.p != nil && (text != "" || v.marked != "") {
		v.compose(text, caret)
	}
}

func (v *view) keyDown(ev ui.KeyEvent) bool {
	if v.p == nil {
		return false
	}
	if v.mine(ev) {
		return true
	}
	if ev.Mods == ui.Alt && (ev.Key == ui.KeyF4 || ev.Key == ui.KeySpace) {
		return false // the window's
	}
	k := v.key(ev, true)
	v.p.send(k)
	if k.VK == vkReturn {
		v.enter(ev.Mods)
	}
	// Ctrl and Alt are AltGr too, and what it types comes only if nobody took
	// the key.
	return ev.Mods&(ui.Ctrl|ui.Alt) != ui.Ctrl|ui.Alt
}

func (v *view) keyUp(ev ui.KeyEvent) bool {
	if v.p == nil {
		return false
	}
	v.p.send(v.key(ev, false))
	return false
}
