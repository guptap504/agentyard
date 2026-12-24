//go:build e2e

package main

import (
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// pressKey gives the web view a key event as AppKit would, inside this
// process: nothing reaches another app, and no window takes focus.
func pressKey(v *mygo.WebView, mods ui.Modifiers, char string, code uint16) bool {
	const down, shift, command = 10, 1 << 17, 1 << 20
	mygo.RunOnMain(func() {
		web := objc.ID(v.Page().NativeHandle())
		win := web.Send(objc.RegisterName("window"))
		win.Send(objc.RegisterName("makeFirstResponder:"), web)
		flags := uint(0)
		if mods&ui.Super != 0 {
			flags |= command
		}
		if mods&ui.Shift != 0 {
			flags |= shift
		}
		str := objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), char)
		ev := objc.Send[objc.ID](objc.ID(objc.GetClass("NSEvent")),
			objc.RegisterName("keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:"),
			uint(down), point{}, flags, float64(0), objc.Send[int](win, objc.RegisterName("windowNumber")), objc.ID(0), str, str,
			uint64(code)<<16, code) // isARepeat and keyCode: two bytes apart on arm64's stack, eight on amd64's
		resend(web)
		// As a window with the keyboard does: the views first, for a key with
		// Command, then whoever has the keyboard.
		if mods&ui.Super == 0 || !objc.Send[bool](win, objc.RegisterName("performKeyEquivalent:"), ev) {
			win.Send(objc.RegisterName("sendEvent:"), ev)
		}
	})
	return true
}

// resend does for a key the page leaves what the window with the keyboard
// does, which this one never is: WebKit gives such a key to the app again,
// and the window to the web view, which then passes it on.
func resend(web objc.ID) {
	target = web
	if monitor != 0 {
		return
	}
	block := objc.NewBlock(func(_ objc.Block, ev objc.ID) objc.ID {
		target.Send(objc.RegisterName("keyDown:"), ev)
		return 0
	})
	const keyDown = uint64(1 << 10)
	monitor = objc.ID(objc.GetClass("NSEvent")).Send(objc.RegisterName("addLocalMonitorForEventsMatchingMask:handler:"), keyDown, block)
}

var target, monitor objc.ID

type point struct{ X, Y float64 }
