package matrix

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const systemPath = "/usr/bin:/bin:/usr/sbin:/sbin"

func systemEnv(e map[string]string, home string) {}

// fence keeps the programs of a test, whatever they are, from the Keychain
// (a harness asks it itself, past any stub on the PATH), from the user's own
// logins and agentyard, and from the internet but by the stand-in's proxy.
// AGENTYARD_MATRIX_NET=1 leaves the internet open, which a VM's template is
// built from. ps and login are setuid, which a fenced program can't start.
func (w *world) fence(argv []string) []string {
	if w.real && !w.dry {
		return w.readsOnly(argv)
	}
	home, _ := os.UserHomeDir()
	p := []string{"(version 1)", "(allow default)",
		`(deny mach-lookup (global-name "com.apple.SecurityServer") (global-name "com.apple.securityd.xpc") (global-name "com.apple.secd"))`,
		`(allow process-exec (literal "/bin/ps") (literal "/usr/bin/login") (with no-sandbox))`}
	if home != "" && !strings.HasPrefix(home, w.dir) {
		var d []string
		for _, x := range []string{".agentyard", ".claude", ".claude.json", ".codex", ".pi", ".gemini", ".copilot", ".config", ".aws", ".ssh", ".gnupg", ".local/share", "Library/Keychains", "Library/LaunchAgents", "Library/Application Support"} {
			if at := filepath.Join(home, x); !strings.HasPrefix(w.dir, at) {
				d = append(d, `(subpath "`+at+`")`)
			}
		}
		p = append(p, "(deny file-read* file-write* "+strings.Join(d, " ")+")")
	}
	if os.Getenv("AGENTYARD_MATRIX_NET") == "" {
		p = append(p, `(deny network-outbound (remote ip))`, `(allow network-outbound (remote ip "localhost:*"))`)
	}
	if w.vms { // a template is fetched and built by smolvm; its agents' VMs have no way out (internal/daemon/e2e.go)
		// The smolvm agentyard installs in the test's own folder, and what it
		// runs; its HOME is the test's too.
		p = append(p, `(allow process-exec (regex #"^`+regexp.QuoteMeta(w.in("m", "runtime"))+`/smolvm-[^/]+/") (with no-sandbox))`)
	}
	if w.far != nil && w.far.set.SSH != "" { // the user's ssh, for the test's own ssh alone
		p = append(p, `(allow process-exec (literal "`+w.far.set.SSH+`") (with no-sandbox))`)
	}
	return append([]string{"/usr/bin/sandbox-exec", "-p", strings.Join(p, "\n")}, argv...)
}
