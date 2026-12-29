package cef

import (
	"path/filepath"

	"github.com/ebitengine/purego"
)

// Library is the file in Chromium's folder that is all of it.
const Library = "libcef.so"

func init() {
	c, err := purego.Dlopen("libc.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}
	purego.RegisterLibFunc(&calloc, c, "calloc")
	purego.RegisterLibFunc(&free, c, "free")
}

func open(framework string) (uintptr, error) {
	return purego.Dlopen(filepath.Join(framework, Library), purego.RTLD_NOW|purego.RTLD_LOCAL)
}
