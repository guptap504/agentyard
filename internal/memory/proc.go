package memory

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// at reads /proc and the cgroup v2 tree at the given places.
func at(proc, cgroups string) (Room, bool) {
	info := numbers(filepath.Join(proc, "meminfo"))
	total, ok1 := info["MemTotal:"]
	avail, ok2 := info["MemAvailable:"]
	if !ok1 || !ok2 {
		return Room{}, false
	}
	swap := info["SwapFree:"] << 10
	r := Room{Free: avail<<10 + swap, Total: total<<10 + info["SwapTotal:"]<<10}
	// Each limit from its own cgroup up to the root holds for all below it.
	b, _ := os.ReadFile(filepath.Join(proc, "self", "cgroup"))
	for l := range strings.Lines(string(b)) {
		at, ok := strings.CutPrefix(strings.TrimSpace(l), "0::/")
		if !ok {
			continue
		}
		for ; at != "." && at != ""; at = filepath.Dir(at) {
			dir := filepath.Join(cgroups, at)
			limit, ok := number(filepath.Join(dir, "memory.max"))
			used, ok2 := number(filepath.Join(dir, "memory.current"))
			if !ok || !ok2 {
				continue // "max", or no memory controller
			}
			// Files it can read again are let go first.
			left := limit - used + numbers(filepath.Join(dir, "memory.stat"))["inactive_file"]
			more := swap
			if limit, ok := number(filepath.Join(dir, "memory.swap.max")); ok {
				used, _ := number(filepath.Join(dir, "memory.swap.current"))
				more = min(swap, max(0, limit-used))
			}
			if left+more < r.Free {
				r = Room{Free: left + more, Total: limit, Limited: true}
			}
		}
	}
	return r, true
}

func number(file string) (int64, bool) {
	b, err := os.ReadFile(file)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n, err == nil
}

// numbers are a file's lines of a name and a number.
func numbers(file string) map[string]int64 {
	b, _ := os.ReadFile(file)
	m := map[string]int64{}
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) > 1 {
			if n, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				m[f[0]] = n
			}
		}
	}
	return m
}
