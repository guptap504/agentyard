package browser

import (
	"math"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo"
	gpu "github.com/egoist/mygo/native"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/guptap504/agentyard/desktop/browser/com"
	"github.com/guptap504/agentyard/desktop/browser/wire"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/crash"
)

type point struct{ X, Y float64 }

// view shows a page in an element of the window's, which paints what the engine
// last painted as it paints the rest: both change in the same frame. It gives
// the page the element's mouse and keys.
type view struct {
	room
	c    *ui.Context // of the window it's in, nil while it's in none
	el   ui.Element
	zoom float64 // points of the page in one of the element's, which the app may have larger
	box  ui.Rect // the element's
	x, y int     // the page's place, in its points
	dots float64 // pixels in one of them, there

	hidden bool // the window is
	dark   bool
	stop   *atomic.Bool // of what has the page paint

	pictures map[int32]picture // by number
	order    [2][]int32        // the page's and the list's, oldest first
	paper    [2]*gpu.Texture
	now      [2]wire.Frame // what's in them
	listed   bool          // a drop-down is open

	buttons uint32 // held, as CEF's flags
	inside  bool   // the pointer is over the page
	last    point  // it was there
	cursor  *ui.Signal[s.CursorShape]
	hint    *ui.Signal[string]
	rest    point // of scrolling, less than CEF counts
	swipe   swipe
	at      point    // of the last right click, in the window
	pinch   func()   // ends one, once no more of it comes
	files   []string // dragged over the page

	focused bool   // the element has the keys
	keyed   bool   // and so has the page
	marked  string // what an input method is composing
	mods    uint32 // of the last key
	boxes   []wire.Box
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

// scaleOf is the screen's, without what the app itself makes larger. Checks say
// another.
var scaleOf = func(c *ui.Context) float64 { return float64(c.Scale().Peek()) }

// lastDots is v.dots of a view that was drawn: the next one's is likely the same.
var lastDots = 1.0

func newView(p *page) *view {
	v := &view{room: newRoom(p), zoom: 1, dots: 1, pictures: map[int32]picture{}, cursor: ui.NewSignal(s.CursorDefault), hint: ui.NewSignal("")}
	v.scale = lastDots
	v.again = v.look
	v.paper = [2]*gpu.Texture{gpu.NewTexture(), gpu.NewTexture()}
	return v
}

// bare sets what's there before the page's first picture, and where the view
// is larger than the last one.
func (v *view) bare(dark bool) {
	v.dark = dark
	v.el.Repaint()
}

func (v *view) close() {
	if v.p == nil {
		return
	}
	v.blank()
	v.refresh(false)
	v.p = nil
}

// focus is the element's own.
func (v *view) focus() {}

// element is the view, in the window that's being made.
func (v *view) element() ui.Element {
	c := ui.Current()
	hidden, active := c.WindowHidden(), c.WindowActive()
	el := ui.Box().
		Draw(v.draw).
		TextClient(v).FocusRing(false).
		OnKey(v.keyDown).
		OnKeyUp(v.keyUp).
		OnFocus(func(in bool) { v.focused = in; v.keys(active.Peek()) }).
		OnPointer(v.pressed).
		OnPointerMove(func(x, y float32) { v.moved(x, y, c.Modifiers()) }).
		OnHover(func(in bool) {
			if !in {
				v.left()
			}
		}).
		OnScroll(v.wheel).
		OnPinch(v.pinched).
		OnDataDrop(transfer.DropOptions{Formats: []transfer.Format{transfer.FileList}}, v.dropped).
		OnDataDragOver(v.dragged).
		Tooltip(v.hint).TooltipAtPointer().
		Style(s.Cursor(v.cursor))
	v.c, v.el, v.hidden = c, el, hidden.Peek()
	ui.Watch(hidden.Get, func(on, _ bool) {
		if v.el == el {
			v.hidden = on
			v.look()
		}
	})
	ui.Watch(active.Get, func(on, _ bool) {
		if v.el == el {
			v.keys(on)
		}
	})
	ui.OnCleanup(func() {
		if v.el != el {
			return // another shows it already
		}
		v.left()
		v.focused = false
		v.keys(false)
		v.c, v.el = nil, ui.Element{}
		v.look()
	})
	return el
}

// Shown hears each picture (a handle to a texture of Direct3D's) as it's
// shown, and the page's size in it, for checks (browser/check).
var Shown func(handle uintptr, f wire.Frame)

// frame shows a picture; given is new, or 0 for one that was given before.
func (v *view) frame(f wire.Frame, given uintptr) {
	if given != 0 {
		o := &v.order[min(f.Kind, 1)]
		v.pictures[f.Picture] = picture{given, gpu.ShareTexture(given)}
		// The engine has three of a kind, and makes new ones for another size.
		if *o = append(*o, f.Picture); len(*o) > 3 {
			release(v.pictures[(*o)[0]].handle)
			delete(v.pictures, (*o)[0])
			*o = (*o)[1:]
		}
	}
	if !v.shown {
		v.blank()
		return
	}
	if f.Kind == wire.FrameNoMore {
		v.listed = false
		v.paper[1].Clear()
		v.el.Repaint()
		return
	}
	pic, ok := v.pictures[f.Picture]
	if !ok || f.Scale == 0 {
		return // of before the view was hidden
	}
	v.now[f.Kind] = f
	v.paper[f.Kind].PresentDXGI(pic.shared, int(f.Wide), int(f.High), nil)
	v.el.Repaint()
	if f.Kind == wire.FramePopup {
		v.listed = true
		return
	}
	if Shown != nil {
		Shown(pic.handle, f)
	}
	if v.fitted(f) && !v.waits { // its place may have changed meanwhile
		v.look()
	}
}

// blank lets go of the pictures.
func (v *view) blank() {
	v.listed = false
	v.now = [2]wire.Frame{}
	for i := range v.paper {
		v.paper[i].Clear()
		v.order[i] = nil
	}
	for _, x := range v.pictures {
		release(x.handle)
	}
	clear(v.pictures)
	v.el.Repaint()
}

// draw paints the page in r. It's when the element's size is known, too, so a
// dragged edge waits here for the page's picture in the new one.
func (v *view) draw(p *ui.Painter, r ui.Rect) {
	if v.c == nil {
		return
	}
	dots, scale := float64(p.Scale()), scaleOf(v.c)
	if dots <= 0 || scale <= 0 {
		return
	}
	v.box, v.zoom, v.dots = r, dots/scale, scale
	lastDots = scale
	// Up to the last pixel, which a scale like 1.25 cuts a point in.
	v.x, v.y = int(math.Ceil(float64(r.W)*v.zoom-.01)), int(math.Ceil(float64(r.H)*v.zoom-.01))
	v.look()
	p.Clip(r, 0, func() {
		empty := s.RGB(255, 255, 255)
		if v.dark {
			empty = s.RGB(10, 10, 10)
		}
		p.Fill(r, empty, 0)
		// Texels are pixels, unless the page is still at another scale.
		at := func(i int) ui.Rect {
			f := v.now[i]
			k := float32(1)
			if f.Scale > 0 {
				k = float32(scale) / f.Scale / float32(dots)
			}
			return ui.Rect{X: r.X + float32(float64(f.X)/v.zoom), Y: r.Y + float32(float64(f.Y)/v.zoom), W: float32(f.Wide) * k, H: float32(f.High) * k}
		}
		p.Image(v.paper[0], at(0), ui.FillBox) // with nothing in it too: the first picture asks for a frame then
		if v.listed {
			f, a := v.now[1], at(1)
			p.Clip(ui.Rect{X: a.X, Y: a.Y, W: float32(float64(f.W) / v.zoom), H: float32(float64(f.H) / v.zoom)}, 0, func() { p.Image(v.paper[1], a, ui.FillBox) })
		}
		v.swipe.draw(p, r)
	})
}

// look tells the engine whether the page is seen, and how large.
func (v *view) look() {
	if v.p == nil {
		return
	}
	seen := v.c != nil && !v.hidden
	shown := seen || v.awake
	if !seen && v.awake && v.scale != 1 {
		v.scale = 1 // fewer pixels
		v.p.send(v.p.shape(wire.Size))
	}
	if v.c != nil && (seen || !v.awake) && v.x > 0 {
		v.fit(v.x, v.y, v.dots)
	}
	if v.refresh(seen); !seen && v.awake && v.hz != unseen {
		v.pace(unseen)
	}
	if shown == v.shown {
		return
	}
	v.shown = shown
	k := command(wire.Show, 0)
	k.On = shown
	v.p.send(k)
	if !shown {
		v.blank()
	}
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

// refresh keeps the page's pictures in step with the screen it's on, while it's
// seen. The engine's timer drifts against it, so it's told of a refresh now and
// then.
func (v *view) refresh(seen bool) {
	if seen == v.seen {
		return
	}
	v.seen, v.hz = seen, 0
	if v.stop != nil {
		v.stop.Store(true)
		v.stop = nil
	}
	if !seen {
		return
	}
	stop := &atomic.Bool{}
	v.stop = stop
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

func (v *view) tip(text string) { v.hint.Set(text) }

func (v *view) pointer(kind int) { v.cursor.Set(cursorOf(kind)) }

// menu shows the app's menu where the page was right-clicked.
func (v *view) menu(items []kit.MenuItem) {
	if len(items) == 0 || v.p == nil || v.p.e.o.Window == nil {
		return
	}
	if w := v.p.e.o.Window(); w != nil {
		mygo.NewMenu(native(items)).PopupAt(w, int(v.at.X), int(v.at.Y))
	}
}

// mouse is a command with where the pointer was last, and what's held.
func (v *view) mouse(do string, mods ui.Modifiers) wire.Command {
	k := command(do, 0)
	k.X, k.Y = int(v.last.X), int(v.last.Y)
	k.Mods = cefFlags(mods) | v.buttons
	return k
}

// to notes where the pointer is, x and y in the element's points.
func (v *view) to(x, y float32) { v.last = point{float64(x) * v.zoom, float64(y) * v.zoom} }

func (v *view) moved(x, y float32, mods ui.Modifiers) {
	if v.p == nil {
		return
	}
	v.inside = true
	v.to(x, y)
	v.p.send(v.mouse(wire.Move, mods))
}

func (v *view) left() {
	if v.inside && v.p != nil {
		v.inside = false
		v.p.send(v.mouse(wire.Leave, 0))
	}
}

var held = [3]uint32{cefLeft, cefMiddle, cefRight}

func (v *view) pressed(ev ui.PointerEvent) {
	if v.p == nil {
		return
	}
	n := [3]int{0, 2, 1}[min(max(ev.Button, 0), 2)]
	switch ev.Kind {
	case ui.PointerMove:
		v.moved(ev.X, ev.Y, ev.Mods)
	case ui.PointerPress, ui.PointerRelease:
		down := ev.Kind == ui.PointerPress
		v.to(ev.X, ev.Y)
		if down {
			v.p.el.Focus()
			v.buttons |= held[n]
			if n == 2 {
				v.at = point{float64(ev.Window.X) * v.zoom, float64(ev.Window.Y) * v.zoom}
			}
		}
		k := v.mouse(wire.Click, ev.Mods)
		k.Button, k.On, k.Clicks = n, down, ev.Clicks
		v.p.send(k)
		if !down {
			v.buttons &^= held[n]
		}
	case ui.PointerCancel: // another window took the mouse
		v.buttons = 0
		v.p.send(v.mouse(wire.Lost, 0))
	}
}

// wheelLines is how many lines a notch of the wheel scrolls, by the user's
// settings.
func wheelLines() float64 {
	var n uint32
	systemParametersInfo.Call(0x68, 0, ptr(&n), 0) // SPI_GETWHEELSCROLLLINES
	if n == 0 || n > 100 {
		return 3 // none, or a screen
	}
	return float64(n)
}

func (v *view) wheel(ev ui.ScrollEvent) bool {
	if v.p == nil {
		return false
	}
	v.to(ev.X, ev.Y)
	dx, dy := -float64(ev.DX)*v.zoom, -float64(ev.DY)*v.zoom
	k := v.mouse(wire.Wheel, ev.Mods)
	if ev.Precise {
		if v.touched(ev, dx, dy) {
			return true
		}
		k.Mods |= cefPrecise
	} else {
		if ev.Mods&ui.Shift != 0 && dx == 0 {
			dx, dy = dy, 0
		}
		// Back into the wheel's own measure, 120 a notch, from the app's 33
		// points a line: Chromium counts the lines itself.
		by := 120 / (33 * v.zoom * wheelLines())
		dx, dy = dx*by, dy*by
	}
	v.rest.X, v.rest.Y = v.rest.X+dx, v.rest.Y+dy
	x, y := math.Trunc(v.rest.X), math.Trunc(v.rest.Y)
	v.rest.X, v.rest.Y = v.rest.X-x, v.rest.Y-y
	if k.DX, k.DY = int(x), int(y); k.DX != 0 || k.DY != 0 {
		v.p.send(k)
	}
	return true
}

// touched takes what a touchpad scrolls if it's a swipe.
func (v *view) touched(ev ui.ScrollEvent, dx, dy float64) bool {
	now := scrollOn
	switch {
	case ev.Momentum:
		now = scrollFling
	case ev.Phase == ui.ScrollBegan:
		now = scrollBegan
	case ev.Phase == ui.ScrollEnded:
		now = scrollEnded
	case ev.Phase == ui.ScrollCanceled:
		now = scrollCancelled
	case ev.Phase == ui.ScrollNoPhase:
		return false
	}
	return v.sideways(now, dx, dy)
}

// swipes: Windows has no setting that takes two fingers from the browsers.
func swipes() bool { return true }

// swipe is one, and how it shows.
type swipe struct {
	travels
	part float64
}

func (v *view) swiping(part float64) { v.swipe.part = part; v.el.Repaint() }
func (v *view) unswipe()             { v.swipe.part = 0; v.el.Repaint() }

// draw is a circle that comes in from the side.
func (w *swipe) draw(p *ui.Painter, r ui.Rect) {
	if w.part == 0 {
		return
	}
	const size, arrow = 40, 20
	at, what := r.X+float32(w.part)*(size+16)-size, icon.ArrowLeft
	if w.way < 0 {
		at, what = r.X+r.W-(at-r.X)-size, icon.ArrowRight
	}
	color := s.RGBA(64, 64, 64, .85)
	if w.part == 1 {
		color = s.RGB(0, 103, 192)
	}
	y := r.Y + (r.H-size)/2
	p.Fill(ui.Rect{X: at, Y: y, W: size, H: size}, color, size/2)
	p.Icon(what, ui.Rect{X: at + (size-arrow)/2, Y: y + (size-arrow)/2, W: arrow, H: arrow}, s.RGB(255, 255, 255))
}

// pinched is two fingers on a touchpad. Nothing says when they let go.
func (v *view) pinched(ev ui.Pinch) {
	if v.p == nil || v.c == nil {
		return
	}
	v.to(ev.X, ev.Y)
	k := v.mouse(wire.Pinch, 0)
	k.On, k.Zoom = true, max(float64(ev.Scale), .1)
	v.p.send(k)
	if v.pinch != nil {
		v.pinch()
	}
	v.pinch = v.c.After(200*time.Millisecond, func() {
		v.pinch = nil
		if v.p != nil {
			k.On = false
			v.p.send(k)
		}
	})
}

// dragged is files over the page, from elsewhere. Windows says so once, so where
// they are is asked for again and again; and which they are only as they're
// dropped. Pages don't hear that before either: they get one without a name.
func (v *view) dragged(_ transfer.Offer, over bool) {
	if over {
		v.files = []string{`C:\file`}
		v.drag("enter")
		v.follow()
	} else if v.files != nil {
		v.files = nil
		v.drag("leave")
	}
}

func (v *view) follow() {
	if v.files == nil || v.c == nil {
		return
	}
	v.drag("over")
	v.c.After(30*time.Millisecond, v.follow)
}

// dropped comes after dragged's last.
func (v *view) dropped(d transfer.Drop) {
	files, err := d.Data.Files()
	if err != nil || len(files) == 0 || v.c == nil {
		return
	}
	v.files = files
	v.drag("enter")
	v.drag("over")
	v.files = nil
	v.c.After(60*time.Millisecond, func() { v.drag("drop") }) // the page says meanwhile that it takes them
}

func (v *view) drag(how string) {
	if v.p == nil {
		return
	}
	underPointer(v)
	k := v.mouse(wire.Drag, 0)
	k.Text = how
	if how == "enter" {
		k.Files = v.files
	}
	v.p.send(k)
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
	if ok, _, _ := getCursorPos.Call(ptr(&at)); ok == 0 {
		return
	}
	if ok, _, _ := screenToClient.Call(w.NativeHandle(), ptr(&at)); ok != 0 {
		v.last = point{float64(at.X)/v.dots - float64(v.box.X)*v.zoom, float64(at.Y)/v.dots - float64(v.box.Y)*v.zoom}
	}
}

// The text that's typed (ui.TextClient). Windows tells of a key first, and of
// the text it types, if any, after it.

func (v *view) InsertText(text string, _ bool, _, _ int) {
	if v.p == nil {
		return
	}
	u := utf16.Encode([]rune(text))
	if v.marked != "" || len(u) > 1 { // an input method's, or a character that no key has
		v.marked = ""
		k := command(wire.Commit, 0)
		k.Text = text
		v.p.send(k)
		return
	}
	for _, x := range u {
		v.typed(x)
	}
}

func (v *view) typed(unit uint16) {
	k := command(wire.Type, 0)
	k.Char, k.Plain, k.Mods = unit, unit, v.mods
	if k.Mods&(cefControl|cefAlt) == cefControl|cefAlt { // AltGr
		k.Mods &^= cefControl | cefAlt
	}
	v.p.send(k)
}

func (v *view) Compose(text string, caret int, _ bool, _, _ int) {
	if v.p == nil || text == "" && v.marked == "" {
		return
	}
	v.marked = text
	k := command(wire.Compose, 0)
	k.Text = text
	r := []rune(text)
	k.Start = len(utf16.Encode(r[:min(max(caret, 0), len(r))]))
	v.p.send(k)
}

func (v *view) EndComposition() { v.Compose("", 0, false, 0, 0) }

func (v *view) TextInputState() ui.TextInputState {
	b := wire.Box{X: int(v.last.X), Y: int(v.last.Y), H: 20} // where the user clicked, until Chromium says
	if n := len(v.boxes); n > 0 && v.marked != "" {
		b = v.boxes[0] // the list of words is below their start
	}
	k := func(n int) float32 { return float32(float64(n) / v.zoom) }
	return ui.TextInputState{Caret: ui.Rect{X: v.box.X + k(b.X), Y: v.box.Y + k(b.Y), W: 1, H: k(b.H)}, Multiline: true}
}

// keys has the page have the keyboard while the element does, and its window.
func (v *view) keys(active bool) {
	if on := v.focused && active; on != v.keyed && v.p != nil {
		v.keyed = on
		k := command(wire.Focus, 0)
		k.On = on
		v.p.send(k)
	}
}

func (v *view) keyDown(ev ui.KeyEvent) bool {
	if v.p == nil {
		return false
	}
	if o := v.p.o.Key; o != nil && v.marked == "" && o(ev.Mods, ev.Key) {
		return true
	}
	if v.p == nil { // the shortcut closed it
		return true
	}
	switch {
	case ev.Mods == ui.Alt && (ev.Key == ui.KeyF4 || ev.Key == ui.KeySpace):
		return false // the window's
	case ev.Key == ui.KeyBack: // a mouse's side buttons come as these too
		v.p.Back()
		return true
	case ev.Key == ui.KeyForward:
		v.p.Forward()
		return true
	}
	k := v.key(ev, true)
	v.p.send(k)
	if k.VK == vkReturn { // the one that types without a text
		c := uint16('\r')
		if ev.Mods&ui.Ctrl != 0 {
			c = '\n'
		}
		v.typed(c)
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

func (v *view) key(ev ui.KeyEvent, down bool) wire.Command {
	k := command(wire.Key, 0)
	k.On, k.Mods = down, cefFlags(ev.Mods)
	if ev.Repeat {
		k.Mods |= cefRepeat
	}
	k.VK, k.Native = keyOf(ev, down)
	if ev.Code >= ui.CodeNumLock && ev.Code <= ui.CodeNumpadDecimal {
		k.Mods |= cefKeypad
	}
	v.mods = k.Mods
	return k
}
