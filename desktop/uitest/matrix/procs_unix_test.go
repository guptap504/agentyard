//go:build !windows

package matrix

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// proc is a process, with the environment it was started with.
type proc struct {
	PID, Parent int
	Command     string // and, on macOS, its environment after it
	Env         string
	Start       string // when it started: with the PID, which process it is
	Hidden      bool   // its environment can't be read
}

// procs is every process of this account.
func procs() ([]proc, error) {
	args := []string{"-axww", "-o", "pid=,ppid=,lstart=,command="}
	if runtime.GOOS == "darwin" {
		args = []string{"-axEww", "-o", "pid=,ppid=,lstart=,command="}
	}
	c := exec.Command("ps", args...)
	c.Env = append(os.Environ(), "LC_ALL=C") // lstart is five words
	b, err := c.Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	var out []proc
	limited := inSlice("self")
	for l := range strings.Lines(string(b)) {
		f := strings.Fields(l)
		if len(f) < 8 {
			continue
		}
		var p proc
		p.PID, _ = strconv.Atoi(f[0])
		if limited && !inSlice(f[0]) { // somebody else's: not even its environment is read
			continue
		}
		p.Parent, _ = strconv.Atoi(f[1])
		p.Start, p.Command = strings.Join(f[2:7], " "), strings.Join(f[7:], " ")
		p.Env = p.Command
		if runtime.GOOS != "darwin" {
			e, err := os.ReadFile(filepath.Join("/proc", f[0], "environ"))
			p.Hidden = errors.Is(err, os.ErrPermission) // it made itself undumpable
			p.Env = strings.ReplaceAll(string(e), "\x00", " ")
		}
		out = append(out, p)
	}
	return out, nil
}

func inSlice(pid string) bool {
	b, _ := os.ReadFile(filepath.Join("/proc", pid, "cgroup"))
	return strings.Contains(string(b), slice)
}

// older says that what started at a did so before b, or that it isn't known.
func older(a, b string) bool {
	x, err := time.Parse(time.ANSIC, a)
	y, err2 := time.Parse(time.ANSIC, b)
	return err != nil || err2 != nil || x.Before(y)
}

// become is cmd in place of this process.
func become(cmd *exec.Cmd) error {
	if cmd.Err != nil {
		return cmd.Err
	}
	return syscall.Exec(cmd.Path, cmd.Args, cmd.Environ())
}

const stopSignal = syscall.SIGSTOP
