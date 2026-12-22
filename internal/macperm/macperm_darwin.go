package macperm

import (
	"context"
	"encoding/binary"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/guptap504/agentyard/internal/proc"
)

// appOf walks from pid up its parents to the first that runs from an .app
// bundle.
func appOf(pid int) string {
	for range 32 {
		if pid <= 1 {
			return ""
		}
		if a := bundleOf(exePath(pid)); a != "" {
			return a
		}
		kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
		if err != nil {
			return ""
		}
		pid = int(kp.Eproc.Ppid)
	}
	return ""
}

// exePath is the path a process was started from (kern.procargs2: argc,
// then the executable's path).
func exePath(pid int) string {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(b) < 5 {
		return ""
	}
	_ = binary.LittleEndian.Uint32(b) // argc
	s := b[4:]
	if i := strings.IndexByte(string(s), 0); i >= 0 {
		s = s[:i]
	}
	return string(s)
}

// About is the app's part of a Status, without asking macOS.
func About(ctx context.Context, app string) Status {
	st := Status{App: app}
	if app != "" {
		st.Name = nameOf(app)
		if out, err := proc.CommandContext(ctx, "codesign", "-dv", app).CombinedOutput(); err == nil {
			st.AdHoc = strings.Contains(string(out), "Signature=adhoc")
		}
	}
	return st
}

// check asks macOS from a child process, which macOS judges as this one.
const check = `ObjC.import("ApplicationServices");
ObjC.bindFunction("CGPreflightScreenCaptureAccess", ["bool", []]);
"ax=" + $.AXIsProcessTrusted() + " sr=" + $.CGPreflightScreenCaptureAccess()`

// Check says who agents are judged by (app, from App) and what macOS
// grants them. It asks only: it never makes macOS prompt.
func Check(ctx context.Context, app string) Status {
	st := About(ctx, app)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := proc.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", check).Output()
	if err != nil {
		st.Error = "couldn't ask macOS: " + err.Error()
		return st
	}
	r := strings.TrimSpace(string(out))
	st.Checked = strings.HasPrefix(r, "ax=")
	st.Accessibility = strings.Contains(r, "ax=true")
	st.ScreenRecording = strings.Contains(r, "sr=true")
	return st
}
