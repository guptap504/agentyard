package linktest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/guptap504/agentyard/internal/testkit"
)

// A disk that's really full: one of 40 MB, in a file.
func TestFullDisk(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("it takes a while to make a disk")
	}
	dir := testkit.ShortDir(t)
	img, at := filepath.Join(dir, "disk.dmg"), filepath.Join(dir, "d")
	if out, err := exec.Command("hdiutil", "create", "-size", "40m", "-fs", "APFS", "-volname", "linktest", img).CombinedOutput(); err != nil {
		t.Skipf("no disk to fill: %v: %s", err, out)
	}
	if out, err := exec.Command("hdiutil", "attach", img, "-nobrowse", "-mountpoint", at).CombinedOutput(); err != nil {
		t.Skipf("no disk to fill: %v: %s", err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("hdiutil", "detach", "-force", at).CombinedOutput(); err != nil {
			t.Errorf("%v: %s", err, out)
		}
	})
	n, a, b := pair(t)
	a.dir, b.dir = filepath.Join(at, "a"), filepath.Join(at, "b")
	for _, d := range []*daemon{a, b} {
		if err := os.Mkdir(d.dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { a.close(); b.close() }) // before the disk goes
	ballast := filepath.Join(at, "ballast")
	onFullDisk(t, n, a, b, func(full bool) {
		if !full {
			if err := os.Remove(ballast); err != nil {
				t.Fatal(err)
			}
			return
		}
		f, err := os.Create(ballast)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		for size := 1 << 20; size > 0; size /= 4 {
			for err = nil; err == nil; {
				_, err = f.Write(make([]byte, size))
			}
		}
	})
}
