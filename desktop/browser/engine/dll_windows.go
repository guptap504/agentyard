//go:build cgo

package main

import "C"

import (
	"os"
	"strings"
	"unsafe"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
)

// RunWinMain is what CEF's bootstrap.exe calls on its first thread, which
// stays this function's until it returns. sandbox is what it has set up for
// Chromium's sandbox, which has to be there before anything else runs.
//
//export RunWinMain
func RunWinMain(instance, line unsafe.Pointer, show C.int, sandbox, version unsafe.Pointer) C.int {
	c.SandboxInfo = c.P(uintptr(sandbox))
	for _, a := range os.Args[1:] {
		if strings.HasPrefix(a, "--type=") {
			return C.int(helper())
		}
	}
	return C.int(begin(os.Args[1:]))
}
