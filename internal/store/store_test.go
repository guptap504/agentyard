package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func pkg(t *testing.T, text string) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range files {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f+" "+text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func holds(t *testing.T, dir, text string) {
	t.Helper()
	for _, f := range files {
		if b, err := os.ReadFile(filepath.Join(dir, f)); err != nil || string(b) != f+" "+text {
			t.Errorf("%s: %q, %v; want %q", f, b, err, text)
		}
	}
}

// What the command looks for beside itself is all in the copy.
func TestCopyHasTheBrowser(t *testing.T) {
	if !slices.Contains(files, "agentyard-browser.dll") || files[len(files)-1] != command {
		t.Errorf("the copy's files: %q", files)
	}
}

var one, two = Package{"a_1.0.0.0_x64__p", "a_p"}, Package{"a_1.1.0.0_x64__p", "a_p"}

func TestCopied(t *testing.T) {
	dir := Dir(t.TempDir())
	exe, err := copied(one, pkg(t, "one"), dir)
	if err != nil || exe != filepath.Join(dir, "agentyard.exe") {
		t.Fatal(exe, err)
	}
	holds(t, dir, "one")
	if p, ok := CopyOf(exe); !ok || p != one {
		t.Errorf("a copy of %+v, %v", p, ok)
	}
	// The same version again reads the package's files no more.
	if _, err := copied(one, t.TempDir(), dir); err != nil {
		t.Error(err)
	}
	// One that lost a file is made whole.
	os.Remove(filepath.Join(dir, files[0]))
	if _, err := copied(one, pkg(t, "one"), dir); err != nil {
		t.Error(err)
	}
	holds(t, dir, "one")
	// Another version takes the same path.
	if again, err := copied(two, pkg(t, "two"), dir); err != nil || again != exe {
		t.Error(again, err)
	}
	holds(t, dir, "two")
	if p, _ := CopyOf(exe); p != two {
		t.Errorf("a copy of %+v", p)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".old-") || strings.HasSuffix(e.Name(), ".new") {
			t.Errorf("left %s", e.Name())
		}
	}
}

// A package that can't be copied whole leaves the copy there was.
func TestCopiedFails(t *testing.T) {
	dir := Dir(t.TempDir())
	if _, err := copied(one, pkg(t, "one"), dir); err != nil {
		t.Fatal(err)
	}
	from := pkg(t, "two")
	os.Remove(filepath.Join(from, command))
	if _, err := copied(two, from, dir); err == nil {
		t.Fatal("no error")
	}
	holds(t, dir, "one")
	if p, _ := CopyOf(filepath.Join(dir, command)); p != one {
		t.Errorf("says it's %+v", p)
	}
}

func TestCopiedAtOnce(t *testing.T) {
	dir, from := Dir(t.TempDir()), pkg(t, "one")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := copied(one, from, dir); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	holds(t, dir, "one")
}

func TestNoPackage(t *testing.T) {
	exe := filepath.Join(t.TempDir(), command)
	if to, err := Command(exe, t.TempDir()); err != nil || to != exe {
		t.Error(to, err)
	}
	if _, ran, err := Run(exe, nil, t.TempDir()); ran || err != nil {
		t.Error("ran a copy", err)
	}
	if _, ok := CopyOf(exe); ok {
		t.Error("a copy of a package")
	}
}

func TestWaitRemoved(t *testing.T) {
	// Away for a moment, as in an update; an error isn't an answer.
	answers := []any{true, false, false, true, false, false, errors.New("busy"), false, false, false}
	i := 0
	r := Removal{time.Millisecond, 3, func(f string) (bool, error) {
		if f != "a_p" {
			t.Errorf("asked for %q", f)
		}
		a := answers[min(i, len(answers)-1)]
		i++
		err, _ := a.(error)
		in, _ := a.(bool)
		return in, err
	}}
	if !r.WaitRemoved(context.Background(), one) || i != len(answers) {
		t.Errorf("after %d looks", i)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Installed = func(string) (bool, error) { return true, nil }
	if r.WaitRemoved(ctx, one) {
		t.Error("removed, though it's there")
	}
}
