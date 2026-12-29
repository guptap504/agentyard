package browser

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/native" // ui.NativeView needs it
	"github.com/guptap504/agentyard/desktop/browser/wire"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

type (
	id    = objc.ID
	point struct{ X, Y float64 }
	rect  struct{ X, Y, W, H float64 }
	span  struct{ At, Len uint }
)

const notFound = uint(math.MaxInt64) // NSNotFound

func sel(n string) objc.SEL            { return objc.RegisterName(n) }
func class(n string) id                { return id(objc.GetClass(n)) }
func send(o id, s string, a ...any) id { return o.Send(sel(s), a...) }
func text(s string) id                 { return send(class("NSString"), "stringWithUTF8String:", s) }
func has(o id, s string) bool          { return objc.Send[bool](o, sel("respondsToSelector:"), sel(s)) }

func goText(s id) string {
	if s == 0 {
		return ""
	}
	if objc.Send[bool](s, sel("isKindOfClass:"), class("NSAttributedString")) {
		s = send(s, "string")
	}
	return objc.Send[string](s, sel("UTF8String"))
}

// view is an NSView that shows a page and gives it the mouse and the keys. A
// layer of it has what the engine last painted, another an open drop-down.
type view struct {
	p          *page // nil once closed
	v          id
	page, list id // CALayer
	area       id // NSTrackingArea

	w, h  int
	scale float64
	shown bool
	awake bool // it paints though nobody sees it (page.Awake)
	link  id   // CADisplayLink: the refreshes of the screen it's on
	seen  bool
	beats int // refreshes until the engine hears of one
	hz    int // the screen's, as it knows

	resized time.Time // when its room last changed
	hold    time.Time // it's sliding until then
	settled *time.Timer
	fitting time.Time // it got a size then that no picture has yet
	late    int       // sizes in a row that an edge that's dragged waited for in vain
	waits   bool      // it does now

	pictures map[int32]uintptr // by number
	order    [2][]int32        // the page's and the list's, oldest first
	buttons  uint32            // held, as CEF's flags
	inside   bool              // the pointer is over the page
	cursor   int               // the page's
	rest     point             // of scrolling, less than a point
	swipe    swipe
	boxes    []wire.Box // of what's being composed
	at       point      // of the last right click, in the window's page area
	typing   *typing    // in keyDown:
	marked   string     // what an input method is composing
	chosen   span       // in marked
}

// typing is what an input method made of a key.
type typing struct {
	text     string
	instead  span // of what's there
	composed bool // it set or ended marked text
	commands []string
}

var kitOnce sync.Once

var (
	views      = map[id]*view{}
	superSize  func(of unsafe.Pointer, cmd objc.SEL, size point)
	superEvent func(of unsafe.Pointer, cmd objc.SEL, ev id)
	cfRelease  func(uintptr)

	selectorText func(objc.SEL) uintptr // NSStringFromSelector
)

func release(picture uintptr) {
	if picture != 0 {
		cfRelease(picture)
	}
}

// newView makes the view, hidden until an element shows it.
func newView(p *page) *view {
	kitOnce.Do(register)
	v := &view{p: p, w: 1000, h: 700, scale: 2, pictures: map[int32]uintptr{}}
	v.v = send(send(class("AgentyardPageView"), "alloc"), "init")
	views[v.v] = v
	send(v.v, "setWantsLayer:", true)
	layer := send(v.v, "layer")
	for _, l := range []*id{&v.page, &v.list} {
		*l = send(send(class("CALayer"), "alloc"), "init")
		send(*l, "setAnchorPoint:", point{})
		send(layer, "addSublayer:", *l)
	}
	send(v.list, "setHidden:", true)
	send(v.v, "registerForDraggedTypes:", send(class("NSArray"), "arrayWithObject:", text("public.file-url")))
	return v
}

// bare sets what's there before the page's first picture, and where the view
// is larger than the last one: white, or the app's dark. It would be a hole
// in the window's content otherwise.
func (v *view) bare(dark bool) {
	if v.v == 0 {
		return
	}
	white := 1.0
	if dark {
		white = 10.0 / 255
	}
	still(func() {
		send(send(v.v, "layer"), "setBackgroundColor:", send(send(class("NSColor"), "colorWithSRGBRed:green:blue:alpha:", white, white, white, 1.0), "CGColor"))
	})
}

// NativeView is for ui.NativeView.
func (v *view) NativeView() uintptr { return uintptr(v.v) }

func (v *view) close() {
	if v.p == nil {
		return
	}
	v.p = nil
	v.blank()
	v.unswipe()
	delete(views, v.v)
	send(send(class("NSNotificationCenter"), "defaultCenter"), "removeObserver:", v.v)
	if v.link != 0 {
		send(v.link, "invalidate") // it keeps the view
		send(v.link, "release")
		v.link = 0
	}
	send(v.v, "removeFromSuperview")
	send(v.page, "release")
	send(v.list, "release")
	send(v.v, "autorelease") // it may be handling an event
	v.v = 0
}

func (v *view) focus() {
	if w := send(v.v, "window"); w != 0 {
		send(w, "makeFirstResponder:", v.v)
	}
}

// still makes changes to layers without animating them.
func still(f func()) {
	send(class("CATransaction"), "begin")
	send(class("CATransaction"), "setDisableActions:", true)
	f()
	send(class("CATransaction"), "commit")
}

// Shown hears each picture (an IOSurfaceRef) as it's shown, and the size it's
// of, for checks (browser/check).
var Shown func(surface uintptr, w, h int)

// frame shows a picture; picture is new, or 0 for one that was given before.
func (v *view) frame(f wire.Frame, picture uintptr) {
	if picture != 0 {
		o := &v.order[min(f.Kind, 1)]
		v.pictures[f.Picture] = picture
		// The engine has three of a kind, and makes new ones for another size.
		if *o = append(*o, f.Picture); len(*o) > 3 {
			release(v.pictures[(*o)[0]])
			delete(v.pictures, (*o)[0])
			*o = (*o)[1:]
		}
	}
	if !v.shown {
		v.blank()
		return
	}
	now, late := v.pictures[f.Picture], false
	still(func() {
		switch f.Kind {
		case wire.FramePage:
			if now == 0 {
				return // of before the view was hidden
			}
			send(v.page, "setBounds:", rect{0, 0, float64(f.W), float64(f.H)})
			// The layer looks at its contents again only for others.
			send(v.page, "setContents:", id(0))
			send(v.page, "setContents:", id(now))
			if Shown != nil {
				Shown(now, int(f.W), int(f.H))
			}
			if int(f.W) == v.w && int(f.H) == v.h && !v.fitting.IsZero() {
				v.fitting, v.resized = time.Time{}, time.Now()
				late = true
			}
		case wire.FramePopup:
			if now == 0 {
				return
			}
			send(v.list, "setFrame:", rect{float64(f.X), float64(f.Y), float64(f.W), float64(f.H)})
			send(v.list, "setContents:", id(0))
			send(v.list, "setContents:", id(now))
			send(v.list, "setHidden:", false)
		case wire.FrameNoMore:
			send(v.list, "setHidden:", true)
			send(v.list, "setContents:", id(0))
		}
	})
	if late && !v.waits { // its room may have changed meanwhile
		v.look()
	}
}

// blank lets go of the pictures.
func (v *view) blank() {
	still(func() {
		send(v.page, "setContents:", id(0))
		send(v.list, "setContents:", id(0))
		send(v.list, "setHidden:", true)
	})
	for _, s := range v.pictures {
		release(s)
	}
	clear(v.pictures)
	v.order = [2][]int32{}
}

// unseen is how many pictures a second a page gets that nobody sees, for an
// agent that uses it.
const unseen = 15

// look tells the engine whether the page is seen, and how large.
func (v *view) look() {
	if v.p == nil {
		return
	}
	w := send(v.v, "window")
	const visible = 1 << 1 // NSWindowOcclusionStateVisible
	seen := w != 0 && objc.Send[uint64](w, sel("occlusionState"))&visible != 0
	shown := seen || v.awake
	if !seen && v.awake && v.scale != 1 {
		v.scale = 1 // a quarter of the pixels
		v.p.send(v.p.shape(wire.Size))
	}
	if w != 0 && (seen || !v.awake) {
		size := objc.Send[rect](v.v, sel("bounds"))
		scale := objc.Send[float64](w, sel("backingScaleFactor"))
		if x, y := int(size.W), int(size.H); x > 0 && y > 0 && (scale != v.scale || (x != v.w || y != v.h) && v.fits()) {
			v.w, v.h, v.scale = x, y, scale
			v.fitting = time.Now()
			v.p.send(v.p.shape(wire.Size))
			v.together()
		}
	}
	if v.refresh(seen); !seen && v.awake && v.hz != unseen {
		v.hz = unseen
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

// A page that's laid out anew at every step of a slide stutters, and is late
// for most of them. It's laid out for the first and the last.
const (
	slides = 250 * time.Millisecond // and a little more than the sidebar's
	quiet  = 60 * time.Millisecond  // without a step: it's over
)

// fits reports whether the page takes its room's new size now. If not, it
// does when that no longer changes. Someone who drags an edge sees it follow.
func (v *view) fits() bool {
	now := time.Now()
	first := now.Sub(v.resized) > slides && now.After(v.hold)
	v.resized = now
	if first {
		v.late = 0
	}
	if !v.shown || first || dragged() && (v.late < tooLate || now.Sub(v.fitting) > slides) { // to a slow page one at a time: more would only wait in line
		return true
	}
	v.settle()
	return false
}

func dragged() bool {
	return objc.Send[uint](class("NSEvent"), sel("pressedMouseButtons")) != 0
}

// together has the edge that's dragged wait for the page's picture in the new
// size, so that both change at the same refresh, as Chrome's do.
func (v *view) together() {
	if !v.shown || v.late >= tooLate || !dragged() {
		return
	}
	v.waits = true
	if v.p.on.await(patience, func() bool { return v.p == nil || v.fitting.IsZero() }) {
		v.late = 0
	} else {
		v.late++
	}
	v.waits = false
}

// patience is how long an edge waits. A page that takes longer tooLate times
// in a row follows the edge instead.
const (
	patience = 60 * time.Millisecond
	tooLate  = 3
)

// settle looks at the size again once it's still.
func (v *view) settle() {
	if v.settled != nil {
		v.settled.Stop()
	}
	v.settled = time.AfterFunc(max(quiet, time.Until(v.hold)), func() {
		mygo.RunOnMain(func() {
			v.resized, v.hold = time.Time{}, time.Time{}
			v.look()
		})
	})
}

// slide is before the room gets wider by so much, or narrower. A wider page
// is laid out for all of it at once, and the slide uncovers it.
func (v *view) slide(by int) {
	if !v.seen {
		return
	}
	v.hold = time.Now().Add(slides)
	if by > 0 {
		v.w += by
		v.p.send(v.p.shape(wire.Size))
	}
	v.settle()
}

// refresh keeps the page's pictures in step with the screen it's on, while
// it's seen.
func (v *view) refresh(seen bool) {
	if seen == v.seen {
		return
	}
	v.seen, v.beats = seen, 0
	if !has(v.v, "displayLinkWithTarget:selector:") { // before macOS 14
		if v.hz = 60; seen {
			v.pace(v.hz)
		}
		return
	}
	if v.link == 0 {
		v.link = send(send(v.v, "displayLinkWithTarget:selector:", v.v, sel("agentyardTick:")), "retain")
		send(v.link, "addToRunLoop:forMode:", send(class("NSRunLoop"), "mainRunLoop"), text("kCFRunLoopCommonModes"))
	}
	send(v.link, "setPaused:", !seen)
}

// beat is a refresh of the screen's. The engine's timer drifts against it, so
// it's told of one now and then, of one that this hears of in time.
func (v *view) beat(link id) {
	const often, late = 30, .002
	at := objc.Send[float64](link, sel("timestamp"))
	hz := int(math.Round(1 / max(objc.Send[float64](link, sel("targetTimestamp"))-at, .001)))
	v.beats--
	if v.beats > 0 && hz == v.hz {
		return
	}
	if up := objc.Send[float64](send(class("NSProcessInfo"), "processInfo"), sel("systemUptime")); up-at > late && v.beats > -often {
		return
	}
	v.beats, v.hz = often, hz
	v.pace(hz)
}

func (v *view) pace(hz int) {
	k := command(wire.Tick, 0)
	k.Hz = hz
	v.p.send(k)
}

func (v *view) tip(s string) {
	t := id(0)
	if s != "" {
		t = text(s)
	}
	send(v.v, "setToolTip:", t)
}

func (v *view) pointer(kind int) {
	v.cursor = kind
	if v.inside {
		v.point()
	}
}

func (v *view) point() {
	if v.cursor == noCursor {
		send(class("NSCursor"), "setHiddenUntilMouseMoves:", true)
		return
	}
	n := cursors[v.cursor]
	c := class("NSCursor")
	if n == "" || !has(c, n) {
		n = "arrowCursor"
	}
	send(send(c, n), "set")
}

// menu shows the app's menu where the page was right-clicked.
func (v *view) menu(items []kit.MenuItem) {
	if len(items) == 0 || v.p == nil || v.p.e.o.Window == nil {
		return
	}
	if w := v.p.e.o.Window(); w != nil {
		mygo.NewMenu(native(items)).PopupAt(w, int(v.at.X), int(v.at.Y))
	}
}

// mouse is a command with where an event was and what's held.
func (v *view) mouse(do string, ev id) wire.Command {
	at := objc.Send[point](v.v, sel("convertPoint:fromView:"), objc.Send[point](ev, sel("locationInWindow")), id(0))
	k := command(do, 0)
	k.X, k.Y = int(at.X), int(at.Y)
	k.Mods = cefFlags(objc.Send[uint64](ev, sel("modifierFlags"))) | v.buttons
	return k
}

// under reports whether the event is over the page, not over something of the
// app's in front of it.
func (v *view) under(ev id) bool {
	w := send(v.v, "window")
	if w == 0 {
		return false
	}
	c := send(w, "contentView")
	at := objc.Send[point](send(c, "superview"), sel("convertPoint:fromView:"), objc.Send[point](ev, sel("locationInWindow")), id(0))
	return objc.Send[id](c, sel("hitTest:"), at) == v.v
}

func (v *view) moved(ev id) {
	if !v.under(ev) {
		v.left(ev)
		return
	}
	if !v.inside {
		v.inside = true
	}
	v.point()
	v.p.send(v.mouse(wire.Move, ev))
}

func (v *view) left(ev id) {
	if v.inside {
		v.inside = false
		v.p.send(v.mouse(wire.Leave, ev))
	}
}

var held = [3]uint32{cefLeft, cefMiddle, cefRight}

func (v *view) button(n int, down bool) func(ev id) {
	return func(ev id) {
		if down {
			send(send(v.v, "window"), "makeFirstResponder:", v.v)
			v.buttons |= held[n]
			if n == 2 {
				c := send(send(v.v, "window"), "contentView")
				at := objc.Send[point](c, sel("convertPoint:fromView:"), objc.Send[point](ev, sel("locationInWindow")), id(0))
				if !objc.Send[bool](c, sel("isFlipped")) {
					at.Y = objc.Send[rect](c, sel("bounds")).H - at.Y
				}
				v.at = at
			}
		}
		k := v.mouse(wire.Click, ev)
		k.Button, k.On, k.Clicks = n, down, objc.Send[int](ev, sel("clickCount"))
		v.p.send(k)
		if !down {
			v.buttons &^= held[n]
		}
	}
}

func (v *view) wheel(ev id) {
	if v.swiped(ev) {
		return
	}
	k := v.mouse(wire.Wheel, ev)
	d := point{objc.Send[float64](ev, sel("scrollingDeltaX")), objc.Send[float64](ev, sel("scrollingDeltaY"))}
	if objc.Send[bool](ev, sel("hasPreciseScrollingDeltas")) {
		k.Mods |= cefPrecise
	} else { // a wheel's lines, as large as Chromium's own
		d.X, d.Y = d.X*40, d.Y*40
	}
	v.rest.X, v.rest.Y = v.rest.X+d.X, v.rest.Y+d.Y
	x, y := math.Trunc(v.rest.X), math.Trunc(v.rest.Y)
	v.rest.X, v.rest.Y = v.rest.X-x, v.rest.Y-y
	if k.DX, k.DY = int(x), int(y); k.DX != 0 || k.DY != 0 {
		v.p.send(k)
	}
}

// first is a string's first UTF-16 unit.
func first(s id) uint16 {
	if s == 0 || objc.Send[uint](s, sel("length")) == 0 {
		return 0
	}
	return objc.Send[uint16](s, sel("characterAtIndex:"), uint(0))
}

func (v *view) key(ev id, down bool) wire.Command {
	k := command(wire.Key, 0)
	flags := objc.Send[uint64](ev, sel("modifierFlags"))
	k.On, k.Mods, k.Native = down, cefFlags(flags), int(objc.Send[uint16](ev, sel("keyCode")))
	k.Char, k.Plain = first(send(ev, "characters")), first(send(ev, "charactersIgnoringModifiers"))
	if down && objc.Send[bool](ev, sel("isARepeat")) {
		k.Mods |= cefRepeat
	}
	// Keys without a character have one of Apple's own, from F700.
	k.Typed = k.Char != 0 && k.Char < 0xf700 && flags&flagCommand == 0
	return k
}

func (v *view) keyDown(ev id) {
	flags := objc.Send[uint64](ev, sel("modifierFlags"))
	if o := v.p.o.Key; o != nil && v.marked == "" && o(modifiers(flags), keyOf(objc.Send[uint16](ev, sel("keyCode")), goText(send(ev, "charactersIgnoringModifiers")))) {
		return
	}
	if v.p == nil { // the shortcut closed it
		return
	}
	k := v.key(ev, true)
	if _, moves := codes[uint16(k.Native)]; flags&flagCommand != 0 && !moves {
		v.p.send(k)
		return
	}
	// The input method first: it may hold the key, compose with it, or make
	// other text of it.
	was := v.marked
	t := &typing{instead: span{notFound, 0}}
	v.typing = t
	send(send(v.v, "inputContext"), "handleEvent:", ev)
	v.typing = nil
	switch one := len([]rune(t.text)) == 1 && t.instead.At == notFound; {
	case was == "" && v.marked == "" && (t.text == "" && !t.composed || one):
		if one {
			if u := []rune(t.text)[0]; u < 0x10000 {
				k.Char, k.Typed = uint16(u), true
			} else {
				v.commit(t.text, t.instead)
				return
			}
		}
		k.Commands = t.commands
		v.p.send(k)
		return
	case t.text != "":
		v.commit(t.text, t.instead)
	}
	if v.marked != was && (v.marked != "" || t.text == "") {
		v.compose()
	}
}

func (v *view) commit(s string, instead span) {
	k := command(wire.Commit, 0)
	k.Text = s
	if instead.At != notFound {
		k.Back, k.Start, k.Len = true, int(instead.At), int(instead.Len)
	}
	v.p.send(k)
}

func (v *view) compose() {
	k := command(wire.Compose, 0)
	k.Text = v.marked
	if v.chosen.At != notFound {
		k.Start, k.Len = int(v.chosen.At), int(v.chosen.Len)
	}
	v.p.send(k)
}

// edit sends an editing command of the Edit menu or of another app.
func (v *view) edit(what string) {
	k := command(wire.Edit, 0)
	k.Text = what
	v.p.send(k)
}

// drag is files dragged over the page from elsewhere.
func (v *view) drag(info id, how string) {
	at := objc.Send[point](v.v, sel("convertPoint:fromView:"), objc.Send[point](info, sel("draggingLocation")), id(0))
	k := command(wire.Drag, 0)
	k.Text, k.X, k.Y = how, int(at.X), int(at.Y)
	if how == "enter" {
		l := send(send(info, "draggingPasteboard"), "propertyListForType:", text("NSFilenamesPboardType"))
		if l != 0 {
			for i := range objc.Send[uint](l, sel("count")) {
				k.Files = append(k.Files, goText(send(l, "objectAtIndex:", i)))
			}
		}
	}
	v.p.send(k)
}

func register() {
	must := func(err error) {
		if err != nil {
			panic(fmt.Sprintf("the browser's view: %v", err))
		}
	}
	open := func(path string) uintptr {
		l, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		must(err)
		return l
	}
	oc := open("/usr/lib/libobjc.A.dylib")
	open("/System/Library/Frameworks/QuartzCore.framework/QuartzCore")
	purego.RegisterLibFunc(&superSize, oc, "objc_msgSendSuper")
	purego.RegisterLibFunc(&superEvent, oc, "objc_msgSendSuper")
	purego.RegisterLibFunc(&cfRelease, open("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation"), "CFRelease")
	purego.RegisterLibFunc(&selectorText, open("/System/Library/Frameworks/Foundation.framework/Foundation"), "NSStringFromSelector")
	parent := func(self id) unsafe.Pointer {
		return unsafe.Pointer(&[2]uintptr{uintptr(self), uintptr(objc.GetClass("NSView"))})
	}
	// on is a method that takes an event. A closed view does nothing.
	on := func(name string, f func(v *view, ev id)) objc.MethodDef {
		return objc.MethodDef{Cmd: sel(name), Fn: func(self id, _ objc.SEL, ev id) {
			if v := views[self]; v != nil && v.p != nil {
				f(v, ev)
			}
		}}
	}
	button := func(name string, n int, down bool) objc.MethodDef {
		return objc.MethodDef{Cmd: sel(name), Fn: func(self id, cmd objc.SEL, ev id) {
			if v := views[self]; v != nil && v.p != nil {
				v.button(n, down)(ev)
			}
			if down { // the window's own content hears of it too
				superEvent(parent(self), cmd, ev)
			}
		}}
	}
	yes := func(name string) objc.MethodDef {
		return objc.MethodDef{Cmd: sel(name), Fn: func(id, objc.SEL) bool { return true }}
	}
	edit := func(name, what string) objc.MethodDef { return on(name, func(v *view, _ id) { v.edit(what) }) }
	dragged := func(name, how string) objc.MethodDef {
		return objc.MethodDef{Cmd: sel(name), Fn: func(self id, _ objc.SEL, info id) uint {
			if v := views[self]; v != nil && v.p != nil {
				v.drag(info, how)
				return 1 // NSDragOperationCopy
			}
			return 0
		}}
	}
	moves := func(v *view, ev id) { v.moved(ev) }
	drags := func(v *view, ev id) { v.p.send(v.mouse(wire.Move, ev)) }
	var protocols []*objc.Protocol
	if p := objc.GetProtocol("NSTextInputClient"); p != nil {
		protocols = append(protocols, p)
	}
	_, err := objc.RegisterClass("AgentyardPageView", objc.GetClass("NSView"), protocols, nil, []objc.MethodDef{
		yes("isFlipped"), yes("acceptsFirstResponder"),
		{Cmd: sel("acceptsFirstMouse:"), Fn: func(id, objc.SEL, id) bool { return true }},
		{Cmd: sel("mouseDownCanMoveWindow"), Fn: func(id, objc.SEL) bool { return false }},
		{Cmd: sel("setFrameSize:"), Fn: func(self id, cmd objc.SEL, size point) {
			superSize(parent(self), cmd, size)
			if v := views[self]; v != nil {
				v.look()
			}
		}},
		{Cmd: sel("viewDidMoveToWindow"), Fn: func(self id, _ objc.SEL) {
			v := views[self]
			if v == nil {
				return
			}
			center := send(class("NSNotificationCenter"), "defaultCenter")
			send(center, "removeObserver:", self)
			if w := send(self, "window"); w != 0 {
				for _, n := range []string{"NSWindowDidChangeOcclusionStateNotification", "NSWindowDidChangeScreenNotification", "NSWindowDidBecomeKeyNotification", "NSWindowDidResignKeyNotification"} {
					send(center, "addObserver:selector:name:object:", self, sel("agentyardWindow:"), text(n), w)
				}
			}
			v.look()
		}},
		{Cmd: sel("viewDidChangeBackingProperties"), Fn: func(self id, _ objc.SEL) {
			if v := views[self]; v != nil {
				v.look()
			}
		}},
		on("agentyardTick:", func(v *view, link id) { v.beat(link) }),
		on("agentyardWindow:", func(v *view, _ id) {
			v.look()
			w := send(v.v, "window")
			if send(w, "firstResponder") == v.v {
				k := command(wire.Focus, 0)
				k.On = objc.Send[bool](w, sel("isKeyWindow"))
				v.p.send(k)
			}
		}),
		{Cmd: sel("updateTrackingAreas"), Fn: func(self id, _ objc.SEL) {
			v := views[self]
			if v == nil {
				return
			}
			if v.area != 0 {
				send(self, "removeTrackingArea:", v.area)
				send(v.area, "release")
			}
			// entered and exited, moved, the cursor; in the key window; as large
			// as what's seen
			const options = 0x01 | 0x02 | 0x04 | 0x20 | 0x200
			v.area = objc.Send[id](send(class("NSTrackingArea"), "alloc"), sel("initWithRect:options:owner:userInfo:"), rect{}, uint(options), self, id(0))
			send(self, "addTrackingArea:", v.area)
		}},
		{Cmd: sel("becomeFirstResponder"), Fn: func(self id, _ objc.SEL) bool {
			if v := views[self]; v != nil && v.p != nil {
				k := command(wire.Focus, 0)
				k.On = true
				v.p.send(k)
			}
			return true
		}},
		{Cmd: sel("resignFirstResponder"), Fn: func(self id, _ objc.SEL) bool {
			if v := views[self]; v != nil && v.p != nil {
				if v.marked != "" {
					v.marked = ""
					send(send(self, "inputContext"), "discardMarkedText")
					v.compose()
				}
				v.p.send(command(wire.Focus, 0))
			}
			return true
		}},
		button("mouseDown:", 0, true), button("mouseUp:", 0, false), button("otherMouseDown:", 1, true), button("otherMouseUp:", 1, false),
		button("rightMouseDown:", 2, true), button("rightMouseUp:", 2, false),
		on("mouseMoved:", moves), on("mouseEntered:", moves), on("mouseExited:", func(v *view, ev id) { v.left(ev) }),
		on("cursorUpdate:", func(v *view, ev id) {
			if v.under(ev) {
				v.point()
			}
		}),
		on("mouseDragged:", drags), on("rightMouseDragged:", drags), on("otherMouseDragged:", drags),
		on("scrollWheel:", func(v *view, ev id) { v.wheel(ev) }),
		on("magnifyWithEvent:", func(v *view, ev id) { v.pinched(ev) }),
		on("smartMagnifyWithEvent:", func(v *view, ev id) { v.p.send(v.mouse(wire.Magnify, ev)) }),
		on("swipeWithEvent:", func(v *view, ev id) { v.travel(objc.Send[float64](ev, sel("deltaX"))) }), // three fingers
		on("keyDown:", func(v *view, ev id) { v.keyDown(ev) }),
		on("keyUp:", func(v *view, ev id) { v.p.send(v.key(ev, false)) }),
		on("flagsChanged:", func(v *view, ev id) {
			k := command(wire.Key, 0)
			flags := objc.Send[uint64](ev, sel("modifierFlags"))
			k.Mods, k.Native = cefFlags(flags), int(objc.Send[uint16](ev, sel("keyCode")))
			for bit, codes := range map[uint64][2]int{flagShift: {56, 60}, flagControl: {59, 62}, flagOption: {58, 61}, flagCommand: {55, 54}, flagCaps: {57, 57}} {
				if k.Native == codes[0] || k.Native == codes[1] {
					k.On = flags&bit != 0
					v.p.send(k)
				}
			}
		}),
		edit("copy:", "copy"), edit("cut:", "cut"), edit("paste:", "paste"), edit("pasteAsPlainText:", "paste_plain"), edit("selectAll:", "select_all"),
		edit("undo:", "undo"), edit("redo:", "redo"),
		dragged("draggingEntered:", "enter"), dragged("draggingUpdated:", "over"),
		on("draggingExited:", func(v *view, info id) { v.p.send(wire.Command{Do: wire.Drag, Text: "leave"}) }),
		{Cmd: sel("performDragOperation:"), Fn: func(self id, _ objc.SEL, info id) bool {
			v := views[self]
			if v == nil || v.p == nil {
				return false
			}
			v.drag(info, "drop")
			return true
		}},

		// NSTextInputClient, for input methods, accents and dictation.
		{Cmd: sel("insertText:replacementRange:"), Fn: func(self id, _ objc.SEL, s id, instead span) {
			v := views[self]
			if v == nil || v.p == nil {
				return
			}
			v.marked = ""
			if v.typing != nil {
				v.typing.text += goText(s)
				if instead.At != notFound {
					v.typing.instead = instead
				}
				return
			}
			v.commit(goText(s), instead) // chosen with the mouse
		}},
		{Cmd: sel("setMarkedText:selectedRange:replacementRange:"), Fn: func(self id, _ objc.SEL, s id, chosen, instead span) {
			v := views[self]
			if v == nil || v.p == nil {
				return
			}
			v.marked, v.chosen = goText(s), chosen
			if v.typing != nil {
				v.typing.composed = true
				return
			}
			v.compose()
		}},
		{Cmd: sel("unmarkText"), Fn: func(self id, _ objc.SEL) {
			if v := views[self]; v != nil && v.p != nil && v.marked != "" {
				s := v.marked
				v.marked = ""
				if v.typing != nil {
					v.typing.composed = true
					v.typing.text += s
					return
				}
				v.commit(s, span{notFound, 0})
			}
		}},
		{Cmd: sel("hasMarkedText"), Fn: func(self id, _ objc.SEL) bool { v := views[self]; return v != nil && v.marked != "" }},
		{Cmd: sel("markedRange"), Fn: func(self id, _ objc.SEL) span {
			if v := views[self]; v != nil && v.marked != "" {
				return span{0, uint(len([]rune(v.marked)))}
			}
			return span{notFound, 0}
		}},
		{Cmd: sel("selectedRange"), Fn: func(self id, _ objc.SEL) span {
			if v := views[self]; v != nil && v.marked != "" {
				return v.chosen
			}
			return span{0, 0}
		}},
		{Cmd: sel("validAttributesForMarkedText"), Fn: func(id, objc.SEL) id { return send(class("NSArray"), "array") }},
		{Cmd: sel("attributedSubstringForProposedRange:actualRange:"), Fn: func(_ id, _ objc.SEL, _ span, _ unsafe.Pointer) id { return 0 }},
		{Cmd: sel("characterIndexForPoint:"), Fn: func(id, objc.SEL, point) uint { return notFound }},
		{Cmd: sel("firstRectForCharacterRange:actualRange:"), Fn: func(self id, _ objc.SEL, of span, _ unsafe.Pointer) rect {
			v := views[self]
			if v == nil {
				return rect{}
			}
			var r rect
			if n := len(v.boxes); n > 0 {
				b := v.boxes[min(int(min(of.At, 1<<20)), n-1)]
				r = rect{float64(b.X), float64(b.Y), float64(b.W), float64(b.H)}
			}
			r = objc.Send[rect](self, sel("convertRect:toView:"), r, id(0))
			return objc.Send[rect](send(self, "window"), sel("convertRectToScreen:"), r)
		}},
		// What the user's key bindings have a key do in a text. Chromium knows
		// them by the same names. Those that insert are left to the key: Tab
		// goes to the next field, and Enter sends a form.
		{Cmd: sel("doCommandBySelector:"), Fn: func(self id, _ objc.SEL, what objc.SEL) {
			v := views[self]
			n := goText(id(selectorText(what)))
			if v != nil && v.typing != nil && !strings.HasPrefix(n, "insert") && n != "noop:" && n != "cancelOperation:" {
				v.typing.commands = append(v.typing.commands, strings.TrimSuffix(n, ":"))
			}
		}},
	})
	must(err)
}

// ViewOf is a page's NSView, for checks in a real window (browser/check).
func ViewOf(p interface{ Close() }) uintptr { return p.(*page).view.NativeView() }
