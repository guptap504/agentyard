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

func freeMemory() int {
	b, _ := os.ReadFile("/proc/meminfo")
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "MemAvailable:" {
			kb, _ := strconv.Atoi(f[1])
			return kb >> 10
		}
	}
	return -1
}
