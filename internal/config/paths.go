package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Dir is the agentyard home: $AGENTYARD_HOME, or ~/.agentyard.
func Dir(getenv func(string) string, userHome string) string {
	if d := getenv("AGENTYARD_HOME"); d != "" {
		return d
	}
	return filepath.Join(userHome, ".agentyard")
}

// MeshFile is the mesh config inside the agentyard home.
func MeshFile(dir string) string { return filepath.Join(dir, "mesh.yaml") }

// These are the daemon's, in the agentyard home: what each machine said last
// of its agents (daemon/agentlist.go), the ports you had forwarded
// (daemon/ports.go), and which computer's logins agents here use
// (daemon/lender.go).
const (
	ListedFile   = "listed.json"
	ForwardsFile = "forwards.json"
	LendersFile  = "lenders.json"
)

// SpecFileName is the per-project agent spec, checked into the repo.
const SpecFileName = ".agentyard.yaml"

// ExpandPath turns "~" and "~/…" into paths under home and cleans the
// result. Paths must be absolute after expansion; "~user" isn't supported.
func ExpandPath(p, home string) (string, error) {
	switch {
	case p == "":
		return "", fmt.Errorf("empty path")
	case p == "~":
		p = home
	case strings.HasPrefix(p, "~/"), filepath.Separator == '\\' && strings.HasPrefix(p, `~\`):
		p = filepath.Join(home, p[2:])
	case strings.HasPrefix(p, "~"):
		return "", fmt.Errorf("%q: only ~ and ~/… are expanded, not ~user", p)
	}
	p = onSystemDrive(p)
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%q: must be absolute or start with ~/", p)
	}
	return filepath.Clean(p), nil
}

// onSystemDrive puts a Windows path that's rooted but has no drive
// (\code\x, or /code/x as in a Unix-minded mesh.yaml) on the system
// drive, where Windows would look for it. Elsewhere, and for other
// paths, p is unchanged.
func onSystemDrive(p string) string {
	if filepath.Separator != '\\' || filepath.VolumeName(p) != "" || p == "" || (p[0] != '/' && p[0] != '\\') {
		return p
	}
	if len(p) > 1 && (p[1] == '/' || p[1] == '\\') {
		return p // \\server\share without its share: not ours to fix
	}
	d := os.Getenv("SystemDrive")
	if len(d) != 2 || d[1] != ':' {
		d = "C:"
	}
	return d + p
}

// CheckRemotePath checks a path on another machine, whatever this one
// is: ~ or ~/… (the remote user's home), a Unix absolute path, or a
// Windows one (C:\…, ~\…).
func CheckRemotePath(p string) error {
	switch {
	case p == "":
		return fmt.Errorf("empty path")
	case p == "~", strings.HasPrefix(p, "~/"), strings.HasPrefix(p, `~\`):
		return nil
	case strings.HasPrefix(p, "~"):
		return fmt.Errorf("%q: only ~ and ~/… are expanded, not ~user", p)
	case strings.HasPrefix(p, "/"), IsWindowsPath(p):
		return nil
	}
	return fmt.Errorf("%q: must be absolute or start with ~/", p)
}

// AbbrevPath is the inverse of ExpandPath for display: a path under home
// is shown as ~/….
func AbbrevPath(p, home string) string {
	if home == "" || home == "/" {
		return p
	}
	// On Windows C:/Users/Me is c:\users\me too.
	is := func(a, b string) bool { return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b) }
	sep := string(filepath.Separator)
	q, h := filepath.FromSlash(p), strings.TrimSuffix(filepath.FromSlash(home), sep)
	if is(q, h) {
		return "~"
	}
	if len(q) > len(h) && is(q[:len(h)+1], h+sep) {
		return "~/" + filepath.ToSlash(q[len(h)+1:]) // ~/ on Windows too: mesh.yaml's form
	}
	return p
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// ValidName checks a project, orchestrator or host name. Names become VM
// names (<name>-agent), Rex session labels and socket file names, so they
// are short lowercase words with dashes.
func ValidName(s string) error {
	if !namePattern.MatchString(s) {
		return fmt.Errorf("%q is not a valid name: use lowercase letters, digits and dashes, starting with a letter or digit, at most 40 characters", s)
	}
	if strings.HasSuffix(s, "-") {
		return fmt.Errorf("%q is not a valid name: it ends with a dash", s)
	}
	return nil
}

// OrchestratorSession is the Rex session that every orchestrator's window
// is in.
const OrchestratorSession = "mesh"

// NewName checks the name of an agent that is being added: ValidName, and
// two kinds of name that an agent from before may keep and a new one can't
// have. "mesh" is the session the orchestrators' windows share, and a name
// with two dashes in a row can be a worker's socket (project--task).
func NewName(s string) error {
	switch err := ValidName(s); {
	case err != nil:
		return err
	case s == OrchestratorSession:
		return fmt.Errorf("%q is agentyard's own name for the orchestrators' session: pick another name", s)
	case strings.Contains(s, "--"):
		return fmt.Errorf("%q has two dashes in a row, which agentyard keeps for a project's workers: pick another name", s)
	}
	return nil
}

// SanitizeName derives a name from a folder name for `agentyard add`:
// lowercase, with runs of other characters turned into single dashes.
func SanitizeName(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.TrimSuffix(b.String(), "-")
	if len(out) > 40 {
		out = strings.TrimSuffix(out[:40], "-")
	}
	return out
}

// Address is an agent's mesh address: "name" for a local agent, or
// "name@host" for one on another host (§7). A subagent's is "name/sub" or
// "name/sub@host" (Subagent).
type Address struct {
	Name string
	Host string // "" means local
	Sub  string // "" means the agent itself
}

func (a Address) String() string {
	s := a.Name
	if a.Sub != "" {
		s += "/" + a.Sub
	}
	if a.Host != "" {
		s += "@" + a.Host
	}
	return s
}

// ParseAddress parses "name" or "name@host", or a subagent's "name/sub" or
// "name/sub@host", or one of its instances' "name/sub#2" (Subagent.Instances).
// The host "local" is the same as no host.
func ParseAddress(s string) (Address, error) {
	name, host, hasHost := strings.Cut(s, "@")
	name, sub, hasSub := strings.Cut(name, "/")
	if err := ValidName(name); err != nil {
		return Address{}, fmt.Errorf("address %q: %w", s, err)
	}
	if hasSub {
		of, _, ok := cutInstance(sub)
		if !ok {
			return Address{}, fmt.Errorf("address %q: a subagent's instances are numbered from #2 to #%d; the first is the subagent itself", s, MaxInstances)
		}
		if err := ValidName(of); err != nil {
			return Address{}, fmt.Errorf("address %q: subagent: %w", s, err)
		}
	}
	if hasHost {
		if host == LocalHost {
			host = ""
		} else if err := ValidName(host); err != nil {
			return Address{}, fmt.Errorf("address %q: host: %w", s, err)
		}
	}
	return Address{Name: name, Host: host, Sub: sub}, nil
}

// LocalHost is how the local host is shown (`agentyard list`'s host column).
// It can't be used as a host name in mesh.yaml.
const LocalHost = "local"
