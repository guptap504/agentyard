//go:build darwin

// Package cef calls the Chromium Embedded Framework's C API without cgo.
// CEF's objects are structs of functions; layout_*.go has where each is.
//
// CEF hands every object to a callback with a reference that the callback has
// to give back (Release). What the engine gives CEF is made by Handler and
// lasts as long as the process, so it isn't counted: purego can't free a
// callback, and there's one of each.
package cef

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego"
)

// API is the version of CEF's API the engine is written for. Every CEF that
// knows it runs the engine as built, so the framework can be newer.
const API = 14600

// P is a pointer to memory that CEF or calloc owns.
type P = uintptr

var (
	calloc  func(n, size uintptr) P
	free    func(P)
	lib     uintptr
	symbols sync.Map // by name: CEF calls back on threads of its own
)

func init() {
	c, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}
	purego.RegisterLibFunc(&calloc, c, "calloc")
	purego.RegisterLibFunc(&free, c, "free")
}

// at is the field at off. The memory isn't Go's: the collector leaves it.
func at[T any](p P, off uintptr) *T {
	var u unsafe.Pointer
	*(*uintptr)(unsafe.Pointer(&u)) = p + off
	return (*T)(u)
}

// Get and Set read and write a field.
func Get[T any](p P, off uintptr) T    { return *at[T](p, off) }
func Set[T any](p P, off uintptr, v T) { *at[T](p, off) = v }

// New makes a struct whose first field is its size, as CEF's have.
func New(size uintptr) P {
	p := calloc(1, size)
	Set(p, 0, size)
	return p
}

// Zero makes one that has no size field.
func Zero(size uintptr) P { return calloc(1, size) }

// Free frees what New, Zero and Str made.
func Free(p P) { free(p) }

// SetString sets a cef_string_t field. It's never freed: only settings have
// one.
func SetString(p P, off uintptr, s string) {
	u := utf16.Encode([]rune(s))
	b := calloc(uintptr(len(u)+1), 2)
	copy(unsafe.Slice(at[uint16](b, 0), len(u)+1), u)
	Set(p, off, b)
	Set(p, off+8, uintptr(len(u)))
}

// WithString calls f with s as a cef_string_t, which CEF copies.
func WithString(s string, f func(P)) {
	p := calloc(1, 24)
	SetString(p, 0, s)
	f(p)
	free(Get[P](p, 0))
	free(p)
}

// GoString is a cef_string_t's text.
func GoString(p P) string {
	if p == 0 || Get[P](p, 0) == 0 {
		return ""
	}
	return string(utf16.Decode(unsafe.Slice(at[uint16](Get[P](p, 0), 0), Get[uintptr](p, 8))))
}

// Take is the text of a string that CEF made for us (cef_string_userfree_t).
func Take(p P) string {
	if p == 0 {
		return ""
	}
	s := GoString(p)
	Fn("cef_string_userfree_utf16_free", p)
	return s
}

// Bytes copies n bytes at p.
func Bytes(p P, n int) []byte {
	if p == 0 || n <= 0 {
		return nil
	}
	return append([]byte(nil), unsafe.Slice(at[byte](p, 0), n)...)
}

// List is a string list's texts.
func List(l P) []string {
	if l == 0 {
		return nil
	}
	var out []string
	s := calloc(1, 24)
	defer free(s)
	for i := range Fn("cef_string_list_size", l) {
		if Fn("cef_string_list_value", l, i, s)&0xffffffff != 0 {
			out = append(out, GoString(s))
			Fn("cef_string_utf16_clear", s)
		}
	}
	return out
}

// WithList calls f with a string list of texts.
func WithList(texts []string, f func(P)) {
	l := Fn("cef_string_list_alloc")
	for _, t := range texts {
		WithString(t, func(s P) { Fn("cef_string_list_append", l, s) })
	}
	f(l)
	Fn("cef_string_list_free", l)
}

var (
	none = purego.NewCallback(func(P) uintptr { return 0 })
	one  = purego.NewCallback(func(P) uintptr { return 1 })
)

// Handler makes an object for CEF, which lasts as long as the process.
func Handler(size uintptr) P {
	h := New(size)
	Set(h, CefBaseRefCounted_AddRef, none)
	Set(h, CefBaseRefCounted_Release, none)
	Set(h, CefBaseRefCounted_HasOneRef, none)
	Set(h, CefBaseRefCounted_HasAtLeastOneRef, one)
	return h
}

// On sets a handler's function.
func On(h P, off uintptr, f any) { Set(h, off, purego.NewCallback(f)) }

// Gives sets a handler's function that returns another handler.
func Gives(h P, off uintptr, other P) { On(h, off, func(P) uintptr { return other }) }

// Call calls an object's function.
func Call(obj P, off uintptr, args ...uintptr) uintptr {
	f := Get[uintptr](obj, off)
	if f == 0 {
		panic(fmt.Sprintf("cef: nothing to call at %d", off))
	}
	r, _, _ := purego.SyscallN(f, append([]uintptr{obj}, args...)...)
	return r
}

// CallBool is Call for a function that returns an int for yes or no: the
// other half of the register is anything.
func CallBool(obj P, off uintptr, args ...uintptr) bool { return int32(Call(obj, off, args...)) != 0 }

// CallFloat calls an object's function that takes one double.
func CallFloat(obj P, off uintptr, v float64) {
	var f func(P, float64)
	purego.RegisterFunc(&f, Get[uintptr](obj, off))
	f(obj, v)
}

// Release gives back a reference.
func Release(objs ...P) {
	for _, o := range objs {
		if o != 0 {
			Call(o, CefBaseRefCounted_Release)
		}
	}
}

// AddRef takes one more, to keep an object after its callback.
func AddRef(obj P) P {
	if obj != 0 {
		Call(obj, CefBaseRefCounted_AddRef)
	}
	return obj
}

// Bool is a C int.
func Bool(v bool) uintptr {
	if v {
		return 1
	}
	return 0
}

// Int is a C int that may be negative.
func Int(v int) uintptr { return uintptr(uint32(int32(v))) }

// Fn calls one of CEF's own functions.
func Fn(name string, args ...uintptr) uintptr {
	a, ok := symbols.Load(name)
	if !ok {
		p, err := purego.Dlsym(lib, name)
		if err != nil {
			panic(err)
		}
		a = p
		symbols.Store(name, p)
	}
	r, _, _ := purego.SyscallN(a.(uintptr), args...)
	return r
}

func cString(s string) P {
	b := calloc(uintptr(len(s)+1), 1)
	copy(unsafe.Slice(at[byte](b, 0), len(s)), s)
	return b
}

func fromC(p P) string {
	n := uintptr(0)
	for Get[byte](p, n) != 0 {
		n++
	}
	return string(unsafe.Slice(at[byte](p, 0), n))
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

// Load opens the framework and settles on API. Nothing else may be called
// before. It returns the version of Chromium.
func Load(framework string) (string, error) {
	l, err := purego.Dlopen(filepath.Join(framework, "Chromium Embedded Framework"), purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return "", err
	}
	lib = l
	if Fn("cef_api_hash", API, 0) == 0 {
		return "", fmt.Errorf("it doesn't know version %d of CEF's API", API)
	}
	v := func(entry uintptr) int32 { return int32(Fn("cef_version_info", entry)) }
	return fmt.Sprintf("%d.%d.%d.%d", v(4), v(5), v(6), v(7)), nil // cef_version_info's CHROME_VERSION_*
}

// Hash is the framework's hash of API, which differs when a struct does.
func Hash() string { return fromC(Fn("cef_api_hash", API, 0)) }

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
