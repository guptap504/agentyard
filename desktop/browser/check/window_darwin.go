//go:build e2e

package main

import (
	"image"
	"image/png"
	"math"
	"os"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
	"github.com/guptap504/agentyard/desktop/browser"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/internal/sys"
)

// What a person does is given to the page's view as AppKit would, inside this
// process: nothing reaches another app, and the window takes no focus.

type (
	id    = objc.ID
	point struct{ X, Y float64 }
	rect  struct{ X, Y, W, H float64 }
	span  struct{ At, Len uint }
)

func sel(n string) objc.SEL            { return objc.RegisterName(n) }
func class(n string) id                { return id(objc.GetClass(n)) }
func send(o id, s string, a ...any) id { return o.Send(sel(s), a...) }
func text(s string) id                 { return send(class("NSString"), "stringWithUTF8String:", s) }

const (
	shift   = 1 << 17
	control = 1 << 18
	option  = 1 << 19
	command = 1 << 20
)

func dlopen(p string) uintptr {
	l, err := purego.Dlopen(p, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}
	return l
}

// seen has AppKit say that the window is, though others cover it.
func seen(w *mygo.Window) {
	oc := dlopen("/usr/lib/libobjc.A.dylib")
	replace, _ := purego.Dlsym(oc, "class_replaceMethod")
	class, _ := purego.Dlsym(oc, "object_getClass")
	k, _, _ := purego.SyscallN(class, uintptr(w.NativeHandle()))
	kind := []byte("Q@:\x00")
	purego.SyscallN(replace, k, uintptr(sel("occlusionState")), uintptr(objc.NewIMP(func(id, objc.SEL) uint64 { return 1<<13 | 2 })), uintptr(unsafe.Pointer(&kind[0])))
	purego.SyscallN(replace, k, uintptr(sel("isKeyWindow")), uintptr(objc.NewIMP(func(id, objc.SEL) bool { return true })), uintptr(unsafe.Pointer(&[]byte("B@:\x00")[0])))
}

// always has a class of AppKit's, or what it makes, answer as f does.
func always(name string, itself bool, method, kind string, f any) {
	oc := dlopen("/usr/lib/libobjc.A.dylib")
	replace, _ := purego.Dlsym(oc, "class_replaceMethod")
	of := uintptr(class(name))
	if itself {
		meta, _ := purego.Dlsym(oc, "object_getClass")
		of, _, _ = purego.SyscallN(meta, of)
	}
	text := append([]byte(kind), 0)
	purego.SyscallN(replace, of, uintptr(sel(method)), uintptr(objc.NewIMP(f)), uintptr(unsafe.Pointer(&text[0])))
}

func viewOf(p app.Page) id {
	if x, ok := p.(*seenPage); ok {
		p = x.Page
	}
	return id(browser.ViewOf(p))
}

func mouse(v id, kind uint, x, y float64, flags uint) id {
	w := send(v, "window")
	at := objc.Send[point](v, sel("convertPoint:toView:"), point{x, y}, id(0))
	return send(class("NSEvent"), "mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
		kind, at, flags, float64(0), objc.Send[int](w, sel("windowNumber")), id(0), 0, 1, float32(1))
}

func click(p app.Page, x, y float64, flags uint) {
	mygo.RunOnMain(func() {
		v := viewOf(p)
		send(v, "mouseMoved:", mouse(v, 5, x, y, flags))
		send(v, "mouseDown:", mouse(v, 1, x, y, flags))
		send(v, "mouseUp:", mouse(v, 2, x, y, flags))
	})
}

// tap clicks where a point of the page is, on whatever is in front there.
func tap(p app.Page, x, y float64) {
	mygo.RunOnMain(func() {
		v := viewOf(p)
		c := send(send(v, "window"), "contentView")
		at := objc.Send[point](send(c, "superview"), sel("convertPoint:fromView:"), point{x, y}, v)
		to := objc.Send[id](c, sel("hitTest:"), at)
		if to == 0 {
			return
		}
		for _, k := range []struct {
			kind uint
			do   string
		}{{5, "mouseMoved:"}, {1, "mouseDown:"}, {2, "mouseUp:"}} {
			send(to, k.do, mouse(v, k.kind, x, y, 0))
		}
	})
}

const canTap = true

func rightClick(p app.Page, x, y float64) {
	mygo.RunOnMain(func() {
		v := viewOf(p)
		send(v, "rightMouseDown:", mouse(v, 3, x, y, 0))
		send(v, "rightMouseUp:", mouse(v, 4, x, y, 0))
	})
}

func hover(p app.Page, x, y float64) {
	mygo.RunOnMain(func() { v := viewOf(p); send(v, "mouseMoved:", mouse(v, 5, x, y, 0)) })
}

func key(p app.Page, chars, plain string, code uint16, flags uint) {
	mygo.RunOnMain(func() {
		v := viewOf(p)
		w := send(v, "window")
		for _, kind := range []uint{10, 11} {
			ev := objc.Send[id](class("NSEvent"), sel("keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:"),
				kind, point{}, flags, float64(0), objc.Send[int](w, sel("windowNumber")), id(0), text(chars), text(plain), uint64(code)<<16, code)
			send(v, map[uint]string{10: "keyDown:", 11: "keyUp:"}[kind], ev)
		}
	})
}

// named is a key: what it types, its code, and what AppKit adds for it.
type named struct {
	chars string
	code  uint16
	flags uint
}

var (
	enter     = named{"\r", 0x24, 0}
	backspace = named{"\x7f", 0x33, 0}
	escape    = named{"\x1b", 0x35, 0}
	down      = named{"\uf701", 0x7d, 1 << 21}
	letterK   = named{"k", 0x28, 0}
)

func press(p app.Page, k named, flags uint) { key(p, k.chars, k.chars, k.code, k.flags|flags) }

func wordLeft(p app.Page)  { key(p, "\uf702", "\uf702", 0x7b, option|1<<21) }
func lineStart(p app.Page) { key(p, "\uf702", "\uf702", 0x7b, command|1<<21) }

// types types letters, whose key codes don't matter to a page's text.
func types(p app.Page, s string) {
	for _, r := range s {
		key(p, string(r), string(r), 0, 0)
	}
}

func setMarked(p app.Page, s string) {
	mygo.RunOnMain(func() {
		send(viewOf(p), "setMarkedText:selectedRange:replacementRange:", text(s), span{uint(len([]rune(s))), 0}, span{1<<63 - 1, 0})
	})
}

func insert(p app.Page, s string) {
	mygo.RunOnMain(func() {
		send(viewOf(p), "insertText:replacementRange:", text(s), span{1<<63 - 1, 0})
	})
}

var null = rect{math.Inf(1), math.Inf(1), 0, 0}

// picture is what the window shows.
func picture(w *mygo.Window, file string) image.Image {
	mygo.RunOnMain(func() {
		n := objc.Send[int](id(w.NativeHandle()), sel("windowNumber"))
		var shot func(r rect, list, window, options uint32) uintptr
		purego.RegisterLibFunc(&shot, dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics"), "CGWindowListCreateImage")
		i := shot(null, 8, uint32(n), 1)
		if i == 0 {
			return
		}
		rep := send(send(class("NSBitmapImageRep"), "alloc"), "initWithCGImage:", i)
		data := send(rep, "representationUsingType:properties:", 4, send(class("NSDictionary"), "dictionary"))
		send(data, "writeToFile:atomically:", text(file), true)
	})
	f, err := os.Open(file)
	if err != nil {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	defer f.Close()
	m, err := png.Decode(f)
	if err != nil {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	return m
}

// running says whether the engine that keeps its profile in data does.
func running(data string) bool {
	out, _ := sys.Command("ps", "-axww", "-o", "command").Output()
	return strings.Contains(string(out), data)
}

// system is for what only another has.
func system(func(string) string, string, string) {}
