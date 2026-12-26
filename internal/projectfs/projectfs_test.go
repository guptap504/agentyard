package projectfs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/testpath"
)

// project makes a folder with a file, a subfolder and a .git, and a
// folder outside it with a secret.
func project(t *testing.T) (dir, outside string) {
	t.Helper()
	base := t.TempDir()
	dir, outside = filepath.Join(base, "proj"), filepath.Join(base, "outside")
	for _, d := range []string{filepath.Join(dir, "src"), filepath.Join(dir, ".git"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o640)
	os.WriteFile(filepath.Join(dir, ".env"), []byte("X=1\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "src", "a.ts"), []byte("export {}\n"), 0o644)
	os.WriteFile(filepath.Join(outside, "secret"), []byte("hunter2\n"), 0o600)
	return dir, outside
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need developer mode on Windows:", err)
		}
		t.Fatal(err)
	}
}

func open(t *testing.T, dir string) *FS {
	t.Helper()
	f, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestListSortsAndSkipsGit(t *testing.T) {
	dir, _ := project(t)
	os.MkdirAll(filepath.Join(dir, "Zdir"), 0o755)
	l, err := open(t, dir).List("")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range l.Entries {
		names = append(names, e.Name)
	}
	if got := strings.Join(names, " "); got != "src Zdir .env main.go" {
		t.Errorf("entries: %s", got)
	}
	if l, err := open(t, dir).List("src"); err != nil || len(l.Entries) != 1 || l.Entries[0].Name != "a.ts" || l.Path != "src" {
		t.Errorf("src: %+v %v", l, err)
	}
}

func TestReadStatWrite(t *testing.T) {
	dir, _ := project(t)
	f := open(t, dir)
	r, err := f.Read("main.go")
	if err != nil || r.Content != "package main\n" || r.Size != 13 || !r.Exists {
		t.Fatalf("read: %+v %v", r, err)
	}
	st, err := f.Stat("main.go")
	if err != nil || st.Size != r.Size || !st.Mtime.Equal(r.Mtime) {
		t.Errorf("stat: %+v %v", st, err)
	}
	if st, err := f.Stat("gone.go"); err != nil || st.Exists {
		t.Errorf("stat of a missing file: %+v %v", st, err)
	}
	w, err := f.Write("main.go", []byte("package main\n\nfunc main() {}\n"), &r.Stat)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "main.go"))
	if string(b) != "package main\n\nfunc main() {}\n" || w.Size != int64(len(b)) {
		t.Errorf("after the write: %q %+v", b, w)
	}
	// Its mode is kept, and no temp file is left beside it.
	if fi, _ := os.Stat(filepath.Join(dir, "main.go")); testpath.UnixModes && fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode())
	}
	if es, _ := os.ReadDir(dir); len(es) != 4 {
		t.Errorf("left behind: %v", es)
	}
	// A save on top of a change made since it was read is refused.
	if _, err := f.Write("main.go", []byte("mine"), &r.Stat); !errors.Is(err, ErrConflict) {
		t.Errorf("a stale write: %v", err)
	}
	// A new file, in a folder that's there.
	if _, err := f.Write("src/b.ts", []byte("x"), nil); err != nil {
		t.Errorf("new file: %v", err)
	}
	if _, err := f.Write("nope/b.ts", []byte("x"), nil); err == nil {
		t.Error("a new file in a folder that isn't there")
	}
}

func TestReadRefusesLargeAndBinary(t *testing.T) {
	dir, _ := project(t)
	os.WriteFile(filepath.Join(dir, "big.txt"), []byte(strings.Repeat("a", MaxEncoded+1)), 0o644)
	// Under MaxEncoded on disk, over it once escaped (each < is six bytes).
	os.WriteFile(filepath.Join(dir, "escaped.html"), []byte(strings.Repeat("<", MaxEncoded/4)), 0o644)
	os.WriteFile(filepath.Join(dir, "bin"), []byte("ELF\x00\x01"), 0o644)
	os.WriteFile(filepath.Join(dir, "latin1"), []byte("caf\xe9\n"), 0o644)
	// A few MB of ordinary text opens.
	os.WriteFile(filepath.Join(dir, "log.txt"), []byte(strings.Repeat("a line of a log file\n", 5<<20/21)), 0o644)
	f := open(t, dir)
	if got, err := f.Read("log.txt"); err != nil || len(got.Content) < 4<<20 {
		t.Errorf("a 5 MB text file: %v", err)
	}
	for name, want := range map[string]string{"big.txt": "too large", "escaped.html": "escaped when sent", "bin": "binary", "latin1": "UTF-8", "src": "folder"} {
		if _, err := f.Read(name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEscapes(t *testing.T) {
	dir, outside := project(t)
	symlink(t, filepath.Join(outside, "secret"), filepath.Join(dir, "to-secret"))
	symlink(t, outside, filepath.Join(dir, "out"))                  // a symlinked parent
	symlink(t, filepath.Join(dir, "src"), filepath.Join(dir, "in")) // inside: fine
	symlink(t, filepath.Join(dir, "nowhere"), filepath.Join(dir, "dangling"))
	etc := "/etc"
	if runtime.GOOS == "windows" {
		etc = os.Getenv("SystemRoot")
	}
	symlink(t, etc, filepath.Join(dir, "etc"))
	f := open(t, dir)

	bad := []string{
		"..", "../outside/secret", "src/../../outside/secret", "src/../..",
		filepath.Join(outside, "secret"), "/etc/passwd",
		"to-secret", "out/secret", "out/new", "out", "etc", "etc/passwd", "etc/new-file",
		"dangling",
	}
	if runtime.GOOS == "windows" {
		bad = append(bad, `C:\Windows\win.ini`, `src\..\..\outside\secret`, "C:x", "main.go:stream")
	}
	for _, p := range bad {
		if _, err := f.Read(p); err == nil {
			t.Errorf("read %s", p)
		}
		if _, err := f.Stat(p); err == nil {
			t.Errorf("stat %s", p)
		}
		if _, err := f.List(p); err == nil {
			t.Errorf("list %s", p)
		}
		if _, err := f.Write(p, []byte("pwned"), nil); err == nil {
			t.Errorf("write %s", p)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "secret")); string(b) != "hunter2\n" {
		t.Errorf("the secret was changed: %q", b)
	}
	if es, _ := os.ReadDir(outside); len(es) != 1 {
		t.Errorf("a file was made outside: %v", es)
	}
	if _, err := os.Lstat(filepath.Join(dir, "nowhere")); err == nil {
		t.Error("a write through the dangling link made its target")
	}
	// A symlink inside the folder works, and a write goes to its target,
	// keeping the link.
	if r, err := f.Read("in/a.ts"); err != nil || r.Content != "export {}\n" {
		t.Errorf("in/a.ts: %+v %v", r, err)
	}
	if _, err := f.Write("in/a.ts", []byte("export const x = 1\n"), nil); err != nil {
		t.Error(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "src", "a.ts")); string(b) != "export const x = 1\n" {
		t.Errorf("src/a.ts: %q", b)
	}
	// The listing says which links lead out.
	l, err := f.List("")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Entry{}
	for _, e := range l.Entries {
		got[e.Name] = e
	}
	if e := got["out"]; !e.Link || !e.Outside || e.Dir {
		t.Errorf("out: %+v", e)
	}
	if e := got["in"]; !e.Link || e.Outside || !e.Dir {
		t.Errorf("in: %+v", e)
	}
	if e := got["to-secret"]; !e.Outside {
		t.Errorf("to-secret: %+v", e)
	}
	if e := got["dangling"]; !e.Outside {
		t.Errorf("dangling: %+v", e)
	}
}

// The project's folder itself may be reached through a symlink (macOS's
// /tmp, /var): paths in it are still inside.
func TestFolderThroughASymlink(t *testing.T) {
	dir, _ := project(t)
	link := filepath.Join(t.TempDir(), "link")
	symlink(t, dir, link)
	f := open(t, link)
	if r, err := f.Read("main.go"); err != nil || r.Content != "package main\n" {
		t.Errorf("%+v %v", r, err)
	}
	if _, err := f.Read("../outside/secret"); err == nil {
		t.Error("escaped")
	}
}

func TestOpenNeedsAnAbsoluteFolder(t *testing.T) {
	if _, err := Open("proj"); err == nil {
		t.Error("a relative folder")
	}
	if _, err := Open(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a missing folder")
	}
}

// EncodedSize is what encoding/json writes, byte for byte.
func TestEncodedSize(t *testing.T) {
	for _, s := range []string{"", "plain", `"quoted" \back\`, "tabs\tand\nlines\r\b\f", "\x00\x01\x1f\x7f", "<a href=\"x\">&amp;</a>",
		"caf\u00e9 \u65e5\u672c \U0001F600", "\u2028\u2029", "bad \xff\xfe utf-8 \xe2\x82", strings.Repeat("go ", 1000)} {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if got := EncodedSize(s); got != len(b) {
			t.Errorf("%q: EncodedSize %d, json.Marshal %d", s, got, len(b))
		}
	}
	if TooLarge(strings.Repeat("a", MaxEncoded-2)) != "" || TooLarge(strings.Repeat("a", MaxEncoded-1)) == "" {
		t.Error("TooLarge's edge")
	}
}

// Replacing a file in one step needs no leave of the file's own mode: a
// read-only one is refused all the same.
func TestWriteReadOnly(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	os.WriteFile(p, []byte("mine"), 0o444)
	t.Cleanup(func() { os.Chmod(p, 0o644) })
	f, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write("f", []byte("other"), nil); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("wrote a read-only file: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "mine" {
		t.Errorf("it has %q", b)
	}
}

// A file that wasn't there, and is by now, isn't written over.
func TestWriteWhereNothingWas(t *testing.T) {
	dir := t.TempDir()
	f, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write("f", []byte("one"), &Stat{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write("f", []byte("two"), &Stat{}); !errors.Is(err, ErrConflict) {
		t.Errorf("a second one: %v", err)
	}
}

// A name that isn't UTF-8, as the app has it from JSON, is the file's; two
// that look the same are neither. (Only Linux keeps such names.)
func TestNamesThatArentUTF8(t *testing.T) {
	dir, _ := project(t)
	names := []entryName{"a\xffb", "a\ufffdc", "x\xff\xfe", "plain"}
	if got := shownAs(names, "a\ufffdb"); !slices.Equal(got, []string{"a\xffb"}) {
		t.Errorf("%q", got)
	}
	if got := shownAs(append(names, "a\xfeb"), "a\ufffdb"); len(got) != 2 {
		t.Errorf("%q", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, "d\xff"), 0o755); err != nil {
		t.Skip("this file system has no such names:", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "d\xff", "a\xffb"), []byte("hello"), 0o644); err != nil {
		t.Skip(err)
	}
	f, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const shown = "d\ufffd/a\ufffdb"
	got, err := f.Read(shown)
	if err != nil || got.Content != "hello" || got.Path != shown {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := f.Write(shown, []byte("changed"), &got.Stat); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "d\xff", "a\xffb")); string(b) != "changed" {
		t.Errorf("wrote %q", b)
	}
	if l, err := f.List("d\ufffd"); err != nil || len(l.Entries) != 1 {
		t.Errorf("%+v, %v", l, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "d\xff", "a\xfeb"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if es, _ := os.ReadDir(filepath.Join(dir, "d\xff")); len(es) == 1 {
		return // Windows names both a\ufffdb: they're one file
	}
	if _, err := f.Read(shown); err == nil || !strings.Contains(err.Error(), "2 names show as") {
		t.Errorf("two that look the same: %v", err)
	}
}

type entryName string

func (e entryName) Name() string { return string(e) }
