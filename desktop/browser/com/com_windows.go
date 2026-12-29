// Package com calls objects of Windows' (COM), as those of Direct3D. The
// engine's helpers have it too, so it loads nothing (cef.System says why).
package com

import (
	"fmt"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Object is one, or none (0).
type Object uintptr

// Call calls a method by its place in the object's table. What an argument
// points at has to be turned into a number in the call itself, as in
// uintptr(unsafe.Pointer(&x)): only then does Go leave it where it is until
// the call is over. A stack moves as it grows.
//
//go:uintptrescapes
func (o Object) Call(method int, args ...uintptr) uintptr {
	at := *(*unsafe.Pointer)(unsafe.Pointer(&o)) // memory of Windows', which Go doesn't move
	table := *(*unsafe.Pointer)(at)
	f := *(*uintptr)(unsafe.Add(table, method*8))
	r, _, _ := purego.SyscallN(f, append([]uintptr{uintptr(o)}, args...)...)
	return r
}

// As is the object by another of its interfaces.
func (o Object) As(id *syscall.GUID) (x Object, err error) {
	return x, Failed("QueryInterface", o.Call(0, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(&x))))
}

func (o Object) Release() {
	if o != 0 {
		o.Call(2)
	}
}

// Failed is the error in what a call returned (HRESULT).
func Failed(what string, r uintptr) error {
	if int32(r) >= 0 {
		return nil
	}
	return fmt.Errorf("Direct3D: %s: error %#x", what, uint32(r))
}

// Not parsed from text: Windows has that in a DLL.
var (
	Device1   = &syscall.GUID{Data1: 0xa04bfb29, Data2: 0x08ef, Data3: 0x43d6, Data4: [8]byte{0xa4, 0x9c, 0xa9, 0xbd, 0xbd, 0xcb, 0xe6, 0x86}} // ID3D11Device1
	Texture2D = &syscall.GUID{Data1: 0x6f15aaf2, Data2: 0xd208, Data3: 0x4e89, Data4: [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}} // ID3D11Texture2D
	Mutex     = &syscall.GUID{Data1: 0x9d8e1289, Data2: 0xd7b3, Data3: 0x465f, Data4: [8]byte{0x81, 0x26, 0x25, 0x0e, 0x34, 0x9a, 0xf8, 0x5d}} // IDXGIKeyedMutex
)
