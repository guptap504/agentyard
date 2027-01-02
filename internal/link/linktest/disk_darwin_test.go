package linktest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
		for try := 0; ; try++ { // the system may be looking at it just then
			out, err := exec.Command("hdiutil", "detach", "-force", at).CombinedOutput()
			if err == nil {
				return
			}
			if try == 10 {
				t.Errorf("%v: %s", err, out)
				return
			}
			time.Sleep(time.Second)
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

// onFullDisk fills the disk that a and b are on with fill, and empties it: no
// message is said to be kept that isn't, none is lost, and with room again all
// goes on by itself.
func onFullDisk(t *testing.T, n *network, a, b *daemon, fill func(full bool)) {
	a.reply, b.reply = true, true
	n.toldTwice, n.takenTwice = flawed(t, "told twice after a full disk"), flawed(t, "taken again on a full disk")
	a.start()
	b.start()
	linked(t, a, b)
	a.task("b", "t-before", "hello")
	n.settle(t)
	fill(true)
	for i := range 30 {
		a.task("b", fmt.Sprint("t-full-", i), strings.Repeat("x", 20_000))
		b.task("a", fmt.Sprint("t-full-", i), strings.Repeat("x", 20_000))
	}
	until(t, 20*time.Second, "one of them to say that it has no room", func() bool {
		return slices.ContainsFunc(append(a.log.warned(), b.log.warned()...), func(s string) bool { return strings.Contains(s, "not sent") })
	})
	time.Sleep(time.Second)
	fill(false)
	n.settle(t)
	// And at the start, which may fail but not hang.
	a.close()
	fill(true)
	err := a.try(t)
	fill(false)
	if err != nil {
		t.Logf("the start: %v", err)
		until(t, 20*time.Second, "a to start once there's room", func() bool { return a.try(t) == nil })
	}
	a.task("b", "t-after", "hello")
	n.settle(t)
}
