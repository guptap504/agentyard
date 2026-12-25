package matrix

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func blocks(i fs.FileInfo) int64 {
	if st, ok := i.Sys().(*syscall.Stat_t); ok {
		return st.Blocks * 512
	}
	return i.Size()
}

func usesOf(pids []int) (map[int]use, error) {
	out := map[int]use{}
	for _, pid := range pids {
		at := filepath.Join("/proc", strconv.Itoa(pid))
		b, err := os.ReadFile(filepath.Join(at, "stat"))
		if err != nil {
			continue // it ended
		}
		_, rest, _ := strings.Cut(string(b), ") ")
		f := strings.Fields(rest) // from field 3 on
		if len(f) < 22 {
			continue
		}
		n := func(i int) float64 { v, _ := strconv.ParseFloat(f[i], 64); return v }
		u := use{CPU: (n(11) + n(12)) / 100, Threads: int(n(17)), RSS: n(21) * float64(os.Getpagesize()) / 1024, Private: -1, FDs: -1}
		if b, err := os.ReadFile(filepath.Join(at, "smaps_rollup")); err == nil {
			for l := range strings.Lines(string(b)) {
				if x := strings.Fields(l); len(x) > 1 && x[0] == "Pss:" {
					u.Private, _ = strconv.ParseFloat(x[1], 64)
				}
			}
		}
		if es, err := os.ReadDir(filepath.Join(at, "fd")); err == nil {
			u.FDs = len(es)
		}
		out[pid] = u
	}
	return out, nil
}

// freeMemory is what the computer has available, or less if this container
// (its cgroup, version 2) may take less.
func freeMemory() int {
	free := -1
	b, _ := os.ReadFile("/proc/meminfo")
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "MemAvailable:" {
			kb, _ := strconv.Atoi(f[1])
			free = kb >> 10
		}
	}
	const at = "/sys/fs/cgroup/"
	b, _ = os.ReadFile(at + "memory.max")
	limit, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil { // none: "max", or not a cgroup of its own
		return free
	}
	b, _ = os.ReadFile(at + "memory.stat")
	for l := range strings.Lines(string(b)) { // what can't be dropped, as the file cache can
		if f := strings.Fields(l); len(f) == 2 && (f[0] == "anon" || f[0] == "kernel" || f[0] == "shmem") {
			n, _ := strconv.Atoi(f[1])
			limit -= n
		}
	}
	if left := max(0, limit>>20); free < 0 || left < free {
		free = left
	}
	return free
}
