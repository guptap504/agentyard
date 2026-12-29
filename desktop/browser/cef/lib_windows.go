package cef

import (
	"path/filepath"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

// SandboxInfo is what CEF's bootstrap.exe, which starts the engine, has set
// up for Chromium's sandbox: cef_initialize and cef_execute_process take it.
var SandboxInfo P

// System is a DLL of Windows' own. (golang.org/x/sys/windows has one too, but
// package net with it, which a helper can't have: see open.)
func System(name string) *syscall.LazyDLL {
	b := make([]uint16, 260)
	n, _, _ := kernel32.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	return syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(b[:min(int(n), len(b))]), name))
}

var kernel32 = syscall.NewLazyDLL("kernel32.dll") // every process has it

// open is the first of this package that the program calls. Nothing may load a
// DLL before, as in an init: Go runs those on a thread of its own, which
// Chromium's sandbox lets open no file. The program's first thread may, until
// cef_execute_process.
func open(framework string) (uintptr, error) {
	c := System("ucrtbase.dll")
	if err := c.Load(); err != nil {
		return 0, err
	}
	purego.RegisterFunc(&calloc, c.NewProc("calloc").Addr())
	purego.RegisterFunc(&free, c.NewProc("free").Addr())
	path, err := syscall.UTF16PtrFromString(filepath.Join(framework, "libcef.dll"))
	if err != nil {
		return 0, err
	}
	const besideIt, system32 = 0x100, 0x800 // LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR, _SYSTEM32: where its own DLLs are
	h, _, err := kernel32.NewProc("LoadLibraryExW").Call(uintptr(unsafe.Pointer(path)), 0, besideIt|system32)
	if h == 0 {
		return 0, err
	}
	return h, nil
}

func symbol(lib uintptr, name string) (uintptr, error) {
	return syscall.GetProcAddress(syscall.Handle(lib), name)
}

// MainArgs is the program as CEF takes it: Windows has its command line.
func MainArgs() P {
	m := calloc(1, SizeofCefMainArgs)
	h, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	Set(m, CefMainArgs_Instance, h)
	return m
}
