//go:build debug && darwin

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdlib.h>

static WKWebView *findWebView(NSView *v) {
	if ([v isKindOfClass:[WKWebView class]]) return (WKWebView *)v;
	for (NSView *s in v.subviews) {
		WKWebView *w = findWebView(s);
		if (w) return w;
	}
	return nil;
}

// snap writes the page as WebKit renders it to path (PNG): the app's own
// view, so no Screen Recording permission. It also stops WebKit pausing
// the page while the window is behind others, so frames keep coming.
static int snap(void *win, const char *path) {
	__block int ok = 0;
	NSString *p = [NSString stringWithUTF8String:path];
	dispatch_semaphore_t done = dispatch_semaphore_create(0);
	dispatch_async(dispatch_get_main_queue(), ^{
		WKWebView *wv = findWebView(((__bridge NSWindow *)win).contentView);
		if (!wv) { dispatch_semaphore_signal(done); return; }
		static BOOL unoccluded = NO;
		SEL sel = NSSelectorFromString(@"_setWindowOcclusionDetectionEnabled:");
		if (!unoccluded && [wv respondsToSelector:sel]) {
			// Draw as if on screen while behind other windows, then make
			// WebKit look again: hiding and showing the view does that.
			((void (*)(id, SEL, BOOL))[wv methodForSelector:sel])(wv, sel, NO);
			wv.hidden = YES;
			wv.hidden = NO;
			unoccluded = YES;
		}
		WKSnapshotConfiguration *cfg = [WKSnapshotConfiguration new];
		if ([p.pathExtension isEqualToString:@"jpg"]) cfg.snapshotWidth = @800; // video frames: 1600 px at 2x
		[wv takeSnapshotWithConfiguration:cfg completionHandler:^(NSImage *img, NSError *err) {
			if (img) {
				CGImageRef cg = [img CGImageForProposedRect:NULL context:nil hints:nil];
				NSBitmapImageRep *rep = [[NSBitmapImageRep alloc] initWithCGImage:cg];
				BOOL jpg = [p.pathExtension isEqualToString:@"jpg"];
				NSData *d = jpg ? [rep representationUsingType:NSBitmapImageFileTypeJPEG properties:@{NSImageCompressionFactor: @0.85}]
				                : [rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
				ok = [d writeToFile:p atomically:YES];
			}
			dispatch_semaphore_signal(done);
		}];
	});
	dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC));
	return ok;
}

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
	debugSnap = func(win application.Window, path string) error {
		ww, ok := win.(*application.WebviewWindow)
		if !ok || ww.NativeWindow() == nil {
			return fmt.Errorf("no window")
		}
		cp := C.CString(path)
		defer C.free(unsafe.Pointer(cp))
		if C.snap(ww.NativeWindow(), cp) == 0 {
			return fmt.Errorf("WebKit made no snapshot")
		}
		return nil
	}
}
