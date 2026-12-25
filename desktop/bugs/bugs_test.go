package bugs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
)

func stackOf(fn func()) (v any, stack []byte) {
	defer func() { v, stack = recover(), debug.Stack() }()
	fn()
	return
}

func TestLog(t *testing.T) {
	dir := t.TempDir()
	l := Open(dir, "1.2.3")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	l.now = func() time.Time { return now }
	read := func() string { b, _ := os.ReadFile(l.File()); return string(b) }
	bad := func(i int) func() { return func() { _ = []int{}[i] } }
	for i := range 5 { // one place, another word each time
		v, st := stackOf(bad(i))
		if again := l.Note("The editor", v, st); again != (i > 0) {
			t.Fatalf("%d: again is %v", i, again)
		}
	}
	s := read()
	if strings.Count(s, "The editor") != 1 || !strings.Contains(s, "agentyard 1.2.3, ") || !strings.Contains(s, "index out of range [0]") || !strings.Contains(s, "TestLog") || !strings.Contains(s, "2026-01-02 03:04:05") {
		t.Fatalf("log:\n%s", s)
	}
	v, st := stackOf(func() { panic(errors.New("a secret\n" + strings.Repeat("long ", 1000))) })
	l.Note("Another", v, st)
	if s := read(); !strings.Contains(s, "Another") || strings.Contains(s, strings.Repeat("long ", 70)) {
		t.Fatalf("log:\n%s", s)
	}
	now = now.Add(2 * time.Minute)
	v, st = stackOf(bad(1))
	l.Note("The editor", v, st)
	if s := read(); !strings.Contains(s, "(4 more like") {
		t.Fatalf("log:\n%s", s)
	}
	for range 40 {
		now = now.Add(2 * time.Minute)
		l.Note("big", v, append(st, make([]byte, maxStack)...))
	}
	var size int64
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		fi, _ := e.Info()
		size += fi.Size()
	}
	if len(es) != 2 || size > 2*(maxFile+maxStack+4096) {
		t.Fatalf("%d files, %d bytes", len(es), size)
	}
	Open("", "").Note("x", v, st) // no folder
}

func TestFatal(t *testing.T) {
	defer debug.SetCrashOutput(nil, debug.CrashOptions{})
	dir := filepath.Join(t.TempDir(), "app")
	l := Open(dir, "1")
	if s := l.Fatal(); s != "" {
		t.Fatalf("first: %q", s)
	}
	os.WriteFile(filepath.Join(dir, "crash.log"), []byte("fatal error: concurrent map writes\n\x1b]52;c;eA==\a\u202e\n"), 0o600)
	if s := l.Fatal(); !strings.Contains(s, "concurrent map") || strings.ContainsAny(s, "\x1b\a\u202e") {
		t.Fatalf("second: %q", s)
	}
	if s := l.Fatal(); s != "" {
		t.Fatalf("third: %q", s)
	}
	b, _ := os.ReadFile(l.File())
	if strings.Count(string(b), "concurrent map") != 1 {
		t.Fatalf("log: %s", b)
	}
}

func TestPartOf(t *testing.T) {
	st := func(fns ...string) []byte {
		s := "goroutine 1 [running]:\nruntime/debug.Stack()\n\tx.go:1\ngithub.com/guptap504/agentyard/desktop/ui/shell.catch(0x1)\n\tx.go:2\npanic({0x1, 0x2})\n\tpanic.go:1\n"
		for _, f := range fns {
			s += f + "(0x1, {0x2, 0x3})\n\tfile.go:3 +0x10\n"
		}
		return []byte(s)
	}
	const d = "github.com/guptap504/agentyard/desktop/"
	for want, s := range map[string][]byte{
		"The editor":   st("runtime.goPanicIndex", d+"ui/kit.Button.func1", d+"ui/editor.(*doc).save", d+"ui/shell.x"),
		"The terminal": st("github.com/egoist/mygo/plugins/terminal.(*view).refresh"),
		"The window":   st(d+"ui/app.(*App).Do", d+"ui/shell.(*Shell).View.func2"),
		"The app":      st("strings.Repeat", "github.com/egoist/mygo/ui.(*engine).handle"),
	} {
		if got := PartOf(s); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

// runs.log tells an orderly end from a crash and from neither.
func TestRuns(t *testing.T) {
	dir := t.TempDir()
	start := func(crashed bool) *Log { l := Open(dir, "1.2.3"); l.Began(crashed); return l }
	l := start(false)
	l.Ended("quit")
	l.Ended("again")
	start(false) // killed
	start(false) // crashes
	start(true).Ended("quit")
	b, err := os.ReadFile(filepath.Join(dir, "runs.log"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, x := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		_, what, _ := strings.Cut(x, "  ")
		got = append(got, strings.Fields(what)[0]+" "+what[strings.LastIndexByte(what, ' ')+1:])
	}
	pid := "started " + fmt.Sprint(os.Getpid())
	want := []string{pid, "ended: quit", pid, "the off", pid, "the bugs.log", pid, "ended: quit"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	for range 400 {
		start(false).Ended("quit")
	}
	if fi, _ := os.Stat(filepath.Join(dir, "runs.log")); fi.Size() > maxRuns+200 {
		t.Errorf("%d bytes", fi.Size())
	}
}

// A link or a folder in a log's place has nothing written through it, and
// what can't be written isn't said to be.
func TestLogInTheWay(t *testing.T) {
	dir, mine := t.TempDir(), filepath.Join(t.TempDir(), "mine.txt")
	os.WriteFile(mine, []byte("mine"), 0o600)
	for _, f := range []string{"bugs.log", "crash.log", "runs.log"} {
		if err := os.Symlink(mine, filepath.Join(dir, f)); err != nil {
			t.Skip(err)
		}
	}
	l := Open(dir, "1")
	defer debug.SetCrashOutput(nil, debug.CrashOptions{})
	if last := l.Fatal(); last != "" {
		t.Errorf("a crash of %q", last)
	}
	l.Began(false)
	l.Note("The app", "x", []byte("s"))
	if b, _ := os.ReadFile(mine); string(b) != "mine" {
		t.Errorf("the linked file is %q now", b)
	}
	if b, _ := os.ReadFile(l.File()); !strings.Contains(string(b), "The app") {
		t.Errorf("the log has %q", b)
	}
	dir = t.TempDir()
	os.MkdirAll(filepath.Join(dir, "bugs.log", "x"), 0o700)
	l = Open(dir, "1")
	l.Note("The app", "x", []byte("s"))
	if l.File() != "" {
		t.Error("says it's written down, and it isn't")
	}
}
