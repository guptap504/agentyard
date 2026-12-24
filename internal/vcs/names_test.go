package vcs

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The app has a name that isn't UTF-8 as JSON gives it: one such file used
// to keep every file from being staged with it.
func TestNamesNotUTF8(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("file names are Unicode here")
	}
	you(t)
	dir := repo(t)
	r, ctx := open(t, dir), context.Background()
	write(t, filepath.Join(dir, "caf\xe9.txt"), "x\n")
	write(t, filepath.Join(dir, "ok.txt"), "x\n")
	both := []string{"caf\uFFFD.txt", "ok.txt"}
	index := func() map[string]File { return byPath(must(r.Status(ctx))) }
	if err := r.Stage(ctx, both); err != nil {
		t.Fatal(err)
	}
	if f := index()["caf\xe9.txt"]; f.Index != "A" {
		t.Errorf("staged: %+v", f)
	}
	if err := r.Unstage(ctx, both); err != nil {
		t.Fatal(err)
	}
	if err := r.Discard(ctx, both[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "caf\xe9.txt")); !os.IsNotExist(err) {
		t.Error("not deleted:", err)
	}
	// Two that look the same: neither is taken for the other.
	write(t, filepath.Join(dir, "a\xe9"), "x\n")
	write(t, filepath.Join(dir, "a\xea"), "x\n")
	if err := r.Discard(ctx, []string{"a\uFFFD"}); err == nil || !strings.Contains(err.Error(), "2 files show as") {
		t.Errorf("err = %v", err)
	}
	if f := index(); f["a\xe9"].Work != "?" || f["a\xea"].Work != "?" {
		t.Errorf("files: %+v", f)
	}
}
