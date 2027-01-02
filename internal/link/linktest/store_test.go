package linktest

import (
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// try has the daemon start on what there is, and says how that went. It's to
// be soon, one way or the other.
func (d *daemon) try(t *testing.T) (err error) {
	t.Helper()
	within(t, 20*time.Second, d.name+" to start, or to say why not", func() { err = d.open() })
	return err
}

// A folder that can't be written is an error at the start, and once it can be,
// the daemon starts.
func TestFolderNotWritable(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("a folder's mode keeps nobody out here")
	}
	n, a, b := pair(t)
	if err := os.Chmod(a.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(a.dir, 0o700)
	err := a.try(t)
	if err == nil {
		t.Error("it started")
	} else if !strings.Contains(err.Error(), a.dir) {
		t.Errorf("it doesn't say where: %v", err)
	}
	os.Chmod(a.dir, 0o700)
	a.start()
	b.start()
	a.task("b", "t-1", "hello")
	n.settle(t)
}

// files are those that the daemon keeps, and where: all but its socket.
func files(t *testing.T, dir string) (out []string) {
	filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			out = append(out, p)
		}
		return nil
	})
	if len(out) == 0 {
		t.Fatalf("no files in %s", dir)
	}
	return out
}

// A store that's damaged while the daemon is away, in any file and any way:
// the daemon starts, or says why not; what's lost of it isn't lost in silence;
// and what it takes from then on arrives.
func TestDamagedStore(t *testing.T) {
	t.Parallel()
	seeded(t, func(t *testing.T, r *rand.Rand) {
		for i := range pick(3, 16, 60) {
			r := fork(r)
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				n, a, b := pair(t)
				a.start()
				b.start()
				linked(t, a, b)
				for i := range 5 {
					a.task("b", fmt.Sprint("t-before-", i), "hello")
				}
				n.settle(t)
				b.close()
				for i := range 20 {
					a.task("b", fmt.Sprint("t-kept-", i), strings.Repeat("kept ", r.IntN(1000)))
				}
				until(t, 20*time.Second, "them to be kept", func() bool { return a.waiting("b") == 20 })
				a.close()
				how, nothing := damage(t, a.dir, r)
				before := len(a.log.warned())
				err := a.try(t)
				b.start()
				if err != nil {
					t.Logf("%s: %v", how, err)
					return
				}
				for i := range 5 {
					a.task("b", fmt.Sprint("t-after-", i), "hello")
				}
				got := func(what string) (k int) {
					b.book.mu.Lock()
					defer b.book.mu.Unlock()
					for key, g := range b.got {
						if strings.HasPrefix(key, "a task t-"+what) {
							if k++; g.times > 1 {
								t.Errorf("%s: %s came %d times", how, key, g.times)
							}
						}
					}
					return k
				}
				end := time.Now().Add(20 * time.Second)                  // each message waits for the disk, and many tests do at once
				if _, known := flaws["damage that ends a link"]; known { // it would be waited for in vain
					end = time.Now().Add(time.Second)
				}
				for (got("after") < 5 || got("kept") < 20 && a.waiting("b") > 0) && time.Now().Before(end) {
					time.Sleep(5 * time.Millisecond)
				}
				if k := got("after"); k < 5 && !flawed(t, "damage that ends a link") {
					t.Errorf("%s: of 5 that were sent after it %d arrived", how, k)
				}
				said := slices.DeleteFunc(a.log.warned()[before:], func(s string) bool { return strings.Contains(s, "can't reach") || strings.Contains(s, "link: down") })
				switch k := got("kept"); {
				case k == 20:
				case len(said) > 0:
					t.Logf("%s: of the 20 kept %d arrived, and it said: %.300s", how, k, said[0])
				case nothing:
					t.Logf("%s: of the 20 kept %d arrived; there was nothing to tell it by", how, k)
				case !flawed(t, "damage that isn't told"):
					t.Errorf("%s: of the 20 kept %d arrived, and nothing was said of the others", how, k)
				}
			})
		}
	})
}

// damage is an accident to one of dir's files; nothing says that it left none
// of them, which is how a new daemon begins.
func damage(t *testing.T, dir string, r *rand.Rand) (how string, nothing bool) {
	all := files(t, dir)
	p := all[r.IntN(len(all))]
	name, _ := filepath.Rel(dir, p)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	switch at := r.IntN(len(b) + 1); r.IntN(5) {
	case 0:
		how, b = fmt.Sprintf("%s cut to %d of its %d bytes", name, at, len(b)), b[:at]
	case 1:
		how, b, nothing = name+" emptied", nil, len(all) == 1
	case 2:
		end := min(len(b), at+1+r.IntN(4096))
		how = fmt.Sprintf("%s with noise at %d to %d of %d", name, at, end, len(b))
		for i := at; i < end; i++ {
			b[i] = byte(r.Uint32())
		}
	case 3:
		how = fmt.Sprintf("%s with zeros from %d of %d", name, at, len(b))
		clear(b[at:])
	default:
		how = name + " gone"
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		return how, len(all) == 1
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return how, nothing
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
