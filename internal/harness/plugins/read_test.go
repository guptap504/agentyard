package plugins

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"
)

// A script comes with the files beside it if the folder is its own, and
// alone from anywhere else, such as Downloads.
func TestRead(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"quill/quill.lua", "quill/hook.js", "quill/quill_test.go", "quill/README.md", "quill/.hidden", "quill/testdata/x.js", "loose/quill.lua", "loose/other.js", "loose/Bad Name.lua"} {
		put(t, dir, filepath.FromSlash(f), "x")
	}
	for path, want := range map[string][]string{
		"quill/quill.lua": {"hook.js", "quill.lua"},
		"loose/quill.lua": {"quill.lua"},
	} {
		name, files, err := Read(filepath.Join(dir, filepath.FromSlash(path)))
		if got := slices.Sorted(maps.Keys(files)); err != nil || name != "quill" || !slices.Equal(got, want) {
			t.Errorf("%s: %s %v %v", path, name, got, err)
		}
	}
	for _, path := range []string{"loose/Bad Name.lua", "loose/other.js", "loose/gone.lua"} {
		if _, _, err := Read(filepath.Join(dir, filepath.FromSlash(path))); err == nil {
			t.Errorf("%s was read", path)
		}
	}
}
