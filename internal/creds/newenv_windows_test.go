package creds

import (
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// storedIn, on a registry of the test's own: a hive in its folder, which
// the user's registry never sees.
func TestStoredIn(t *testing.T) {
	path, err := windows.UTF16PtrFromString(filepath.Join(t.TempDir(), "hive.dat"))
	if err != nil {
		t.Fatal(err)
	}
	var h syscall.Handle
	r, _, _ := windows.NewLazySystemDLL("advapi32.dll").NewProc("RegLoadAppKeyW").Call(
		uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(&h)), registry.ALL_ACCESS, 0, 0)
	if r != 0 {
		t.Fatalf("a hive of its own: %v", syscall.Errno(r))
	}
	root := registry.Key(h)
	defer root.Close() // which unloads it
	k, _, err := registry.CreateKey(root, "Environment", registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	t.Setenv("AY_TEST_PART", "part")
	k.SetStringValue("AY_KEY", "a fake value")
	k.SetExpandStringValue("AY_EXPANDED", `%AY_TEST_PART%\x`)
	k.SetStringValue("AY_EMPTY", "")
	k.SetDWordValue("AY_NUMBER", 1)
	for name, want := range map[string]struct {
		v  string
		ok bool
	}{"AY_KEY": {"a fake value", true}, "ay_key": {"a fake value", true}, "AY_EXPANDED": {`part\x`, true}, "AY_EMPTY": {"", true}, "AY_NUMBER": {}, "AY_NONE": {}} {
		if v, ok := storedIn(root, "Environment", name); v != want.v || ok != want.ok {
			t.Errorf("%s = %q, %v", name, v, ok)
		}
	}
	if _, ok := storedIn(root, "Nowhere", "AY_KEY"); ok {
		t.Error("found in a key that isn't there")
	}
}
