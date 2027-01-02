package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A mesh.yaml that's being replaced just now, which Windows lets nobody
// open meanwhile, is read once it's there.
func TestLoadMeshWaitsWhileItsReplaced(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mesh.yaml")
	if err := os.WriteFile(p, []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, _ := windows.UTF16PtrFromString(p)
	var h windows.Handle
	for try := 0; ; try++ { // seen once on a busy machine: it could be read all the same
		var err error
		if h, err = windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0); err != nil {
			t.Fatal(err)
		}
		if _, err = os.ReadFile(p); errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			break
		}
		windows.CloseHandle(h)
		if try == 10 {
			t.Fatalf("a plain read of it: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.AfterFunc(200*time.Millisecond, func() { windows.CloseHandle(h) })
	if _, err := LoadMesh(p, t.TempDir()); err != nil {
		t.Fatal(err)
	}
}
