package cef

import (
	"fmt"
	"os"
	"path/filepath"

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
