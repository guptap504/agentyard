//go:build debug && darwin

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

// lights writes the close and zoom buttons' frames, top-left origin, in
// the window's points: x, y, w, h for each.
static void lights(void *win, double *out) {
	dispatch_sync(dispatch_get_main_queue(), ^{
		NSWindow *w = (__bridge NSWindow *)win;
		double H = w.contentView.frame.size.height;
		NSWindowButton bs[2] = {NSWindowCloseButton, NSWindowZoomButton};
		for (int i = 0; i < 2; i++) {
			NSButton *b = [w standardWindowButton:bs[i]];
			NSRect f = [b convertRect:b.bounds toView:nil];
			out[i*4+0] = f.origin.x;
			out[i*4+1] = H - (f.origin.y + f.size.height);
			out[i*4+2] = f.size.width;
			out[i*4+3] = f.size.height;
		}
	});
}
*/
import "C"

import (
	"fmt"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func init() {
	debugLights = func(win application.Window) string {
		ww, ok := win.(*application.WebviewWindow)
		if !ok || ww.NativeWindow() == nil {
			return "no window"
		}
		var out [8]C.double
		C.lights(ww.NativeWindow(), &out[0])
		return fmt.Sprintf(`{"close":[%g,%g,%g,%g],"zoom":[%g,%g,%g,%g]}`, out[0], out[1], out[2], out[3], out[4], out[5], out[6], out[7])
	}
	_ = unsafe.Pointer(nil)
}
