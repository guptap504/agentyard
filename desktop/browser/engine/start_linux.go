//go:build !cgo

package main

import c "github.com/guptap504/agentyard/desktop/browser/cef"

// Chromium's helpers on Linux are copies (fork) of a first one, the zygote,
// which has to have one thread as it shuts itself in the sandbox. Go's runtime
// has several from its start. So the program begins in start (start_linux_*.s),
// not in Go's own beginning: a helper runs Chromium at once, without any Go, and
// everything else goes on to Go. The linker is told so with -ldflags=-E=main.start
// (packaging's command).

// start is where the program begins. It isn't called.
func start()

// envLibrary names libcef.so for the helpers, which have no other way to it.
const envLibrary = "AGENTYARD_LIBCEF"

const api = c.API // for the assembler

//go:cgo_import_dynamic agentyard_dlopen dlopen "libdl.so.2"
//go:cgo_import_dynamic agentyard_dlsym dlsym "libdl.so.2"
//go:cgo_import_dynamic agentyard_dlerror dlerror "libdl.so.2"
//go:cgo_import_dynamic agentyard_getenv getenv "libc.so.6"
//go:cgo_import_dynamic agentyard_dprintf dprintf "libc.so.6"
//go:cgo_import_dynamic agentyard_exit exit "libc.so.6"
