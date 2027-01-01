package guest

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// procRoot is /proc; tests point it at a fake tree.
var procRoot = "/proc"

// controllingTTY is the terminal the agent's harness runs on, e.g.
// /dev/pts/0, or "" if there is none (or no /proc, as on macOS). Only the
// guest can see it, and the broker needs it to write agentyard's badge
// records to the agent's pty (PLAN.md §3 "Badges").
//
// A hook's own stdio are pipes, and a harness may start hooks without its
// controlling terminal (slice 3: tty_nr in the hook's /proc/self/stat is
// 0), so the first check usually finds nothing. The answer comes from the
// parent walk: the harness's process that ran the hook has the pty
// `machine exec -t` made on its stdin. The stat check stays first for a
// harness that does pass its terminal on.
func controllingTTY() string {
	if p := ttyFromStat(procRoot + "/self/stat"); p != "" {
		return p
	}
	pid := "self"
	for range 8 {
		ppid := statField(procRoot+"/"+pid+"/stat", 1)
		if ppid == "" || ppid == "0" || ppid == "1" {
			return ""
		}
		pid = ppid
		for _, fd := range []string{"0", "1", "2"} {
			if t, err := os.Readlink(procRoot + "/" + pid + "/fd/" + fd); err == nil && isTTYPath(t) {
				return t
			}
		}
	}
	return ""
}

func isTTYPath(p string) bool {
	return strings.HasPrefix(p, "/dev/pts/") || (strings.HasPrefix(p, "/dev/tty") && p != "/dev/tty")
}

// statField returns field i (0 = state) after the command name of a
// /proc/<pid>/stat file. The name is in parentheses and may hold spaces.
func statField(path string, i int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	s := string(b)
	j := strings.LastIndexByte(s, ')')
	if j < 0 {
		return ""
	}
	f := strings.Fields(s[j+1:])
	if i >= len(f) {
		return ""
	}
	return f[i]
}

// ttyFromStat decodes tty_nr (field 4 after the name) into a device path.
func ttyFromStat(path string) string {
	n, err := strconv.ParseUint(statField(path, 4), 10, 32)
	if err != nil || n == 0 {
		return ""
	}
	major := (n >> 8) & 0xfff
	minor := (n & 0xff) | ((n >> 12) & 0xfff00)
	var p string
	switch {
	case major >= 136 && major <= 143: // Unix98 pty slaves
		p = fmt.Sprintf("/dev/pts/%d", (major-136)<<8|minor)
	case major == 4 && minor < 64:
		p = fmt.Sprintf("/dev/tty%d", minor)
	case major == 4:
		p = fmt.Sprintf("/dev/ttyS%d", minor-64)
	default:
		return ""
	}
	return p
}
