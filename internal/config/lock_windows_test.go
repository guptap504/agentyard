package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An editor that has mesh.yaml open while an edit waits to replace it saves
// something else: both are there after.
func TestEditWaitsForAnEditorThatSaves(t *testing.T) {
	f := filepath.Join(t.TempDir(), "mesh.yaml")
	if err := AddProject(f, "/h", "web", "/h/web"); err != nil {
		t.Fatal(err)
	}
	was, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	open, err := os.OpenFile(f, os.O_RDWR, 0) // no one can replace it now
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- AddProject(f, "/h", "api", "/h/api") }()
	time.Sleep(200 * time.Millisecond)
	_, werr := open.WriteAt(append([]byte("# by hand\n"), was...), 0)
	if cerr := open.Close(); werr != nil || cerr != nil {
		t.Fatal(werr, cerr)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(f)
	if !strings.Contains(string(got), "# by hand") || !strings.Contains(string(got), "api:") {
		t.Errorf("one edit is lost:\n%s", got)
	}
}
