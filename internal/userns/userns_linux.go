package userns

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/guptap504/agentyard/internal/proc"
)

func getACL(p, name string) ([]entry, error) {
	b := make([]byte, 1024)
	n, err := unix.Getxattr(p, name, b)
	if err != nil {
		return nil, err
	}
	return decode(b[:n])
}

func setACL(p, name string, es []entry) error { return unix.Setxattr(p, name, encode(es), 0) }

func statOwner(info fs.FileInfo) (uint32, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

func statIDs(info fs.FileInfo) (int, int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return int(st.Uid), int(st.Gid), true
}

// EnginePID is a process in rootless Docker's user namespace: its
// daemon, from $XDG_RUNTIME_DIR/docker.pid.
func EnginePID() (int, error) {
	run := os.Getenv("XDG_RUNTIME_DIR")
	if run == "" {
		run = filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
	}
	b, err := os.ReadFile(filepath.Join(run, "docker.pid"))
	if err != nil {
		return 0, fmt.Errorf("rootless Docker's daemon: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, fmt.Errorf("rootless Docker's daemon: %s: %w", filepath.Join(run, "docker.pid"), err)
	}
	return pid, nil
}

// AgentHostUID is the uid the container's agent is on this machine.
func AgentHostUID() (int, error) {
	pid, err := EnginePID()
	if err != nil {
		return -1, err
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/uid_map", pid))
	if err != nil {
		return -1, err
	}
	if uid := HostUID(string(b), ContainerAgentUID); uid >= 0 {
		return uid, nil
	}
	return -1, fmt.Errorf("rootless Docker maps no uid %d", ContainerAgentUID)
}

// Reclaim gives the agent's files under dirs back to this user: this
// binary's `guest reclaim`, in the engine's user namespace.
func Reclaim(ctx context.Context, dirs []string) error {
	var live []string
	for _, d := range dirs {
		if _, err := os.Lstat(d); err == nil {
			live = append(live, d)
		}
	}
	if len(live) == 0 {
		return nil
	}
	pid, err := EnginePID()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	nsenter, err := exec.LookPath("nsenter")
	if err != nil {
		return errors.New("giving the agent's files back needs nsenter (util-linux)")
	}
	args := append([]string{"-U", "--preserve-credentials", "-t", strconv.Itoa(pid), "--", self, "guest", "reclaim"}, live...)
	if out, err := proc.CommandContext(ctx, nsenter, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("giving the agent's files back: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
