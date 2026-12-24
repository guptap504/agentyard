//go:build darwin

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#include <stdlib.h>

// setWindowAppearance sets the window's appearance by its name, such as
// NSAppearanceNameAqua; "" is the system's. Main thread only.
static void setWindowAppearance(void *win, const char *name) {
	NSWindow *w = (__bridge NSWindow *)win;
	NSString *n = [NSString stringWithUTF8String:name];
	w.appearance = n.length ? [NSAppearance appearanceNamed:n] : nil;
}
*/
import "C"

import (
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// setAppearance gives the window macOS's light or dark appearance (its
// buttons, and what the page's prefers-color-scheme says), or the
// system's.
func setAppearance(w application.Window, a application.MacAppearanceType) {
	ww, ok := w.(*application.WebviewWindow)
	if !ok || ww.NativeWindow() == nil {
		return
	}
	name := C.CString(string(a))
	defer C.free(unsafe.Pointer(name))
	application.InvokeSync(func() { C.setWindowAppearance(ww.NativeWindow(), name) })
}
