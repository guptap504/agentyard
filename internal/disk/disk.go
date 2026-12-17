// Package disk measures free space and sizes, and runs the free-space
// preflight before a template build or a VM create: both fail fast with a
// clear message, instead of filling the disk and failing at ENOSPC halfway.
package disk

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// GB is a decimal gigabyte, the unit sizes are shown in.
const GB = 1_000_000_000

// LowWater is the free space under which a build or create warns (without
// failing), and status warns.
const LowWater = 5 * GB

// Free is the space available to this user on path's volume. A path that
// doesn't exist yet is measured at its nearest existing parent.
func Free(path string) (int64, error) {
	var st syscall.Statfs_t
	p := existing(path)
	if err := syscall.Statfs(p, &st); err != nil {
		return 0, fmt.Errorf("free space on %s: %w", p, err)
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// existing is path, or its nearest parent that exists.
func existing(path string) string {
	p := filepath.Clean(path)
	for {
		if _, err := os.Stat(p); err == nil {
			return p
		}
		parent := filepath.Dir(p)
		if parent == p {
			return p
		}
		p = parent
	}
}

// volume identifies path's file system, so two paths on one volume are
// checked once. ok is false if it can't be told.
func volume(path string) (id string, ok bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(existing(path), &st) != nil {
		return "", false
	}
	return fmt.Sprint(st.Fsid), true // Val on darwin, X__val on linux
}

// Allocated is the disk space path takes: the blocks allocated to it and,
// for a directory, everything under it. Symlinks aren't followed. Sparse
// files (a VM's 20 GiB storage.raw) count only what they really use.
func Allocated(path string) int64 {
	return walk(path, func(fi fs.FileInfo) int64 {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			return st.Blocks * 512
		}
		return fi.Size()
	})
}

// Apparent is the logical size of path and everything under it (tests use
// sparse files with it).
func Apparent(path string) int64 {
	return walk(path, func(fi fs.FileInfo) int64 {
		if fi.Mode().IsRegular() {
			return fi.Size()
		}
		return 0
	})
}

func walk(path string, size func(fs.FileInfo) int64) int64 {
	var n int64
	seen := map[[2]uint64]bool{} // hard links count once
	filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 && !fi.IsDir() {
			k := [2]uint64{uint64(st.Dev), st.Ino}
			if seen[k] {
				return nil
			}
			seen[k] = true
		}
		n += size(fi)
		return nil
	})
	return n
}

// Human is a size for people: "1.3 GB", "0.3 GB", "12 MB", "4 KB".
func Human(n int64) string {
	switch {
	case n >= GB/10:
		return fmt.Sprintf("%.1f GB", float64(n)/GB)
	case n >= 1_000_000:
		return fmt.Sprintf("%d MB", (n+500_000)/1_000_000)
	case n >= 1000:
		return fmt.Sprintf("%d KB", (n+500)/1000)
	case n > 0:
		return fmt.Sprintf("%d B", n)
	}
	return "0 B"
}

// Item is one thing on disk that smolmesh made: a template, a VM, a build
// dir, a state dir or a storage seed.
type Item struct {
	Kind  string `json:"kind"` // template, build, build_vm, vm, state, seed
	Name  string `json:"name"`
	Path  string `json:"path,omitempty"`
	Bytes int64  `json:"bytes"`
	Why   string `json:"why,omitempty"`
}

// Label is the item for people: "VM backend-agent", "template 37a0…".
func (it Item) Label() string {
	kind := map[string]string{"vm": "VM", "build_vm": "build VM", "build": "build dir", "state": "state dir"}[it.Kind]
	if kind == "" {
		kind = it.Kind
	}
	return kind + " " + it.Name
}

// Reclaim is what `smolmesh clean` would free, and the biggest things
// smolmesh owns, for a preflight failure's message.
type Reclaim struct {
	Biggest []Item `json:"biggest,omitempty"`
	Frees   int64  `json:"frees"`
}

// Check is the free-space preflight for one smolmesh home.
type Check struct {
	// Paths are the volumes an operation writes to: the smolmesh home and
	// smolvm's cache dir. Paths on one volume are checked once.
	Paths []string
	// Free replaces disk.Free (tests).
	Free func(path string) (int64, error)
	// Reclaim, if set, says what smolmesh clean would free. It's only
	// called when there isn't enough room, or little is left.
	Reclaim func(ctx context.Context) Reclaim
}

// ErrNoSpace is a preflight that found too little free space. No smolvm
// call was made.
type ErrNoSpace struct {
	What string // "build template 37a054365942", "create VM backend-agent"
	Path string // a path on the volume that's short
	Free int64
	Need int64
	Reclaim
	check *Check
}

func (e *ErrNoSpace) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "not enough disk space to %s: %s free on the volume of %s, needs about %s", e.What, Human(e.Free), e.Path, Human(e.Need))
	if len(e.Biggest) > 0 {
		parts := make([]string, len(e.Biggest))
		for i, it := range e.Biggest {
			parts[i] = it.Label() + " " + Human(it.Bytes)
		}
		b.WriteString("; biggest smolmesh items: " + strings.Join(parts, ", "))
	}
	if e.Frees > 0 {
		b.WriteString("; smolmesh clean frees " + Human(e.Frees))
	}
	return b.String()
}

// Hint is the next thing to do.
func (e *ErrNoSpace) Hint() string {
	if e.Frees > 0 {
		return "smolmesh clean shows what it would remove (" + Human(e.Frees) + "); smolmesh clean --yes removes it"
	}
	return "make room on the volume of " + e.Path + " (smolmesh clean finds nothing of smolmesh's to remove)"
}

// Enough re-checks the volumes: whether the operation would fit now.
func (e *ErrNoSpace) Enough() bool {
	if e.check == nil {
		return false
	}
	for _, p := range e.check.distinct() {
		free, err := e.check.free(p)
		if err != nil || free < e.Need {
			return false
		}
	}
	return true
}

// IsNoSpace reports whether err says the disk is full: a preflight, or an
// ENOSPC from a file write or from smolvm.
func IsNoSpace(err error) bool {
	if err == nil {
		return false
	}
	if errors.As(err, new(*ErrNoSpace)) || errors.Is(err, syscall.ENOSPC) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, s := range []string{"no space left", "not enough free disk space", "not enough disk space", "os error 28", "enospc"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

func (c *Check) free(path string) (int64, error) {
	if c.Free != nil {
		return c.Free(path)
	}
	return Free(path)
}

// distinct is Paths, one per volume.
func (c *Check) distinct() []string {
	var out []string
	var seen []string
	for _, p := range c.Paths {
		if p == "" {
			continue
		}
		if id, ok := volume(p); ok && c.Free == nil {
			if slices.Contains(seen, id) {
				continue
			}
			seen = append(seen, id)
		} else if slices.Contains(out, p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// Need checks that every volume has need bytes free for what. use is what
// the operation keeps once it's done (a template, a VM): if less than
// LowWater would be left after it, warn says so. A nil Check checks
// nothing.
func (c *Check) Need(ctx context.Context, what string, need, use int64) (warn string, err error) {
	if c == nil {
		return "", nil
	}
	lowest, lowPath := int64(-1), ""
	for _, p := range c.distinct() {
		free, err := c.free(p)
		if err != nil {
			continue // can't tell: let the operation say
		}
		if free < need {
			e := &ErrNoSpace{What: what, Path: p, Free: free, Need: need, check: c}
			if c.Reclaim != nil {
				e.Reclaim = c.Reclaim(ctx)
			}
			return "", e
		}
		if lowest < 0 || free < lowest {
			lowest, lowPath = free, p
		}
	}
	if lowest >= 0 && lowest-use < LowWater {
		warn = fmt.Sprintf("low on disk space: about %s will be free on the volume of %s after this (under %s)", Human(max(lowest-use, 0)), lowPath, Human(LowWater))
		if c.Reclaim != nil {
			if r := c.Reclaim(ctx); r.Frees > 0 {
				warn += "; smolmesh clean frees " + Human(r.Frees)
			}
		}
	}
	return warn, nil
}
