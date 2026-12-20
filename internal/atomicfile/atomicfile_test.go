package atomicfile

import (
	"github.com/guptap504/agentyard/internal/testpath"
	"os"
	"path/filepath"
	"testing"
)

func TestWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	p := filepath.Join(dir, "f")
	if err := Write(p, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Chmod(p, 0o644)
	if err := Write(p, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	b, _ := os.ReadFile(p)
	if string(b) != "two" || (testpath.UnixModes && fi.Mode().Perm() != 0o600) {
		t.Errorf("%q %v", b, fi.Mode())
	}
	if d, _ := os.Stat(dir); testpath.UnixModes && d.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", d.Mode())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("temp files left: %v", entries)
	}
}

func TestWriteReplacesSymlink(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	target := filepath.Join(outside, "target")
	os.WriteFile(target, []byte("host"), 0o600)
	os.Symlink(target, filepath.Join(dir, "f"))
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	if _, ok, err := ReadRegular(root, "f"); ok || err != nil {
		t.Errorf("read a symlink: ok=%v err=%v", ok, err)
	}
	if err := WriteIn(root, "f", []byte("guest"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "host" {
		t.Errorf("wrote through the link: %q", b)
	}
	if b, ok, _ := ReadRegular(root, "f"); !ok || string(b) != "guest" {
		t.Errorf("f = %q %v", b, ok)
	}
}
