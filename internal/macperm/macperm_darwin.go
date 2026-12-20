//go:build darwin && cgo

package macperm

/*
#cgo LDFLAGS: -framework ApplicationServices -framework CoreGraphics -framework CoreFoundation
#include <ApplicationServices/ApplicationServices.h>
#include <CoreGraphics/CoreGraphics.h>

static int screenAllowed(void) { return CGPreflightScreenCaptureAccess(); }
static void askScreen(void) { CGRequestScreenCaptureAccess(); }
static int axAllowed(void) { return AXIsProcessTrusted(); }

// askAX shows macOS's prompt, and adds the responsible app to the
// Accessibility list, switched off.
static void askAX(void) {
	const void *keys[] = { kAXTrustedCheckOptionPrompt };
	const void *vals[] = { kCFBooleanTrue };
	CFDictionaryRef o = CFDictionaryCreate(NULL, keys, vals, 1, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	AXIsProcessTrustedWithOptions(o);
	CFRelease(o);
}
*/
import "C"

import "fmt"

// Check is what this process's responsible app may do now.
func Check() State {
	return State{Supported: true, Screen: C.screenAllowed() != 0, Accessibility: C.axAllowed() != 0}
}

// Ask has macOS show its own prompt for the permission, naming the
// responsible app and adding it to that list in System Settings (off: the
// person turns it on there). It returns at once; the prompt is macOS's.
func Ask(perm string) error {
	switch perm {
	case Screen:
		C.askScreen()
	case Accessibility:
		C.askAX()
	default:
		return fmt.Errorf("no permission %q: %s or %s", perm, Screen, Accessibility)
	}
	return nil
}
