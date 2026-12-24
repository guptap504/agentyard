package recovery

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/testpath"
)

func text(s string) func() Copy {
	return func() Copy { return Copy{Agent: "web", Path: "a.txt", Base: Hash("old"), Text: []byte(s)} }
}

func files(t *testing.T, dir string) int {
	t.Helper()
	x, _ := os.ReadDir(filepath.Join(dir, "recovery"))
	return len(x)
}

func wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no ", what)
		}
	}
}

func TestDraft(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	s.Soon, s.Late = 20*time.Millisecond, 60*time.Millisecond
	d := s.Draft()
	var got atomic.Int32
	// While someone types, it's written, but not at each key.
	for end := time.Now().Add(200 * time.Millisecond); time.Now().Before(end); time.Sleep(time.Millisecond) {
		d.Put(func() Copy { got.Add(1); return text("a\xff\r\n")() })
	}
	wait(t, "copy", func() bool { return files(t, dir) == 1 })
	if n := got.Load(); n < 1 || n > 6 {
		t.Errorf("written %d times", n)
	}
	d.Flush()
	if testpath.UnixModes {
		x := filepath.Join(dir, "recovery")
		a, _ := os.Stat(x)
		b, _ := os.Stat(s.file(d.id))
		if a.Mode().Perm() != 0o700 || b.Mode().Perm() != 0o600 {
			t.Errorf("modes %v %v", a.Mode(), b.Mode())
		}
	}

	// The next run has it, and takes it over.
	n := Open(dir)
	left := n.Left()
	if len(left) != 1 || string(left[0].Text) != "a\xff\r\n" || left[0].Agent != "web" || left[0].Base != Hash("old") {
		t.Fatalf("left: %+v", left)
	}
	e := n.Draft()
	e.Adopt(left[0].ID)
	e.Put(text("more"))
	e.Flush()
	if x := Open(dir).Left(); len(x) != 1 || string(x[0].Text) != "more" {
		t.Errorf("left: %+v", x)
	}
	// Dropped, a write that was to come doesn't bring it back.
	e.Put(text("late"))
	e.Drop()
	time.Sleep(50 * time.Millisecond)
	e.Flush()
	if files(t, dir) != 0 {
		t.Error("it's still there")
	}
	// Changed again, it's kept again.
	e.Put(text("again"))
	e.Flush()
	if files(t, dir) != 1 {
		t.Error("no new one")
	}
}

func TestDropAsItWrites(t *testing.T) {
	dir := t.TempDir()
	d := Open(dir).Draft()
	in, out := make(chan bool), make(chan bool)
	d.Put(func() Copy { in <- true; <-out; return text("x")() })
	go d.Flush()
	<-in
	done := make(chan bool)
	go func() { d.Drop(); close(done) }()
	time.Sleep(10 * time.Millisecond)
	close(out)
	<-done
	if files(t, dir) != 0 {
		t.Error("the write brought it back")
	}
}

func TestLimits(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	s.File, s.Count = 100, 2
	var failed []string
	s.Failed = func(_, _ string, err error) { failed = append(failed, err.Error()) }
	big := s.Draft()
	secret := strings.Repeat("secret", 100)
	big.Put(text(secret))
	big.Flush()
	big.Put(text(secret))
	big.Flush()
	if len(failed) != 1 || strings.Contains(failed[0], "secret") {
		t.Errorf("told %q", failed)
	}
	again := 0
	s.Failed = func(_, _ string, err error) {
		if err == nil {
			again++
		}
	}
	for range 2 {
		big.Put(text("small now"))
		big.Flush()
	}
	if again != 1 {
		t.Errorf("told %d times that it's kept again", again)
	}
	big.Drop()
	s.Failed = func(_, _ string, err error) { failed = append(failed, err.Error()) }
	for range 3 {
		d := s.Draft()
		d.Put(text("x"))
		d.Flush()
	}
	if files(t, dir) != 2 || len(failed) != 2 {
		t.Errorf("%d files, told %q", files(t, dir), failed)
	}

	// Old ones go, those cut off, and the oldest of too many.

	os.WriteFile(s.file("cut"), []byte(`{"agent":"web","pa`), 0o600)
	os.WriteFile(filepath.Join(dir, "recovery", "x.tmp"), []byte("half"), 0o600)
	os.WriteFile(s.file("old"), []byte(`{"agent":"web","path":"b","at":"2020-01-01T00:00:00Z","text":""}`), 0o600)

	n := Open(dir)
	// What was cut off is put aside, not deleted, and told of once.
	if x := n.Left(); len(x) != 2 || files(t, dir) != 3 || len(n.Damaged) != 1 {
		t.Errorf("%d left, %d files, damaged %q", len(x), files(t, dir), n.Damaged)
	}
	if b, _ := os.ReadFile(n.Damaged[0]); string(b) != `{"agent":"web","pa` {
		t.Errorf("put aside: %q", b)
	}
	n = Open(dir)
	n.Count = 1
	if x := n.Left(); len(x) != 1 || files(t, dir) != 2 || len(n.Damaged) != 0 {
		t.Errorf("%d left, %d files", len(x), files(t, dir))
	}
	if Open("").Left() != nil {
		t.Error("no folder has some")
	}
}
