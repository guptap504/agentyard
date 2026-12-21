package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/guptap504/agentyard/internal/atomicfile"
)

// How long the previous harness has to exit after SIGTERM, then after
// SIGKILL.
var (
	replaceGrace = 5 * time.Second
	replaceKill  = 2 * time.Second
)

// replacePrevious ends the harness a previous launch with the same
// pidfile started, if it still runs, with every process it started, then
// records this one (which is about to become the harness). A sandbox's
// exec (docker exec, runsc exec, smolvm machine exec) leaves its process
// running when its client goes, so a restart that keeps the sandbox would
// otherwise run the new harness beside the old one.
//
// The pidfile holds the pid and its start time, so a pid since reused by
// another process is never signalled; this process and its ancestors
// never are either. A previous harness that's gone may still have left
// processes in its session: those are ended too.
func replacePrevious(pidfile string) error {
	endPrevious(pidfile)
	self := os.Getpid()
	st, ok := procStat(self)
	if !ok {
		return fmt.Errorf("no /proc/%d/stat", self)
	}
	if err := os.MkdirAll(filepath.Dir(pidfile), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(pidfile, []byte(fmt.Sprintf("%d %d\n", self, st.start)), 0o600)
}

// endPrevious ends the harness pidfile records, with what it started,
// if it still runs (guest end: the daemon's, before a restart's launch).
func endPrevious(pidfile string) {
	if pid, start, ok := readPidfile(pidfile); ok {
		// Gone, it may have left children in its session (whose id is
		// its pid: no other process can take that id while they live).
		if st, ok := procStat(pid); !ok || st.start == start {
			endTree(pid)
		}
	}
}

func readPidfile(path string) (pid int, start uint64, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, false
	}
	f := strings.Fields(string(b))
	if len(f) != 2 {
		return 0, 0, false
	}
	pid, err1 := strconv.Atoi(f[0])
	start, err2 := strconv.ParseUint(f[1], 10, 64)
	return pid, start, err1 == nil && err2 == nil && pid > 1
}

type stat struct {
	ppid, sid int
	start     uint64
}

// procStat reads a process's parent, session and start time (clock
// ticks since boot) from /proc/<pid>/stat.
func procStat(pid int) (stat, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return stat{}, false
	}
	// pid (comm) state ppid pgrp session tty tpgid flags minflt cminflt
	// majflt cmajflt utime stime cutime cstime priority nice threads
	// itrealvalue starttime …; comm may hold spaces and parentheses.
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 {
		return stat{}, false
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 20 {
		return stat{}, false
	}
	ppid, err1 := strconv.Atoi(f[1])
	sid, err2 := strconv.Atoi(f[3])
	start, err3 := strconv.ParseUint(f[19], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return stat{}, false
	}
	return stat{ppid: ppid, sid: sid, start: start}, true
}

// tree is root and the processes under it (by parent, or in its session
// when it leads one: a child it detached still counts), never this
// process or its ancestors.
func tree(root int) []int {
	procs := map[int]stat{}
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		if pid, err := strconv.Atoi(e.Name()); err == nil {
			if st, ok := procStat(pid); ok {
				procs[pid] = st
			}
		}
	}
	spare := map[int]bool{}
	for p := os.Getpid(); p > 1 && !spare[p]; p = procs[p].ppid {
		spare[p] = true
	}
	in := map[int]bool{root: true}
	for changed := true; changed; {
		changed = false
		for pid, st := range procs {
			if !in[pid] && (in[st.ppid] || st.sid == root) {
				in[pid], changed = true, true
			}
		}
	}
	var out []int
	for pid := range in {
		if _, alive := procs[pid]; alive && !spare[pid] {
			out = append(out, pid)
		}
	}
	return out
}

// endTree sends root's tree SIGHUP and SIGTERM (a harness's own way out:
// it saves its conversation), waits for it, then SIGKILLs what's left.
func endTree(root int) {
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGTERM} {
		for _, pid := range tree(root) {
			_ = syscall.Kill(pid, sig)
		}
	}
	if waitGone(root, replaceGrace) {
		return
	}
	for _, pid := range tree(root) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	waitGone(root, replaceKill)
}

// waitGone waits up to d for root's tree to be gone (zombies count as
// gone: their parent reaps them, or they're the sandbox init's).
func waitGone(root int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		alive := false
		for _, pid := range tree(root) {
			if !zombie(pid) {
				alive = true
				break
			}
		}
		if !alive {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func zombie(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	i := strings.LastIndexByte(string(b), ')')
	return i < 0 || i+2 >= len(b) || b[i+2] == 'Z' || b[i+2] == 'X'
}
