//go:build !windows

package guest

import (
	"cmp"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/guptap504/agentyard/internal/sys"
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
	return cmp.Or(os.Getenv("SHELL"), passwdShell(), "/bin/sh")
}

// AccountShell is the shell of a new tab: the account's own first, where
// $SHELL may be the Rex server's (as spec's loginScript has it).
func AccountShell() string {
	for _, sh := range []string{passwdShell(), os.Getenv("SHELL")} {
		if fi, err := os.Stat(sh); err == nil && fi.Mode()&0o111 != 0 && !slices.Contains([]string{"nologin", "false"}, filepath.Base(sh)) {
			return sh
		}
	}
	return "/bin/sh"
}

// passwdShell is the shell of the account's passwd entry, or on macOS of
// its directory record ("" for none).
func passwdShell() string {
	uid := strconv.Itoa(os.Getuid())
	entry := func(b []byte) string {
		for l := range strings.SplitSeq(string(b), "\n") {
			if f := strings.Split(l, ":"); len(f) == 7 && f[2] == uid {
				return f[6]
			}
		}
		return ""
	}
	if b, err := os.ReadFile("/etc/passwd"); err == nil && entry(b) != "" {
		return entry(b)
	}
	if runtime.GOOS == "darwin" {
		if u, err := user.Current(); err == nil {
			out, _ := sys.Command("dscl", ".", "-read", "/Users/"+u.Username, "UserShell").Output()
			_, sh, _ := strings.Cut(strings.TrimSpace(string(out)), "UserShell: ")
			return sh
		}
		return ""
	}
	out, _ := sys.Command("getent", "passwd", uid).Output() // one of a directory service's
	return entry(out)
}
