package sys

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// memoryAt reads /proc and the cgroup v2 tree at the given places.
func memoryAt(proc, cgroups string) (Memory, bool) {
	info := memNumbers(filepath.Join(proc, "meminfo"))
	total, ok1 := info["MemTotal:"]
	avail, ok2 := info["MemAvailable:"]
	if !ok1 || !ok2 {
		return Memory{}, false
	}
	swap := info["SwapFree:"] << 10
	r := Memory{Free: avail<<10 + swap, Total: total<<10 + info["SwapTotal:"]<<10}
	// Each limit from its own cgroup up to the root holds for all below it.
	b, _ := os.ReadFile(filepath.Join(proc, "self", "cgroup"))
	for l := range strings.Lines(string(b)) {
		at, ok := strings.CutPrefix(strings.TrimSpace(l), "0::/")
		if !ok {
			continue
		}
		for ; at != "." && at != ""; at = filepath.Dir(at) {
			dir := filepath.Join(cgroups, at)
			limit, ok := memNumber(filepath.Join(dir, "memory.max"))
			used, ok2 := memNumber(filepath.Join(dir, "memory.current"))
			if !ok || !ok2 {
				continue // "max", or no memory controller
			}
			left := limit - used + reclaimable(memNumbers(filepath.Join(dir, "memory.stat")))
			more := swap
			if limit, ok := memNumber(filepath.Join(dir, "memory.swap.max")); ok {
				used, _ := memNumber(filepath.Join(dir, "memory.swap.current"))
				more = min(swap, max(0, limit-used))
			}
			if left+more < r.Free {
				r = Memory{Free: left + more, Total: limit, Limited: true}
			}
		}
	}
	return r, true
}

// reclaimable is what a cgroup lets go of when it needs memory, as the
// kernel counts it for MemAvailable: files it can read again, in use lately
// ("active") or not, but for what programs that run have mapped, and its own
// caches.
func reclaimable(stat map[string]int64) int64 {
	return max(0, stat["active_file"]+stat["inactive_file"]-stat["file_mapped"]) + stat["slab_reclaimable"]
}

func memNumber(file string) (int64, bool) {
	b, err := os.ReadFile(file)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n, err == nil
}

// memNumbers are a file's lines of a name and a number.
func memNumbers(file string) map[string]int64 {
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
