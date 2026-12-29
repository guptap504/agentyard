package cef

import (
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/ebitengine/purego"
)

func init() {
	c, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}
	purego.RegisterLibFunc(&calloc, c, "calloc")
	purego.RegisterLibFunc(&free, c, "free")
}

func open(framework string) (uintptr, error) {
	return purego.Dlopen(filepath.Join(framework, "Chromium Embedded Framework"), purego.RTLD_NOW|purego.RTLD_LOCAL)
}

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

// Sandbox shuts the process in Chromium's sandbox. A helper calls it before
// Load.
func Sandbox(framework string) error {
	l, err := purego.Dlopen(filepath.Join(framework, "Libraries", "libcef_sandbox.dylib"), purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return err
	}
	f, err := purego.Dlsym(l, "cef_sandbox_initialize")
	if err != nil {
		return err
	}
	if r, _, _ := purego.SyscallN(f, uintptr(len(os.Args)), Get[P](MainArgs(), 8)); r == 0 {
		return fmt.Errorf("the sandbox didn't start")
	}
	return nil
}
