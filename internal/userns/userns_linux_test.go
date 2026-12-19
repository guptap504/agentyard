package userns

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func named(t *testing.T, p, name string, uid uint32) (uint16, bool) {
	t.Helper()
	es, err := getACL(p, name)
	if errors.Is(err, syscall.ENODATA) {
		return 0, false
	}
	if err != nil {
		t.Fatalf("%s %s: %v", p, name, err)
	}
	for _, e := range es {
		if e.tag == tagUser && e.id == uid {
			return e.perm, true
		}
	}
	return 0, false
}

// On a real filesystem: Share opens a tree to a uid, folders by default
// too, leaves links alone, and a second run changes nothing.
func TestShareOnThisFilesystem(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "src"), 0o755)
	os.WriteFile(filepath.Join(dir, "src", "main.go"), []byte("package main\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"), 0o700)
	os.Symlink("/etc/passwd", filepath.Join(dir, "link"))
	if err := Share(dir, 54321, true); err != nil {
		if errors.Is(err, syscall.EOPNOTSUPP) {
			t.Skip("no POSIX ACLs here")
		}
		t.Fatal(err)
	}
	for p, want := range map[string]uint16{"src/main.go": 6, "run.sh": 7, "src": 7, ".": 7} {
		if got, ok := named(t, filepath.Join(dir, p), xattrAccess, 54321); !ok || got != want {
			t.Errorf("%s: %o %v, want %o", p, got, ok, want)
		}
	}
	if got, ok := named(t, filepath.Join(dir, "src"), xattrDefault, uint32(os.Getuid())); !ok || got != 7 {
		t.Errorf("src's default ACL keeps this user: %o %v", got, ok)
	}
	if info, _ := os.Stat(filepath.Join(dir, "src", "main.go")); info.Mode().Perm()&0o010 != 0 {
		t.Errorf("main.go is executable through its mask: %v", info.Mode())
	}
	// Made later in a shared folder: open to both by default.
	os.WriteFile(filepath.Join(dir, "src", "new.go"), []byte("x"), 0o644)
	if got, ok := named(t, filepath.Join(dir, "src", "new.go"), xattrAccess, 54321); !ok || got&6 != 6 {
		t.Errorf("new.go: %o %v", got, ok)
	}
	before, _ := os.Stat(filepath.Join(dir, "src"))
	if err := Share(dir, 54321, true); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(filepath.Join(dir, "src"))
	if after.Sys().(*syscall.Stat_t).Ctim != before.Sys().(*syscall.Stat_t).Ctim {
		t.Error("a second Share rewrote ACLs that were set")
	}
	// Read-only: already world-readable is left as it is.
	ro := t.TempDir()
	os.WriteFile(filepath.Join(ro, "ca.pem"), []byte("x"), 0o644)
	if err := Share(ro, 54321, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := named(t, filepath.Join(ro, "ca.pem"), xattrAccess, 54321); ok {
		t.Error("a world-readable file got an ACL")
	}
}
