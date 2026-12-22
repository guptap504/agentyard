package setup

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// AppArmorDir is where a host keeps its AppArmor profiles. Every user
// can read it.
const AppArmorDir = "/etc/apparmor.d"

func (o Options) appArmorDir() string {
	if o.AppArmorDir != "" {
		return o.AppArmorDir
	}
	return AppArmorDir
}

// ourProfile is agentyard's runsc profile in dir.
func ourProfile(dir string) string { return filepath.Join(dir, filepath.Base(AppArmorProfilePath)) }

// ourProfileAttaches reports whether agentyard's profile is in dir and
// attaches to runsc (by its real path): only then has the admin step
// covered this home's runsc. It attaches to runsc under the user's home
// (@{HOME}/**/runtime/gvisor/*/runsc), so a home elsewhere (/tmp/x, an
// AGENTYARD_HOME on another disk) isn't covered by it.
func ourProfileAttaches(dir, runsc string) bool {
	if runsc == "" {
		return false
	}
	if real, err := filepath.EvalSymlinks(runsc); err == nil {
		runsc = real
	}
	runsc = filepath.ToSlash(runsc) // AppArmor's form
	vars := appArmorVars(filepath.Join(dir, "tunables"))
	for _, p := range profileHeads(ourProfile(dir)) {
		if p.attach != "" && attachMatches(p.attach, vars, runsc) {
			return true
		}
	}
	return false
}

// profileAttach is the path agentyard's profile attaches to.
const profileAttach = "@{HOME}/**/runtime/gvisor/*/runsc"

// profileCovers reports whether agentyard's profile, once in dir, would
// attach to runsc (by its real path; where it doesn't exist yet, by its
// nearest folder that does). It covers a runsc under a home folder
// (@{HOME}) only, so no admin step lets a home elsewhere (/tmp/x, an
// AGENTYARD_HOME on another disk) run gVisor.
func profileCovers(dir, runsc string) bool {
	if runsc == "" {
		return false
	}
	return attachMatches(profileAttach, appArmorVars(filepath.Join(dir, "tunables")), filepath.ToSlash(realPath(runsc)))
}

// realPath is p with its links resolved, as far as it exists.
func realPath(p string) string {
	rest := ""
	for d := filepath.Clean(p); ; d = filepath.Dir(d) {
		if real, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Join(real, rest)
		}
		if filepath.Dir(d) == d {
			return p
		}
		rest = filepath.Join(filepath.Base(d), rest)
	}
}

// otherRunscProfiles lists the profile files in dir, agentyard's own left
// out, that attach to runsc: their attachment matches its path, or they
// are an older agentyard's (smolmesh's) profile for a runsc. AppArmor
// applies neither of two profiles with the same attachment, so with one
// of these beside agentyard's, runsc stays as restricted as any program.
// A profile disabled with a link in dir/disable doesn't count.
func otherRunscProfiles(dir, runsc string) []string {
	if real, err := filepath.EvalSymlinks(runsc); err == nil {
		runsc = real // AppArmor attaches by the file's real path
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	vars := appArmorVars(filepath.Join(dir, "tunables"))
	ours := filepath.Base(ourProfile(dir))
	var out []string
	for _, e := range ents {
		name := e.Name()
		if !e.Type().IsRegular() || name == ours || strings.HasPrefix(name, ".") || strings.HasSuffix(name, "~") || strings.Contains(name, ".dpkg-") {
			continue
		}
		if fileExists(filepath.Join(dir, "disable", name)) {
			continue
		}
		file := filepath.Join(dir, name)
		for _, p := range profileHeads(file) {
			if p.attach == "" {
				continue
			}
			old := strings.HasSuffix(p.attach, "/runsc") && (oldName(name) || oldName(p.name))
			if old || attachMatches(p.attach, vars, runsc) {
				out = append(out, file)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// oldName is a profile, or its file, named for agentyard or its old
// name.
func oldName(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "agentyard") || strings.Contains(s, "smolmesh")
}

// profileHead is a profile's name ("" when it's named by its
// attachment) and the path glob it attaches to ("": none).
type profileHead struct{ name, attach string }

var (
	profileRe = regexp.MustCompile(`^profile\s+(\S+)(?:\s+([/@]\S*))?(?:\s+flags\s*=\s*\([^)]*\))?\s*\{`)
	bareRe    = regexp.MustCompile(`^([/@]\S*)(?:\s+flags\s*=\s*\([^)]*\))?\s*\{`)
)

// profileHeads reads the profile lines of a file: each profile's name
// and the path glob it attaches to ("" when it attaches to none).
func profileHeads(file string) []profileHead {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []profileHead
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if m := profileRe.FindStringSubmatch(line); m != nil {
			h := profileHead{name: m[1], attach: m[2]}
			if h.attach == "" && strings.HasPrefix(h.name, "/") {
				h.name, h.attach = "", h.name // profile /path { … }
			}
			out = append(out, h)
		} else if m := bareRe.FindStringSubmatch(line); m != nil {
			out = append(out, profileHead{attach: m[1]})
		}
	}
	return out
}

var varDefRe = regexp.MustCompile(`^@\{(\w+)\}\s*(\+?=)\s*(.*)$`)

// appArmorVars reads the variables the tunables define (@{HOME}=…,
// @{HOMEDIRS}+=…). Without them, HOME and HOMEDIRS are Ubuntu's.
func appArmorVars(dir string) map[string][]string {
	vars := map[string][]string{"HOMEDIRS": {"/home/"}, "HOME": {"@{HOMEDIRS}/*/", "/root/"}}
	read := map[string]bool{}
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		for _, line := range strings.Split(string(b), "\n") {
			m := varDefRe.FindStringSubmatch(strings.TrimSpace(line))
			if m == nil {
				continue
			}
			vals := strings.Fields(strings.SplitN(m[3], "#", 2)[0])
			if m[2] == "=" && !read[m[1]] {
				vars[m[1]] = nil // the tunables' own value replaces the default
			}
			read[m[1]] = true
			vars[m[1]] = append(vars[m[1]], vals...)
		}
		return nil
	})
	return vars
}

var varRefRe = regexp.MustCompile(`@\{(\w+)\}`)

// attachMatches reports whether glob, an AppArmor attachment, matches
// path. Its variables are expanded from vars; one that isn't known
// matches nothing.
func attachMatches(glob string, vars map[string][]string, path string) bool {
	for _, g := range expandVars(glob, vars, 0) {
		g = regexp.MustCompile(`/{2,}`).ReplaceAllString(g, "/")
		if re, err := regexp.Compile("^" + globRegexp(g) + "$"); err == nil && re.MatchString(path) {
			return true
		}
	}
	return false
}

func expandVars(s string, vars map[string][]string, depth int) []string {
	loc := varRefRe.FindStringSubmatchIndex(s)
	if loc == nil {
		return []string{s}
	}
	vals, ok := vars[s[loc[2]:loc[3]]]
	if !ok || depth > 8 {
		return nil
	}
	var out []string
	for _, v := range vals {
		out = append(out, expandVars(s[:loc[0]]+v+s[loc[1]:], vars, depth+1)...)
	}
	return out
}

// globRegexp is an AppArmor glob as a regexp: ** crosses folders, * and ?
// don't, {a,b} is either, [...] a class.
func globRegexp(g string) string {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(g); i++ {
		switch c := g[i]; c {
		case '*':
			if i+1 < len(g) && g[i+1] == '*' {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '{':
			depth++
			b.WriteString("(?:")
		case '}':
			if depth == 0 {
				b.WriteString(`\}`)
				continue
			}
			depth--
			b.WriteString(")")
		case ',':
			if depth == 0 {
				b.WriteString(",")
				continue
			}
			b.WriteString("|")
		case '[':
			j := strings.IndexByte(g[i:], ']')
			if j < 0 {
				b.WriteString(`\[`)
				continue
			}
			b.WriteString(g[i : i+j+1])
			i += j
		case '\\':
			if i+1 < len(g) {
				i++
				b.WriteString(regexp.QuoteMeta(g[i : i+1]))
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}
