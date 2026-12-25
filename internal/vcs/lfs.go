package vcs

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/guptap504/agentyard/internal/gitsafe"
)

// Git LFS gets what it hasn't got from a server that the project names: in
// its .lfsconfig, which the agent writes, or by the remote's URL. So it goes
// to the network in a pull only, and there only to where the pull goes
// (gitsafe.LFS); anything else that would need a file it hasn't got is
// refused, rather than leave a pointer in the file's place.

// lfsPointer is the most a pointer file takes.
const lfsPointer = 1024

var lfsOID = regexp.MustCompile(`(?m)^oid sha256:([0-9a-f]{64})$`)

// lfsMissing is a file in Git LFS whose contents aren't here ("": none), of
// those that differ in span (a..b, or a...b) as b has them, or of paths, as
// they're staged.
func (r *Repo) lfsMissing(ctx context.Context, span string, paths []string) (string, error) {
	yours := strings.Join(gitsafe.Trusted(ctx, `^filter\.lfs\.`), "\n")
	if yours == "" || strings.Contains(yours, "--skip") {
		return "", nil // you have no LFS here, or want its pointers
	}
	files := map[string][]string{} // paths by blob
	add := func(mode, blob, path string) {
		if strings.HasPrefix(mode, "100") {
			files[blob] = append(files[blob], path)
		}
	}
	source := ""
	if span == "" {
		if len(paths) == 0 {
			return "", nil
		}
		// Its paths are arguments: ls-files takes none on stdin.
		for len(paths) > 0 {
			some := paths[:min(len(paths), 200)]
			paths = paths[len(some):]
			out, err := r.gitOut(ctx, nil, nil, append([]string{"ls-files", "-s", "-z", "--"}, some...)...)
			if err != nil {
				return "", err
			}
			for l := range strings.SplitSeq(string(out), "\x00") {
				if at, path, ok := strings.Cut(l, "\t"); ok {
					if f := strings.Fields(at); len(f) == 3 {
						add(f[0], f[1], path)
					}
				}
			}
		}
	} else {
		_, source, _ = strings.Cut(span, "..")
		source = strings.TrimPrefix(source, ".")
		out, err := r.gitOut(ctx, nil, nil, "diff", "--raw", "-z", "--no-abbrev", "--no-renames", "--no-relative", "--no-ext-diff", "--diff-filter=AMT", span)
		if err != nil {
			return "", nil // no commits in common: git says so itself
		}
		f := strings.Split(string(out), "\x00")
		for i := 0; i+1 < len(f); i += 2 {
			if m := strings.Fields(f[i]); len(m) == 5 {
				add(m[1], m[3], f[i+1])
			}
		}
	}
	if len(files) == 0 {
		return "", nil
	}
	feed := func(lines []string, args ...string) ([]byte, error) {
		return gitsafe.Feed(ctx, r.dir, strings.NewReader(strings.Join(lines, "\n")+"\n"), nil, nil, args...)
	}
	var ids, small []string
	for id := range files {
		ids = append(ids, id)
	}
	out, err := feed(ids, "cat-file", "--batch-check=%(objectname) %(objectsize)")
	if err != nil {
		return "", friendly(err)
	}
	for l := range strings.Lines(string(out)) {
		if id, size, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
			if n, err := strconv.Atoi(size); err == nil && n < lfsPointer {
				small = append(small, id)
			}
		}
	}
	if len(small) == 0 {
		return "", nil
	}
	if out, err = feed(small, "cat-file", "--batch"); err != nil {
		return "", friendly(err)
	}
	store := r.lfsStore(ctx)
	var lost []string
	for len(out) > 0 {
		head, rest, _ := bytes.Cut(out, []byte("\n"))
		f := strings.Fields(string(head))
		if len(f) != 3 {
			break
		}
		n, err := strconv.Atoi(f[2])
		if err != nil || n+1 > len(rest) {
			break
		}
		blob := rest[:n]
		out = rest[n+1:]
		m := lfsOID.FindSubmatch(blob)
		if m == nil || !bytes.HasPrefix(blob, []byte("version ")) {
			continue
		}
		oid := string(m[1])
		if _, err := os.Stat(filepath.Join(store, oid[:2], oid[2:4], oid)); err != nil {
			lost = append(lost, files[f[0]]...)
		}
	}
	return r.firstInLFS(ctx, source, lost)
}

// lfsStore is where LFS keeps files here: beside the repo's objects, or where
// your lfs.storage says.
func (r *Repo) lfsStore(ctx context.Context) string {
	at := r.gitDir(ctx)
	if _, err := os.Stat(filepath.Join(at, "commondir")); err == nil { // a linked worktree
		at = filepath.Dir(filepath.Dir(at))
	}
	storage := "lfs"
	if kv := gitsafe.Trusted(ctx, `^lfs\.storage$`); len(kv) > 0 {
		_, storage, _ = strings.Cut(kv[len(kv)-1], "=")
	}
	if !filepath.IsAbs(storage) {
		storage = filepath.Join(at, storage)
	}
	return filepath.Join(storage, "objects")
}

// firstInLFS is the first of paths, from the repo's top, that the LFS filter
// applies to in source's .gitattributes or the folder's, "" for none: a
// pointer elsewhere is a file like any other.
func (r *Repo) firstInLFS(ctx context.Context, source string, paths []string) (string, error) {
	if len(paths) == 0 {
		return "", nil
	}
	dir := r.dir
	if source != "" {
		up, err := r.git(ctx, nil, "rev-parse", "--show-cdup")
		if err != nil {
			return "", err
		}
		dir = filepath.Join(dir, up)
	}
	check := func(args ...string) ([]byte, error) {
		return gitsafe.Feed(ctx, dir, strings.NewReader(strings.Join(paths, "\x00")+"\x00"), nil, nil, append(append([]string{"check-attr"}, args...), "-z", "--stdin", "filter")...)
	}
	from := [][]string{nil}
	if source != "" { // git before 2.40 has no --source
		from = append(from, []string{"--source=" + source})
	}
	for _, args := range from {
		out, err := check(args...)
		if err != nil && args == nil {
			return "", friendly(err)
		}
		f := strings.Split(string(out), "\x00")
		for i := 0; i+2 < len(f); i += 3 {
			if f[i+2] == "lfs" {
				return f[i], nil
			}
		}
	}
	return "", nil
}

// lfsServer is where a pull of branch gets files in Git LFS: beside the repo
// it pulls from, or where rev's .lfsconfig says when that's on the same host.
// It says whether that's a folder here. Another host is an error: neither your login nor anything else goes there
// because a file of the project says so.
func (r *Repo) lfsServer(ctx context.Context, branch, rev string) (server string, local bool, err error) {
	remote, _ := r.git(ctx, nil, "config", "--get", "branch."+branch+".remote")
	if remote == "" {
		remote = "origin"
	}
	from, err := r.git(ctx, nil, "remote", "get-url", "--", remote)
	if err != nil { // a URL, with no name
		from = remote
	}
	from, _, _ = strings.Cut(from, "\n")
	for _, k := range []string{"lfs.url", "remote." + remote + ".lfsurl"} {
		set, _ := r.git(ctx, nil, "config", "--blob", rev+":.lfsconfig", "--get", k)
		if set == "" {
			continue
		}
		scheme, host := connectsTo(set)
		if s, h := connectsTo(from); h == "" || h != host || scheme != s && scheme != "https" {
			return "", false, fmt.Errorf("which the project's .lfsconfig has at %q, not where it's pulled from, so agentyard doesn't get it", set)
		}
		return set, false, nil
	}
	scheme, _ := connectsTo(from)
	if scheme == "http" || scheme == "https" {
		from = strings.TrimSuffix(strings.TrimRight(from, "/"), ".git") + ".git/info/lfs"
	}
	return from, scheme == "file", nil
}

// connectsTo is a git address's protocol and host (with its port), "" for a
// folder here.
func connectsTo(addr string) (scheme, host string) {
	if u, err := url.Parse(addr); err == nil && strings.Contains(addr, "://") {
		if u.Scheme == "file" {
			return "file", ""
		}
		return strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	}
	at, _, ok := strings.Cut(addr, ":") // git@host:path
	if !ok || strings.ContainsAny(at, `/\`) || len(at) == 1 {
		return "file", ""
	}
	return "ssh", strings.ToLower(at[strings.LastIndexByte(at, '@')+1:])
}
