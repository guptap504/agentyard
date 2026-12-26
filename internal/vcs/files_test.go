package vcs

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestFiles(t *testing.T) {
	dir := repo(t)
	names := func(folder string) string {
		t.Helper()
		l, err := Files(t.Context(), folder)
		if err != nil || l.More {
			t.Fatalf("%v %v", l, err)
		}
		return strings.Join(l.Files, " ")
	}
	for _, f := range slices.Clone(must(Files(t.Context(), dir)).Files) {
		if err := os.Remove(filepath.Join(dir, f)); err != nil { // tracked, and gone
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(dir, ".gitignore"), "*.log\n/build/\n")
	write(t, filepath.Join(dir, "main.go"), "x")
	odd := "tab\tand é.go"
	if runtime.GOOS == "windows" { // no tab in a name there
		odd = "tab and é.go"
	}
	write(t, filepath.Join(dir, "sub", odd), "x")
	write(t, filepath.Join(dir, "a.log"), "x")
	write(t, filepath.Join(dir, "build", "out"), "x")
	run(t, dir, "add", "main.go")
	if got := names(dir); got != ".gitignore main.go sub/"+odd {
		t.Errorf("a repo: %q", got)
	}
	if got := names(filepath.Join(dir, "sub")); got != odd {
		t.Errorf("a folder of it: %q", got)
	}
	if got := names(filepath.Join(dir, "build")); got != "out" {
		t.Errorf("a folder that it ignores: %q", got)
	}

	// Repos inside it: a submodule, and one it doesn't know.
	other := repo(t)
	write(t, filepath.Join(other, "lib.go"), "x")
	run(t, other, "add", ".")
	run(t, other, "commit", "-qm", "lib")
	run(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", other, "mod")
	run(t, dir, "clone", "-q", other, "apart")
	write(t, filepath.Join(dir, "apart", "new.go"), "x")
	for _, want := range []string{"mod/lib.go", "apart/lib.go", "apart/new.go", "main.go"} {
		if got := names(dir); !slices.Contains(strings.Split(got, " "), want) {
			t.Errorf("no %s in %q", want, got)
		}
	}

	// No repo, with one in it.
	plain := t.TempDir()
	write(t, filepath.Join(plain, "notes.md"), "x")
	write(t, filepath.Join(plain, "node_modules", "a", "index.js"), "x")
	write(t, filepath.Join(plain, "web", "node_modules", "a", "index.js"), "x")
	write(t, filepath.Join(plain, "web", "app.js"), "x")
	if err := os.Rename(filepath.Join(dir, "apart"), filepath.Join(plain, "apart")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(plain, "apart", ".gitignore"), "new.go\n")
	got := names(plain)
	for _, want := range []string{"notes.md", "web/app.js", "apart/lib.go"} {
		if !slices.Contains(strings.Split(got, " "), want) {
			t.Errorf("no %s in %q", want, got)
		}
	}
	if strings.Contains(got, "node_modules") || strings.Contains(got, "new.go") {
		t.Errorf("no repo: %q", got)
	}
}

// Past MaxNames, or what a message holds, it says that there are more.
func TestFilesMany(t *testing.T) {
	l := lister{room: 1 << 30}
	for i := 0; l.add(strconv.Itoa(i)); i++ {
	}
	if !l.out.More || len(l.out.Files) != MaxNames {
		t.Errorf("%d files, more %v", len(l.out.Files), l.out.More)
	}
	l = lister{room: 20}
	if !l.add("1234567") || l.add("12345678901") || !l.out.More {
		t.Error("over the room there is")
	}
}
