//go:build e2e

package main

import (
	"os"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// AGENTYARD_E2E_SEEN=1 has the window paint though others cover it, for
// pictures of it with its native views (screencapture -l).
func init() {
	if os.Getenv("AGENTYARD_E2E_SEEN") == "" {
		return
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		panic(err)
	}
	var replace func(class objc.Class, name objc.SEL, imp objc.IMP, types string) uintptr
	lib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}
	purego.RegisterLibFunc(&replace, lib, "class_replaceMethod")
	replace(objc.GetClass("NSWindow"), objc.RegisterName("occlusionState"), objc.NewIMP(func(objc.ID, objc.SEL) uint64 { return 1<<13 | 2 }), "Q@:")
}
