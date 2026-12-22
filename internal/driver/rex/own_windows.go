package rex

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/guptap504/agentyard/internal/proc"
	"github.com/guptap504/agentyard/internal/rexhome"
)

// processAlive reports whether pid runs.
func processAlive(pid int) bool { return rexhome.Alive(pid) }

// processOurs reports whether pid (from server.json) is still a rex
// program, not another that took the pid since: Windows gives no other
// process's command line cheaply, so its image name is what's checked.
func processOurs(pid int, _ string) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return false
	}
	return strings.EqualFold(filepath.Base(windows.UTF16ToString(buf[:n])), "rex.exe")
}

func processKill(pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}

// startRun starts agentyard's own server as rex server run, itself: with
// a console of its own that has no window (CREATE_NO_WINDOW), so neither
// it nor the console programs it starts show a window on the desktop, in
// its own process group and out of this process's job, so it outlives the
// daemon. Its output goes where rex server start puts it, beside its
// state.
var startRun = func(o *Own) (int, string, error) {
	key := rexhome.StateKey(o.d.server)
	dir := filepath.Join(o.stateDir, "servers")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, "", err
	}
	logPath := filepath.Join(dir, key+".log")
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, "", err
	}
	defer logf.Close()
	cmd := proc.Command(o.d.bin, "server", "run", "--listen", o.d.server, "--state-dir", o.stateDir, "--config", o.config, "--log-format", "text")
	cmd.Env = cleanEnv()
	cmd.Stdout, cmd.Stderr = logf, logf
	flags := uint32(windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags | windows.CREATE_BREAKAWAY_FROM_JOB}
	err = cmd.Start()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) { // a job that forbids leaving: start in it
		cmd = proc.Command(o.d.bin, cmd.Args[1:]...)
		cmd.Env, cmd.Stdout, cmd.Stderr = cleanEnv(), logf, logf
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
		err = cmd.Start()
	}
	if err != nil {
		return 0, "", err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release() // it runs on: never waited for
	return pid, logPath, nil
}
