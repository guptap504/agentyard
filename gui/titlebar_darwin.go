//go:build darwin

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

// windowButtons writes the union of the window's close, minimise and
// zoom buttons into out (x, y, w, h, from the content view's top left, in
// points) and the content view's width and height after them. 0: none is
// on the window, as in full screen, where macOS moves them into the menu
// bar's reveal. Main thread only.
static int windowButtons(void *win, double *out) {
	NSWindow *w = (__bridge NSWindow *)win;
	if (w.styleMask & NSWindowStyleMaskFullScreen) return 0;
	NSView *content = w.contentView;
	if (!content) return 0;
	NSRect u = NSZeroRect;
	NSWindowButton bs[3] = {NSWindowCloseButton, NSWindowMiniaturizeButton, NSWindowZoomButton};
	for (int i = 0; i < 3; i++) {
		NSButton *b = [w standardWindowButton:bs[i]];
		if (!b || b.hidden || b.window != w) continue;
		NSRect f = [content convertRect:b.bounds fromView:b];
		u = NSIsEmptyRect(u) ? f : NSUnionRect(u, f);
	}
	if (NSIsEmptyRect(u)) return 0;
	NSSize s = content.bounds.size;
	if (!content.isFlipped) u.origin.y = s.height - NSMaxY(u);
	out[0] = u.origin.x;
	out[1] = u.origin.y;
	out[2] = u.size.width;
	out[3] = u.size.height;
	out[4] = s.width;
	out[5] = s.height;
	return 1;
}
*/
import "C"

import "github.com/wailsapp/wails/v3/pkg/application"

// windowControls is where macOS draws the window's buttons, read from the
// window itself: where they are depends on the title bar style and on the
// macOS version, and full screen takes them off the window.
func windowControls(w application.Window) (controls, bool) {
	ww, ok := w.(*application.WebviewWindow)
	if !ok || ww.NativeWindow() == nil {
		return controls{}, false
	}
	var out [6]C.double
	if !application.InvokeSyncWithResult(func() bool { return C.windowButtons(ww.NativeWindow(), &out[0]) != 0 }) {
		return controls{}, false
	}
	return controls{
		X: float64(out[0]), Y: float64(out[1]), W: float64(out[2]), H: float64(out[3]),
		Width: float64(out[4]), Height: float64(out[5]),
	}, true
}
