package disk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestHuman(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 12: "12 B", 4_000: "4 KB", 12_400_000: "12 MB", 99_000_000: "99 MB", 300_000_000: "0.3 GB", 1_300_000_000: "1.3 GB", 20 * GB: "20.0 GB"} {
		if got := Human(n); got != want {
			t.Errorf("Human(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestNeed(t *testing.T) {
	free := int64(1_300_000_000)
	calls := 0
	c := &Check{Paths: []string{"/a", "/b"}, Free: func(p string) (int64, error) {
		if p == "/b" {
			return 50 * GB, nil
		}
		return free, nil
	}, Reclaim: func(context.Context) Reclaim {
		calls++
		return Reclaim{Frees: 2_100_000_000, Biggest: []Item{{Kind: "vm", Name: "old-agent", Bytes: 900_000_000}, {Kind: "template", Name: "ff1a6fe0f434", Bytes: 300_000_000}}}
	}}
	_, err := c.Need(context.Background(), "build template 37a054365942", 3*GB, 300_000_000)
	var ns *ErrNoSpace
	if !errors.As(err, &ns) || ns.Path != "/a" {
		t.Fatalf("need: %v", err)
	}
	if want := "not enough disk space to build template 37a054365942: 1.3 GB free on the volume of /a, needs about 3.0 GB; biggest agentyard items: VM old-agent 0.9 GB, template ff1a6fe0f434 0.3 GB; agentyard clean frees 2.1 GB"; err.Error() != want {
		t.Errorf("error:\n%s\nwant:\n%s", err, want)
	}
	if ns.Hint() != "agentyard clean shows what it would remove (2.1 GB); agentyard clean --yes removes it" {
		t.Errorf("hint: %s", ns.Hint())
	}
	if ns.Enough() || !IsNoSpace(fmt.Errorf("vm: %w", err)) {
		t.Error("enough, or not no-space")
	}
	free = 3 * GB
	if !ns.Enough() {
		t.Error("not enough after freeing")
	}
	// Enough room, but under 5 GB left after: a warning, no error.
	calls = 0
	warn, err := c.Need(context.Background(), "create VM x", GB, GB)
	if err != nil || !strings.HasPrefix(warn, "low on disk space: about 2.0 GB will be free on the volume of /a after this (under 5.0 GB); agentyard clean frees 2.1 GB") || calls != 1 {
		t.Errorf("warn %q, err %v, reclaim calls %d", warn, err, calls)
	}
	free = 20 * GB
	calls = 0
	if warn, err := c.Need(context.Background(), "create VM x", GB, GB); warn != "" || err != nil || calls != 0 {
		t.Errorf("plenty: %q %v (reclaim calls %d)", warn, err, calls)
	}
	if warn, err := (*Check)(nil).Need(context.Background(), "x", GB, GB); warn != "" || err != nil {
		t.Error("a nil check checks something")
	}
}

func TestIsNoSpace(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}, true},
		{errors.New("smolvm pack create: No space left on device (os error 28) (STORAGE_ERROR)"), true},
		{errors.New("not enough free disk space: need at least 5 bytes, 1 available"), true},
		{errors.New("smolvm machine create: busy"), false},
		{nil, false},
	} {
		if got := IsNoSpace(c.err); got != c.want {
			t.Errorf("IsNoSpace(%v) = %v", c.err, got)
		}
	}
}

func TestSizes(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), make([]byte, 10_000), 0o644)
	f, _ := os.Create(filepath.Join(dir, "sparse"))
	if err := makeSparse(f); err != nil {
		t.Fatal(err)
	}
	f.Truncate(GB)
	f.Close()
	os.Link(filepath.Join(dir, "a"), filepath.Join(dir, "a-link"))
	if n := Apparent(dir); n != GB+10_000 {
		t.Errorf("apparent = %d", n)
	}
	if n := Allocated(dir); n < 10_000 || n > 1_000_000 {
		t.Errorf("allocated = %d (the sparse file takes no room, the hard link counts once)", n)
	}
	if free, err := Free(filepath.Join(dir, "not", "yet")); err != nil || free <= 0 {
		t.Errorf("free = %d, %v", free, err)
	}
}
