//go:build darwin || linux

package cef

import (
	"os"
	"unsafe"

	"github.com/ebitengine/purego"
)

func symbol(lib uintptr, name string) (uintptr, error) { return purego.Dlsym(lib, name) }

func cString(s string) P {
	b := calloc(uintptr(len(s)+1), 1)
	copy(unsafe.Slice(at[byte](b, 0), len(s)), s)
	return b
}

// MainArgs is the program's command line as CEF takes it.
func MainArgs() P {
	argv := calloc(uintptr(len(os.Args)+1), 8)
	for i, a := range os.Args {
		Set(argv, uintptr(i)*8, cString(a))
	}
	m := calloc(1, 16)
	Set(m, 0, int32(len(os.Args)))
	Set(m, 8, argv)
	return m
}
