package matrix

import (
	"bufio"
	"fmt"
	"io/fs"
	"os/exec"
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

// usesOf asks ps, top (the footprint, as Activity Monitor's Memory) and lsof.
func usesOf(pids []int) (map[int]use, error) {
	list := make([]string, len(pids))
	for i, p := range pids {
		list[i] = strconv.Itoa(p)
	}
	b, _ := exec.Command("ps", "-o", "pid=,rss=,time=", "-p", strings.Join(list, ",")).Output() // fails if one just ended
	out := map[int]use{}
	for l := range strings.Lines(string(b)) {
		f := strings.Fields(l)
		if len(f) != 3 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		rss, _ := strconv.ParseFloat(f[1], 64)
		cpu := 0.0
		for _, x := range strings.Split(f[2], ":") {
			v, _ := strconv.ParseFloat(x, 64)
			cpu = cpu*60 + v
		}
		out[pid] = use{RSS: rss, Private: -1, CPU: cpu, FDs: 0}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("ps says nothing of %v", pids)
	}
	b, err := exec.Command("top", "-l", "1", "-stats", "pid,mem,th").Output()
	if err != nil {
		return nil, fmt.Errorf("top: %w", err)
	}
	for l := range strings.Lines(string(b)) {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		u, ok := out[pid]
		if err != nil || !ok {
			continue
		}
		mem := strings.TrimRight(f[1], "+-")
		unit := map[byte]float64{'B': 1. / 1024, 'K': 1, 'M': 1024, 'G': 1 << 20}[mem[len(mem)-1]]
		v, _ := strconv.ParseFloat(mem[:len(mem)-1], 64)
		th, _, _ := strings.Cut(f[2], "/")
		u.Private = v * unit
		u.Threads, _ = strconv.Atoi(th)
		out[pid] = u
	}
	c := exec.Command("lsof", "-nP", "-w", "-F", "pf", "-p", strings.Join(list, ","))
	b, _ = c.Output() // exits with 1 when one of them just ended
	pid := 0
	for sc := bufio.NewScanner(strings.NewReader(string(b))); sc.Scan(); {
		l := sc.Text()
		if len(l) < 2 {
			continue
		}
		if l[0] == 'p' {
			pid, _ = strconv.Atoi(l[1:])
		} else if u, ok := out[pid]; ok && l[1] >= '0' && l[1] <= '9' { // not txt, cwd
			u.FDs++
			out[pid] = u
		}
	}
	return out, nil
}

// freeMemory is how many MB can be had without swapping, -1 if not known.
func freeMemory() int {
	b, err := exec.Command("memory_pressure", "-Q").Output()
	if err != nil {
		return -1
	}
	total, free := 0, -1
	for l := range strings.Lines(string(b)) {
		if _, x, ok := strings.Cut(l, "The system has "); ok {
			n, _, _ := strings.Cut(x, " ")
			total, _ = strconv.Atoi(n)
		}
		if _, x, ok := strings.Cut(l, "free percentage: "); ok {
			free, _ = strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(x), "%")))
		}
	}
	if total == 0 || free < 0 {
		return -1
	}
	return total / 100 * free >> 20
}
