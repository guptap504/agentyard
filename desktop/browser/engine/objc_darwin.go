package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type id = objc.ID

func class(n string) id                { return id(objc.GetClass(n)) }
func send(o id, s string, a ...any) id { return o.Send(objc.RegisterName(s), a...) }
func text(s string) id                 { return send(class("NSString"), "stringWithUTF8String:", s) }

func goText(s id) string {
	if s == 0 {
		return ""
	}
	return objc.Send[string](s, objc.RegisterName("UTF8String"))
}

func call(f uintptr, a ...uintptr) uintptr { r, _, _ := purego.SyscallN(f, a...); return r }

func system(name string) (uintptr, error) {
	return purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_NOW|purego.RTLD_GLOBAL)
}

// pooled runs f with a pool for what it makes: there's none outside of the
// run loop.
func pooled(f func()) {
	p := send(send(class("NSAutoreleasePool"), "alloc"), "init")
	f()
	send(p, "drain")
}

// attentive keeps macOS from slowing this program down as one that's in the
// background without a window (App Nap): its pages are in the app's. The Mac
// may still sleep.
func attentive() error {
	const allowingSleep, latencyCritical = 0x00ffffff &^ (1 << 20), 0xff00000000
	send(send(send(class("NSProcessInfo"), "processInfo"), "beginActivityWithOptions:reason:", uint64(allowingSleep|latencyCritical), text("web pages")), "retain")
	return nil
}

// giving is what NSApp says is its current event, while a page is given one
// of the app's.
var giving id

// now runs f, which gives a page an event of the app's. CEF has a click or a
// key be of when this program's own last event was, which may be long ago.
// Chromium ends a page that one changes without loading another (YouTube's) if
// it's no later than the page's last change.
func now(f func()) {
	pooled(func() {
		const applicationDefined = 15
		up := objc.Send[float64](send(class("NSProcessInfo"), "processInfo"), objc.RegisterName("systemUptime"))
		giving = objc.Send[id](class("NSEvent"), objc.RegisterName("otherEventWithType:location:modifierFlags:timestamp:windowNumber:context:subtype:data1:data2:"),
			uint(applicationDefined), struct{ X, Y float64 }{}, uint(0), up, 0, id(0), int16(0), 0, 0)
		f()
		giving = 0
	})
}

// application makes NSApp what Chromium's run loop asks of it: to say whether
// it's handling an event.
func application() error {
	oc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return err
	}
	super, err := purego.Dlsym(oc, "objc_msgSendSuper")
	if err != nil {
		return err
	}
	handling := false
	var protocols []*objc.Protocol
	for _, n := range []string{"CrAppProtocol", "CrAppControlProtocol", "CefAppProtocol"} {
		if p := objc.GetProtocol(n); p != nil {
			protocols = append(protocols, p)
		}
	}
	k, err := objc.RegisterClass("AgentyardBrowserApplication", objc.GetClass("NSApplication"), protocols, nil, []objc.MethodDef{
		{Cmd: objc.RegisterName("isHandlingSendEvent"), Fn: func(id, objc.SEL) bool { return handling }},
		{Cmd: objc.RegisterName("setHandlingSendEvent:"), Fn: func(_ id, _ objc.SEL, v bool) { handling = v }},
		{Cmd: objc.RegisterName("sendEvent:"), Fn: func(self id, s objc.SEL, e id) {
			was := handling
			handling = true
			// Not objc's SendSuper, which starts at the object's class: AppKit
			// swaps that for one of its own, and this would call itself.
			of := [2]uintptr{uintptr(self), uintptr(objc.GetClass("NSApplication"))}
			purego.SyscallN(super, uintptr(unsafe.Pointer(&of)), uintptr(s), uintptr(e))
			handling = was
		}},
		{Cmd: objc.RegisterName("currentEvent"), Fn: func(self id, s objc.SEL) id {
			if giving != 0 {
				return giving
			}
			of := [2]uintptr{uintptr(self), uintptr(objc.GetClass("NSApplication"))}
			r, _, _ := purego.SyscallN(super, uintptr(unsafe.Pointer(&of)), uintptr(s))
			return id(r)
		}},
	})
	if err != nil {
		return err
	}
	send(id(k), "sharedApplication")
	return nil
}

// look makes pages that ask see a dark or a light system.
func (e *engine) look(dark bool) {
	n := "NSAppearanceNameAqua"
	if dark {
		n = "NSAppearanceNameDarkAqua"
	}
	send(send(class("NSApplication"), "sharedApplication"), "setAppearance:", send(class("NSAppearance"), "appearanceNamed:", text(n)))
}

// looks: pages follow the program's.
func (e *engine) looks(*page) {}

// fine is what CEF takes for d points that a touchpad scrolls.
func fine(_ *float64, d int, _ bool) int { return d }

// notched is a mouse's wheel with Control, which has no meaning on macOS.
func (e *engine) notched(*page, int) {}

// languages are the user's, for pages to choose from.
func languages() string {
	l := send(class("NSLocale"), "preferredLanguages")
	var out strings.Builder
	for i := range min(int(send(l, "count")), 5) {
		if i > 0 {
			out.WriteString(",")
		}
		out.WriteString(goText(send(l, "objectAtIndex:", i)))
	}
	return out.String()
}

// downloads is the user's Downloads folder.
func downloads() string {
	l := send(send(class("NSFileManager"), "defaultManager"), "URLsForDirectory:inDomains:", 15, 1) // NSDownloadsDirectory, NSUserDomainMask
	return goText(send(send(l, "firstObject"), "path"))
}

type rect struct{ X, Y, W, H float64 }

// display is the main screen's size, in points.
func display() (w, h int) {
	s := send(class("NSScreen"), "mainScreen")
	if s == 0 {
		return 1440, 900
	}
	r := objc.Send[rect](s, objc.RegisterName("frame"))
	return int(r.W), int(r.H)
}

func frameworks() error {
	for _, n := range []string{"AppKit", "Metal", "IOSurface", "CoreFoundation"} {
		if _, err := system(n); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(n), err)
		}
	}
	return nil
}
