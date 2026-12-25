package cli

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/projectfs"
)

// sshConfigMax is far more than any ssh config takes.
const sshConfigMax = 1 << 20

// sshNames are the servers named in ~/.ssh/config (dir is ~/.ssh) and the
// files it includes, in order: the names alone, as nothing else in there is
// anybody's to see. Patterns are left out, and so are git's servers, which
// run no agents. No config, or one that can't be read, has no names.
func sshNames(dir string) []string {
	r := sshReader{dir: dir, read: map[string]bool{}, git: map[string]bool{}}
	r.file(filepath.Join(dir, "config"))
	return slices.DeleteFunc(r.names, func(n string) bool { return r.git[n] || forge(n) })
}

type sshReader struct {
	dir   string
	read  map[string]bool // the files, each once: they may include one another
	names []string
	git   map[string]bool
}

func (r *sshReader) file(p string) {
	if r.read[p] {
		return
	}
	r.read[p] = true
	b, err := projectfs.ReadSmallAt(p, sshConfigMax)
	if err != nil {
		return
	}
	var cur []string // the names that the lines are about
	always := true   // they're about every server: only there is what's included looked at for each
	for line := range strings.Lines(strings.TrimPrefix(string(b), "\ufeff")) {
		key, vals := sshWords(line)
		switch key {
		case "host":
			cur, always = nil, slices.Contains(vals, "*") && !slices.ContainsFunc(vals, func(v string) bool { return strings.HasPrefix(v, "!") })
			for _, v := range vals {
				if v == "" || strings.ContainsAny(v, "*?!") || strings.HasPrefix(v, "-") {
					continue
				}
				cur = append(cur, v)
				if !slices.Contains(r.names, v) {
					r.names = append(r.names, v)
				}
			}
		case "match":
			cur, always = nil, len(vals) == 1 && strings.EqualFold(vals[0], "all")
		case "include":
			if !always {
				continue
			}
			for _, v := range vals {
				if rest, ok := strings.CutPrefix(filepath.ToSlash(v), "~/"); ok {
					v = filepath.Join(filepath.Dir(r.dir), rest)
				} else if !filepath.IsAbs(v) {
					v = filepath.Join(r.dir, v)
				}
				files, _ := filepath.Glob(v) // sorted
				for _, f := range files {
					r.file(f)
				}
			}
		case "user", "hostname":
			if len(vals) > 0 && (key == "user" && vals[0] == "git" || key == "hostname" && forge(vals[0])) {
				for _, n := range cur {
					r.git[n] = true
				}
			}
		}
	}
}

// forge says that a server is a git forge's.
func forge(host string) bool {
	host = strings.ToLower(host)
	return slices.ContainsFunc([]string{"github.com", "gitlab.com", "bitbucket.org", "codeberg.org", "ssh.dev.azure.com", "vs-ssh.visualstudio.com", "git.sr.ht"}, func(f string) bool {
		return host == f || strings.HasSuffix(host, "."+f)
	})
}

// sshWords is a line of an ssh config: its keyword in lower case ("" for a
// blank line or a comment), and its values: "key a b", "key=a", "key "a b"".
func sshWords(line string) (key string, vals []string) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' {
		return "", nil
	}
	i := strings.IndexAny(line, " \t=")
	if i < 0 {
		return strings.ToLower(line), nil
	}
	key, line = strings.ToLower(line[:i]), strings.TrimLeft(line[i:], " \t")
	line = strings.TrimLeft(strings.TrimPrefix(line, "="), " \t")
	for line != "" && line[0] != '#' {
		var v string
		if line[0] == '"' {
			v, line, _ = strings.Cut(line[1:], `"`)
		} else if i := strings.IndexAny(line, " \t"); i >= 0 {
			v, line = line[:i], line[i:]
		} else {
			v, line = line, ""
		}
		vals = append(vals, v)
		line = strings.TrimLeft(line, " \t")
	}
	return key, vals
}
