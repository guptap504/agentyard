//go:build !windows

package guest

import (
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/guptap504/agentyard/internal/proc"
)

// detach runs cmd in a session of its own, with no controlling terminal,
// and makes its cancel kill that whole process group (a startup file's
// background programs too).
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}

// LoginShell is the account's shell: $SHELL, else its passwd entry's (or,
// on macOS, its directory record's), else /bin/sh.
func LoginShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh
	}
	uid := strconv.Itoa(os.Getuid())
	if b, err := os.ReadFile("/etc/passwd"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Split(l, ":"); len(f) == 7 && f[2] == uid && f[6] != "" {
				return f[6]
			}
		}
	}
	if runtime.GOOS == "darwin" {
		if u, err := user.Current(); err == nil {
			out, _ := proc.Command("dscl", ".", "-read", "/Users/"+u.Username, "UserShell").Output()
			if _, sh, ok := strings.Cut(strings.TrimSpace(string(out)), "UserShell: "); ok && sh != "" {
				return sh
			}
		}
	}
	return "/bin/sh"
}
