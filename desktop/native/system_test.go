package native

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestStartFolder(t *testing.T) {
	for _, x := range [][4]string{
		{"linux", "", "/home/you", "/home/you"}, {"linux", "/src", "/home/you", "/src"}, {"darwin", "", "/Users/you", ""},
	} {
		if got := startFolder(x[0], x[1], x[2]); got != x[3] {
			t.Errorf("startFolder(%q, %q) = %q", x[0], x[1], got)
		}
	}
}

// A watch that's stopped is gone: its goroutines end, and with them what the
// system keeps for it. An editor that shows starts one, and an app open for
// days has started thousands.
func TestWatchFolderEnds(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "a", "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	sys := New(nil)
	// One first, and ended: what the first watch of a program starts and
	// keeps (a thread of the system's, say) isn't a watch's.
	round := func(n int) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		var changes atomic.Int64
		done := make(chan error, n)
		for range n {
			go func() { done <- sys.WatchFolder(ctx, dir, func() { changes.Add(1) }) }()
		}
		for end := time.Now().Add(10 * time.Second); changes.Load() < int64(n); time.Sleep(5 * time.Millisecond) { // each says so once it's up
			if time.Now().After(end) {
				t.Fatalf("%d of %d watches are up", changes.Load(), n)
			}
		}
		cancel()
		for range n {
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("a watch that was stopped didn't end")
			}
		}
	}
	round(1)
	settled := func() int {
		n := runtime.NumGoroutine()
		for range 200 {
			time.Sleep(10 * time.Millisecond)
			if m := runtime.NumGoroutine(); m == n {
				return n
			} else {
				n = m
			}
		}
		return n
	}
	// The files it has open too, where they can be counted: a watch is one
	// or more on Linux.
	files := func() int {
		for _, d := range []string{"/proc/self/fd", "/dev/fd"} {
			if l, err := os.ReadDir(d); err == nil {
				return len(l)
			}
		}
		return 0
	}
	before, open := settled(), files()
	for range 5 {
		round(20)
	}
	now := files()
	for end := time.Now().Add(5 * time.Second); now > open+2 && time.Now().Before(end); now = files() { // a watch closes its files as it ends, a moment after it returned
		time.Sleep(20 * time.Millisecond)
	}
	if now > open+2 {
		t.Errorf("%d files open before a hundred watches, %d after they ended", open, now)
		if l, err := os.ReadDir("/dev/fd"); err == nil {
			for _, x := range l {
				to, _ := os.Readlink("/dev/fd/" + x.Name())
				t.Logf("%s %s", x.Name(), to)
			}
		}
	}
	if after := settled(); after > before {
		buf := make([]byte, 1<<16)
		t.Errorf("%d goroutines before a hundred watches, %d after they ended:\n%s", before, after, buf[:runtime.Stack(buf, true)])
	}
}
