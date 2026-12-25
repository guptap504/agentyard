//go:build !windows

package matrix

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// proc is a process, with the environment it was started with.
type proc struct {
	PID, Parent int
	Command     string // and, on macOS, its environment after it
	Env         string
}

// procs is every process of this account.
func procs() ([]proc, error) {
	args := []string{"-axww", "-o", "pid=,ppid=,command="}
	if runtime.GOOS == "darwin" {
		args = []string{"-axEww", "-o", "pid=,ppid=,command="}
	}
	b, err := exec.Command("ps", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	var out []proc
	for l := range strings.Lines(string(b)) {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		var p proc
		p.PID, _ = strconv.Atoi(f[0])
		p.Parent, _ = strconv.Atoi(f[1])
		p.Command = strings.Join(f[2:], " ")
		p.Env = p.Command
		if runtime.GOOS != "darwin" {
			e, _ := os.ReadFile(filepath.Join("/proc", f[0], "environ"))
			p.Env = strings.ReplaceAll(string(e), "\x00", " ")
		}
		out = append(out, p)
	}
	return out, nil
}
