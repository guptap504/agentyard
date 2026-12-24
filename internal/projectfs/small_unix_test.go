//go:build unix

package projectfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A pipe never ends a read and /dev/zero never ends: neither is waited for.
func TestReadSmallAt(t *testing.T) {
	dir := t.TempDir()
	at := func(n string) string { return filepath.Join(dir, n) }
	os.WriteFile(at("ok"), []byte("hello"), 0o600)
	os.WriteFile(at("big"), make([]byte, 2000), 0o600)
	os.Symlink(at("ok"), at("link"))
	os.Symlink("/dev/zero", at("zero"))
	if err := syscall.Mkfifo(at("pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"ok", "link"} {
		if b, err := ReadSmallAt(at(n), 1000); err != nil || string(b) != "hello" {
			t.Errorf("%s: %q, %v", n, b, err)
		}
	}
	for _, n := range []string{"zero", "pipe", "."} {
		done := make(chan error, 1)
		go func() { _, err := ReadSmallAt(at(n), 1000); done <- err }()
		select {
		case err := <-done:
			if !errors.Is(err, errNotRegular) {
				t.Errorf("%s: %v", n, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: still reading", n)
		}
	}
	if _, err := ReadSmallAt(at("big"), 1000); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("big: %v", err)
	}
	if _, err := ReadSmallAt(at("none"), 1000); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("none: %v", err)
	}
}
