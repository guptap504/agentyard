package core

// Where a path is that was printed: on this computer, in an agent's project,
// or in a sandbox or on another machine, whose paths mean nothing here.

import (
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
)

// place is where an agent's paths are.
type place struct {
	agent   string // whose project it is: a subagent's is its main agent's
	host    string // the machine, "" for this computer
	box     string // what it's in there: "its VM"; "" for none
	project string // its folder, in full for one on this computer; "" for none
	home    string // this computer's home folder; "" for another's
	goos    string // this computer's
	shared  [][2]string
}

// in is the place for people.
func (p place) in() string {
	switch {
	case p.box != "" && p.host != "":
		return "in " + p.agent + "'s " + p.box + " on " + p.host
	case p.box != "":
		return "in " + p.agent + "'s " + p.box
	case p.host != "":
		return "on " + p.host
	}
	return "on this computer"
}

// spot is one place where what was printed may be.
type spot struct {
	project bool   // it's in the agent's project:
	rel     string // here in it, with forward slashes; "" for the folder itself
	path    string // here on this computer; "" when it isn't on it
	within  string // the folder that a link in path mustn't lead out of; "" for none
}

// lineSuffix is a place in a file, as compilers and GitHub write it.
var lineSuffix = regexp.MustCompile(`^(.*?)(?::(\d+)(?::\d+)?:?|#L(\d+)(?:C\d+)?(?:-L?\d+(?:C\d+)?)?)$`)

// cutLine is a printed path without the line it ends in, and that line, 0 for
// none.
func cutLine(p string) (string, int) {
	m := lineSuffix.FindStringSubmatch(p)
	if m == nil || m[1] == "" {
		return p, 0
	}
	line, _ := strconv.Atoi(m[2] + m[3])
	return m[1], line
}

// homes are the usual places of a home folder.
var homes = regexp.MustCompile(`^(?:/home/[^/]+|/Users/[^/]+|/root|[A-Za-z]:/Users/[^/]+)/`)

func slash(p string) string { return strings.ReplaceAll(p, `\`, "/") }

func isAbs(p string) bool {
	return strings.HasPrefix(p, "/") || p == "~" || strings.HasPrefix(p, "~/") || len(p) > 2 && p[1] == ':' && p[2] == '/'
}

// projectFile is a printed path as one relative to the project's folder, ""
// for the folder itself; in is false when it's outside it. dir is the
// program's folder ("" unknown: the project's), project the folder on its
// machine (~ for the home folder, whose path is home, "" when unknown); in a
// sandbox it's /workspace.
func projectFile(p, dir, project, home string) (rel string, in bool) {
	windows := strings.Contains(project, `\`) || len(project) > 1 && project[1] == ':'
	if windows || strings.Contains(home, `\`) {
		p, dir, project, home = slash(p), slash(dir), slash(project), slash(home)
		windows = true
	}
	if !isAbs(p) {
		if dir == "" || !isAbs(dir) {
			dir = "/workspace"
		}
		p = dir + "/" + p
	}
	p, project = pathpkg.Clean(p), pathpkg.Clean(project)
	roots := []string{"/workspace", project}
	if rest, ok := strings.CutPrefix(project, "~/"); ok {
		if home != "" {
			roots = append(roots, pathpkg.Join(home, rest))
		} else { // another machine: the home folder is one of the usual ones
			if h := homes.FindString(p); h != "" && strings.HasPrefix(p[len(h):]+"/", rest+"/") {
				roots = append(roots, h+rest)
			}
		}
	}
	for _, r := range roots {
		r = strings.TrimSuffix(r, "/")
		if len(p) < len(r) || p[:len(r)] != r && !(windows && strings.EqualFold(p[:len(r)], r)) {
			continue
		}
		if p == r || len(p) == len(r) {
			return "", true
		}
		if rest, ok := strings.CutPrefix(p[len(r):], "/"); ok {
			return rest, true
		}
	}
	return "", false
}

// msys is a drive as Git Bash writes it.
var msys = regexp.MustCompile(`^/([A-Za-z])(/|$)`)

// spots are where a printed path may be, the likeliest first. It looks at
// nothing: a path of a network share is one that mustn't even be looked at.
func (p place) spots(text, dir string) []spot {
	names := []string{text}
	if page, _, ok := strings.Cut(text, "#"); ok && page != "" { // a link to a part of a page
		names = append(names, page)
	}
	for _, n := range names {
		if u, err := url.PathUnescape(n); err == nil && u != n && !strings.ContainsRune(u, 0) {
			names = append(names, u) // a link in Markdown
		}
	}
	if rest, ok := strings.CutPrefix(text, "a/"); ok { // git's two sides of a diff
		names = append(names, rest)
	} else if rest, ok := strings.CutPrefix(text, "b/"); ok {
		names = append(names, rest)
	}
	var out []spot
	for _, name := range names {
		for i, d := range []string{dir, ""} { // as of its own folder, then the project's
			if i == 1 && (dir == "" || isAbs(slash(name))) {
				break
			}
			out = append(out, p.at(name, d)...)
		}
	}
	return out
}

func (p place) at(name, dir string) []spot {
	if p.box != "" && p.host == "" {
		// Its ~ isn't this computer's, and a project's own path isn't there:
		// it can only mean the folder here.
		if s := slash(name); s == "~" || strings.HasPrefix(s, "~/") {
			return nil
		}
		for _, m := range p.shared {
			at := name
			if !isAbs(at) {
				at = cmpOr(dir, "/workspace") + "/" + at
			}
			if at, root := pathpkg.Clean(at), pathpkg.Clean(m[0]); at == root || strings.HasPrefix(at, root+"/") {
				return []spot{{path: filepath.Join(m[1], filepath.FromSlash(at[len(root):])), within: m[1]}}
			}
		}
	}
	if p.box != "" && p.host != "" { // the project's path there is a guess: a sandbox has the same
		if at := name; isAbs(at) && pathpkg.Clean(at) != "/workspace" && !strings.HasPrefix(pathpkg.Clean(at), "/workspace/") {
			return nil
		}
	}
	var out []spot
	if p.project != "" {
		if rel, in := projectFile(name, dir, p.project, p.home); in {
			s := spot{project: true, rel: rel}
			if p.host == "" {
				s.path = p.project
				if rel != "" {
					s.path = join(p.goos, p.project, rel)
				}
			}
			out = append(out, s)
		}
	}
	if p.box != "" || p.host != "" {
		return out
	}
	// The same paths as this computer's.
	full := name
	windows := p.goos == "windows"
	if windows {
		if m := msys.FindStringSubmatch(full); m != nil {
			full = m[1] + ":/" + full[len(m[0]):]
		}
		full, dir = slash(full), slash(dir)
	}
	switch {
	case full == "~":
		full = p.home
	case strings.HasPrefix(full, "~/"):
		if p.home == "" {
			return out
		}
		full = join(p.goos, p.home, full[2:])
	case !isAbs(full):
		if dir == "" || !isAbs(dir) || strings.HasPrefix(dir, "~") {
			return out // it's of the project's folder, or nobody knows of which
		}
		full = dir + "/" + full
	}
	if full == "" || windows && strings.HasPrefix(full, "/") && !strings.HasPrefix(full, "//") {
		return out // no drive
	}
	s := spot{path: clean(p.goos, full)}
	if len(out) > 0 && strings.HasPrefix(full, "/workspace/") && !strings.HasPrefix(p.project, "/workspace/") {
		return append([]spot{s}, out...) // this computer may have a /workspace
	}
	return append(out, s)
}

func cmpOr(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

// join and clean are filepath's for goos: tests have another than their own.
func join(goos, dir, rel string) string {
	return clean(goos, slashOn(goos, dir)+"/"+slashOn(goos, rel))
}

func slashOn(goos, p string) string {
	if goos == "windows" {
		return slash(p)
	}
	return p
}

func clean(goos, p string) string {
	if goos != "windows" {
		return pathpkg.Clean(p)
	}
	share := strings.HasPrefix(p, "//")
	if p = pathpkg.Clean(p); share {
		p = "/" + p
	}
	return strings.ReplaceAll(p, "/", `\`)
}

// share is the computer that a Windows path of a network share names, "" for
// any other path: looking at a file there signs in to it, with the user's
// password's hash. WSL's own files have such a path too, and are here.
func share(goos, path string) string {
	rest, ok := strings.CutPrefix(slash(path), "//")
	if goos != "windows" || !ok {
		return ""
	}
	server, _, _ := strings.Cut(rest, "/")
	switch strings.ToLower(server) {
	case "wsl$", "wsl.localhost":
		return ""
	case "":
		return "another computer"
	}
	return server
}

// fileURL is the path that a file:// link names, a line of its #L12 put as
// path:12, and the computer it says it's on.
func fileURL(goos, raw string) (path, host string) {
	u, err := url.Parse(raw)
	if err != nil { // a % that stands for itself
		path = raw[len("file:"):]
		if rest, ok := strings.CutPrefix(path, "//"); ok {
			if host, path, ok = strings.Cut(rest, "/"); ok {
				path = "/" + path
			}
		}
	} else {
		path, host = u.Path, u.Hostname()
		if u.Opaque != "" {
			path, _ = url.PathUnescape(u.Opaque)
		}
		if strings.HasPrefix(u.Fragment, "L") {
			if p, line := cutLine("x#" + u.Fragment); p == "x" && line > 0 {
				path += ":" + strconv.Itoa(line)
			}
		}
	}
	if goos == "windows" && len(path) > 2 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	return path, host
}

// hostname is this computer's name. Tests have their own.
var hostname = os.Hostname

// ours says that a file:// link's host is this computer: programs put its name
// there, which may have another end by the network it's in.
func ours(host string) bool {
	if host == "" || strings.EqualFold(host, "localhost") || host == "127.0.0.1" {
		return true
	}
	name, err := hostname()
	first := func(s string) string { s, _, _ = strings.Cut(s, "."); return s }
	return err == nil && name != "" && strings.EqualFold(first(name), first(host))
}

// boxes are the kinds of isolation, for people.
var boxes = map[string]string{config.IsolationVM: "VM", config.IsolationGVisor: "sandbox", config.IsolationContainer: "container", config.IsolationNone: ""}

// TheUser is who a task is from that the user sent.
const TheUser = "the user"

// place is where agent's paths are; ok is false for one that isn't there any
// more. It asks the daemon where the agent runs now, not where it's set to.
func (c *Core) place(agent string) (p place, ok bool, err error) {
	home, _ := os.UserHomeDir()
	if agent == "" || agent == TheUser {
		return place{home: home, goos: runtime.GOOS}, true, nil
	}
	main := config.MainOf(agent)
	snap := c.Now()
	x := snap.Agent(agent)
	if x == nil {
		x = snap.Agent(main)
	}
	if x == nil {
		return place{}, false, nil
	}
	p = place{agent: main, goos: runtime.GOOS}
	if x.Host != nil {
		p.host = *x.Host
	}
	if x.Kind == "project" && x.Path != nil {
		p.project = *x.Path
	}
	st, err := c.b.TabState(c.ctx, main)
	if err != nil {
		return p, true, err
	}
	box, known := boxes[st.Isolation]
	if p.box = box; !known {
		p.box = "sandbox"
	}
	if p.host != "" {
		return p, true, nil
	}
	p.home = home
	if p.project != "" {
		p.project = expandHome(p.project)
	}
	// What it's set to share is what it has, unless that changed since it
	// started.
	if p.box != "" && (x.Stale == nil || !*x.Stale) {
		if s, err := c.b.Settings(main); err == nil {
			for _, m := range s.Mounts {
				p.shared = append(p.shared, [2]string{m.At, expandHome(m.Path)})
			}
			for _, r := range s.Reads {
				if y := snap.Agent(r); y != nil && y.Host == nil && y.Path != nil {
					p.shared = append(p.shared, [2]string{"/peers/" + r, expandHome(*y.Path)})
				}
			}
		}
	}
	return p, true, nil
}
