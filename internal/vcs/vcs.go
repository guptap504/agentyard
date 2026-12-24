// Package vcs is the app's git pane: a project folder's changes, diffs,
// staging, commits, branches and sync, run with the host's git on the
// machine the folder is on (the daemon there; the agent needn't run, and
// git in its sandbox is never used).
//
// An agent writes its project's .git, so every git here runs through
// gitsafe: nothing the repo's own config names runs (hooks, fsmonitor,
// filters, credential helpers, ssh commands). What you set yourself, in
// git's system and global config, is put back where an operation needs
// it (gitsafe.Trusted): your name, email and signing for a commit; your
// credential helper and ssh command for fetch, pull and push; your filter
// drivers (Git LFS) for anything that reads or writes files. A repo whose
// own config sets how fetch, pull and push connect (http.*, url.*,
// credential.*, …) isn't synced from here, since your login would go
// where it says; and a file a filter the repo itself defines applies to
// isn't staged or restored here (it would be stored or written raw).
//
// Paths are relative to the project's folder, with forward slashes. The
// folder can be anywhere in its repo: only what's in it is listed.
//
// When writes may happen (the agent idle) is the daemon's to say; git's
// own lock (index.lock) keeps two gits from writing at once, and its
// refusal comes back as ErrLocked.
package vcs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/gitenv"
	"github.com/guptap504/agentyard/internal/gitsafe"
	"github.com/guptap504/agentyard/internal/proc"
	"github.com/guptap504/agentyard/internal/projectfs"
)

// MaxFiles is how many changed files a status lists.
const MaxFiles = 5000

// MaxDiff is the most of a file a diff shows, each side.
const MaxDiff = 4 << 20

// ErrLocked means another git is writing the repo (its index.lock).
var ErrLocked = errors.New("another git is using the repo")

// File is one changed file. Index and Work are git's status letters for
// the staged and the unstaged change: M modified, A added, D deleted, R
// renamed, C copied, T type changed, U unmerged, ? untracked, " " none.
type File struct {
	Path     string `json:"path"`
	Orig     string `json:"orig,omitempty"` // a staged rename's old path
	Index    string `json:"index"`
	Work     string `json:"work"`
	Conflict bool   `json:"conflict,omitempty"`
}

// Status is the folder's repo as the pane shows it.
type Status struct {
	Repo     bool   `json:"repo"`             // the folder is in a git work tree
	Branch   string `json:"branch,omitempty"` // "" when HEAD is detached
	Head     string `json:"head,omitempty"`   // HEAD's short id; "" with no commits yet
	Upstream string `json:"upstream,omitempty"`
	Ahead    int    `json:"ahead,omitempty"`
	Behind   int    `json:"behind,omitempty"`
	// Remote is where a push goes, and PushURL its address as git
	// resolves it (the repo's url.insteadOf included).
	Remote  string `json:"remote,omitempty"`
	PushURL string `json:"push_url,omitempty"`
	// PushTo is the branch there that a push writes: remote/branch.
	PushTo string `json:"push_to,omitempty"`
	// Op is a git operation left in progress: merge, rebase, cherry-pick,
	// revert or bisect.
	Op        string   `json:"op,omitempty"`
	Locked    bool     `json:"locked,omitempty"` // its index.lock is there
	Files     []File   `json:"files,omitempty"`
	Truncated bool     `json:"truncated,omitempty"` // more than MaxFiles changed
	Branches  []string `json:"branches,omitempty"`  // local branches
}

// Diff is one file's change: Original (HEAD's, or the index's for an
// unstaged change) and Modified (the index's for a staged one, or the
// file's). A side that doesn't exist is "".
type Diff struct {
	Path     string `json:"path"`
	Original string `json:"original"`
	Modified string `json:"modified"`
	Binary   bool   `json:"binary,omitempty"`
	Note     string `json:"note,omitempty"` // why it isn't shown (too large)
}

// Repo is a project folder's repo.
type Repo struct {
	dir string
	fs  *projectfs.FS
}

// One pane write at a time per folder (two clicks, two windows).
var (
	locksMu sync.Mutex
	locks   = map[string]*sync.Mutex{}
)

func folderLock(dir string) *sync.Mutex {
	locksMu.Lock()
	defer locksMu.Unlock()
	if locks[dir] == nil {
		locks[dir] = &sync.Mutex{}
	}
	return locks[dir]
}

// Open is the repo of a project's folder (which needn't be one).
func Open(folder string) (*Repo, error) {
	fs, err := projectfs.Open(folder)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		return nil, err
	}
	return &Repo{dir: abs, fs: fs}, nil
}

// trustedFilters are your own filter drivers (Git LFS), put back for
// every call that reads or writes files.
func trustedFilters(ctx context.Context) []string {
	return gitsafe.Trusted(ctx, `^filter\.`)
}

func (r *Repo) git(ctx context.Context, extra []string, args ...string) (string, error) {
	out, err := r.gitOut(ctx, extra, nil, args...)
	return strings.TrimSpace(string(out)), err
}

// gitOut runs git in the folder, pathspecs literal (a path with * in it
// is that file).
func (r *Repo) gitOut(ctx context.Context, extra, env []string, args ...string) ([]byte, error) {
	env = append([]string{"GIT_LITERAL_PATHSPECS=1"}, env...)
	out, err := gitsafe.Output(ctx, r.dir, env, extra, args...)
	return out, friendly(err)
}

// friendly turns git's refusal for a lock into ErrLocked, and keeps
// what git said otherwise.
func friendly(err error) error {
	var ge *gitsafe.Error
	if !errors.As(err, &ge) {
		return err
	}
	msg := ge.Stderr
	if strings.Contains(msg, ".lock': File exists") || strings.Contains(msg, ".lock\": File exists") {
		return fmt.Errorf("%w: %s", ErrLocked, firstLine(msg))
	}
	return errors.New(strings.TrimPrefix(msg, "fatal: "))
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimPrefix(l, "fatal: ")
}

// prefix is the folder's path in its repo ("sub/" or ""), or ok false
// if the folder isn't in a work tree.
func (r *Repo) prefix(ctx context.Context) (string, bool) {
	out, err := r.git(ctx, nil, "rev-parse", "--is-inside-work-tree", "--show-prefix")
	if err != nil {
		return "", false
	}
	lines := strings.Split(out, "\n")
	if len(lines) == 0 || lines[0] != "true" {
		return "", false
	}
	if len(lines) > 1 {
		return lines[1], true
	}
	return "", true
}

func (r *Repo) gitDir(ctx context.Context) string {
	d, _ := r.git(ctx, nil, "rev-parse", "--absolute-git-dir")
	return d
}

// Status reads the repo, taking no lock (it never writes the index, so
// it never gets in the agent's git's way).
func (r *Repo) Status(ctx context.Context) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pre, ok := r.prefix(ctx)
	if !ok {
		return Status{}, nil
	}
	st := Status{Repo: true}
	out, err := r.gitOut(ctx, trustedFilters(ctx), []string{"GIT_OPTIONAL_LOCKS=0"},
		"--no-optional-locks", "status", "--porcelain=v2", "-z", "--branch", "--untracked-files=all", "--ignore-submodules=dirty", "--", ".")
	if err != nil {
		return Status{}, err
	}
	st.Files, st.Truncated = parseStatus(out, pre, &st)
	gd := r.gitDir(ctx)
	if gd != "" {
		for _, op := range []struct{ file, name string }{
			{"rebase-merge", "rebase"}, {"rebase-apply", "rebase"}, {"MERGE_HEAD", "merge"},
			{"CHERRY_PICK_HEAD", "cherry-pick"}, {"REVERT_HEAD", "revert"}, {"BISECT_LOG", "bisect"},
		} {
			if _, err := os.Stat(filepath.Join(gd, op.file)); err == nil {
				st.Op = op.name
				break
			}
		}
		if _, err := os.Stat(filepath.Join(gd, "index.lock")); err == nil {
			st.Locked = true
		}
	}
	if b, err := r.git(ctx, nil, "for-each-ref", "--count=200", "--format=%(refname:short)", "refs/heads"); err == nil && b != "" {
		st.Branches = strings.Split(b, "\n")
	}
	st.Remote = r.pushRemote(ctx, st.Branch)
	if st.Remote != "" {
		st.PushURL, _ = r.git(ctx, nil, "remote", "get-url", "--push", "--all", st.Remote)
		st.PushURL = strings.ReplaceAll(st.PushURL, "\n", " and ") // a push goes to each
		if st.Branch != "" {
			st.PushTo = st.Remote + "/" + r.pushBranch(ctx, st)
		}
	}
	return st, nil
}

// parseStatus reads git status --porcelain=v2 -z --branch: the branch
// lines into st, and the files in the folder (pre stripped).
func parseStatus(out []byte, pre string, st *Status) ([]File, bool) {
	recs := strings.Split(string(out), "\x00")
	var files []File
	truncated := false
	rel := func(p string) (string, bool) {
		if !strings.HasPrefix(p, pre) {
			return "", false
		}
		return strings.TrimPrefix(p, pre), true
	}
	add := func(f File) {
		if len(files) >= MaxFiles {
			truncated = true
			return
		}
		files = append(files, f)
	}
	for i := 0; i < len(recs); i++ {
		rec := recs[i]
		if rec == "" {
			continue
		}
		switch rec[0] {
		case '#':
			f := strings.Fields(rec)
			if len(f) < 3 {
				continue
			}
			switch f[1] {
			case "branch.oid":
				if f[2] != "(initial)" {
					st.Head = f[2][:min(len(f[2]), 7)]
				}
			case "branch.head":
				if f[2] != "(detached)" {
					st.Branch = f[2]
				}
			case "branch.upstream":
				st.Upstream = f[2]
			case "branch.ab":
				if len(f) >= 4 {
					st.Ahead, _ = strconv.Atoi(strings.TrimPrefix(f[2], "+"))
					st.Behind, _ = strconv.Atoi(strings.TrimPrefix(f[3], "-"))
				}
			}
		case '1', '2', 'u':
			// 1 XY sub mH mI mW hH hI path
			// 2 XY sub mH mI mW hH hI Xscore path NUL orig
			// u XY sub m1 m2 m3 mW h1 h2 h3 path
			n := map[byte]int{'1': 8, '2': 9, 'u': 10}[rec[0]]
			f := strings.SplitN(rec, " ", n+1)
			if len(f) < n+1 {
				continue
			}
			xy := f[1]
			p := f[n]
			file := File{Index: dot(xy[0]), Work: dot(xy[1]), Conflict: rec[0] == 'u'}
			if rec[0] == '2' && i+1 < len(recs) {
				i++
				if o, ok := rel(recs[i]); ok {
					file.Orig = o
				}
			}
			if rp, ok := rel(p); ok {
				file.Path = rp
				add(file)
			}
		case '?':
			if rp, ok := rel(rec[2:]); ok {
				add(File{Path: rp, Index: " ", Work: "?"})
			}
		}
	}
	return files, truncated
}

func dot(c byte) string {
	if c == '.' {
		return " "
	}
	return string(c)
}

// pushRemote is the remote a push from branch goes to: its pushRemote,
// remote.pushDefault, its remote, origin, or the only remote.
func (r *Repo) pushRemote(ctx context.Context, branch string) string {
	get := func(k string) string { v, _ := r.git(ctx, nil, "config", "--get", k); return v }
	if branch != "" {
		if v := get("branch." + branch + ".pushRemote"); v != "" {
			return v
		}
	}
	if v := get("remote.pushDefault"); v != "" {
		return v
	}
	if branch != "" {
		if v := get("branch." + branch + ".remote"); v != "" && v != "." {
			return v
		}
	}
	out, _ := r.git(ctx, nil, "remote")
	rs := strings.Fields(out)
	if slices.Contains(rs, "origin") {
		return "origin"
	}
	if len(rs) == 1 {
		return rs[0]
	}
	return ""
}

// clean checks a path from the app: relative to the folder, inside it,
// forward slashes.
func clean(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, 0) || strings.Contains(p, `\`) || path.IsAbs(p) || filepath.IsAbs(p) {
		return "", fmt.Errorf("%q isn't a path in the project's folder", p)
	}
	c := path.Clean(p)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") {
		return "", fmt.Errorf("%q isn't a path in the project's folder", p)
	}
	if c == ".git" || strings.HasPrefix(c, ".git/") {
		return "", fmt.Errorf("%q is in the repo's .git", p)
	}
	return c, nil
}

func cleanAll(ps []string) ([]string, error) {
	if len(ps) == 0 {
		return nil, errors.New("no files given")
	}
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		c, err := clean(p)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// blob is a file's content at spec (HEAD:./p or :./p), "" if it isn't
// there; tooBig if it's more than MaxDiff.
func (r *Repo) blob(ctx context.Context, spec string) (content []byte, tooBig bool) {
	size, err := r.git(ctx, nil, "cat-file", "-s", spec)
	if err != nil {
		return nil, false
	}
	if n, _ := strconv.Atoi(size); n > MaxDiff {
		return nil, true
	}
	out, err := r.gitOut(ctx, nil, nil, "cat-file", "blob", spec)
	if err != nil {
		return nil, false
	}
	return out, false
}

func binary(b []byte) bool { return bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 }

// Diff is p's staged change (HEAD to the index; orig: a rename's old
// path) or its unstaged one (the index to the file; HEAD's for a file
// with a conflict, whose index has no single version).
func (r *Repo) Diff(ctx context.Context, p, orig string, staged bool) (Diff, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	p, err := clean(p)
	if err != nil {
		return Diff{}, err
	}
	from := p
	if orig != "" {
		if from, err = clean(orig); err != nil {
			return Diff{}, err
		}
	}
	d := Diff{Path: p}
	var a, b []byte
	var aBig, bBig bool
	if staged {
		a, aBig = r.blob(ctx, "HEAD:./"+from)
		b, bBig = r.blob(ctx, ":./"+p)
	} else {
		a, aBig = r.blob(ctx, ":./"+p)
		if a == nil && !aBig {
			a, aBig = r.blob(ctx, "HEAD:./"+p) // a conflict: no stage 0
		}
		st, err := r.fs.Stat(p)
		switch {
		case err != nil || !st.Exists:
		case st.Size > MaxDiff:
			bBig = true
		default:
			f, err := r.fs.Read(p)
			if err != nil {
				d.Note = strings.TrimPrefix(err.Error(), p+" ")
				return d, nil
			}
			b = []byte(f.Content)
		}
	}
	if aBig || bBig {
		d.Note = fmt.Sprintf("it's larger than %d MB", MaxDiff>>20)
		return d, nil
	}
	if binary(a) || binary(b) {
		d.Binary = true
		return d, nil
	}
	if !utf8.Valid(a) || !utf8.Valid(b) {
		d.Note = "it isn't UTF-8 text"
		return d, nil
	}
	if why := projectfs.TooLarge(string(a) + string(b)); why != "" {
		d.Note = "it's " + why
		return d, nil
	}
	d.Original, d.Modified = string(a), string(b)
	return d, nil
}

// write runs one pane write: one at a time per folder.
func (r *Repo) write(ctx context.Context, timeout time.Duration, f func(ctx context.Context) error) error {
	l := folderLock(r.dir)
	l.Lock()
	defer l.Unlock()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return f(ctx)
}

// untrustedFilters are the filter drivers the repo's config defines that
// yours doesn't: gitsafe turns them off, so a file one applies to would
// be stored or written raw.
func (r *Repo) untrustedFilters(ctx context.Context) map[string]bool {
	names := func(yours bool) map[string]bool {
		m := map[string]bool{}
		ks, _ := gitsafe.Keys(ctx, r.dir, yours) // a config git can't read fails the write too
		for _, k := range ks {
			if k.Section == "filter" && k.Sub != "" && slices.Contains([]string{"clean", "smudge", "process"}, k.Name) {
				m[k.Sub] = true
			}
		}
		return m
	}
	bad := names(false)
	for n := range names(true) {
		delete(bad, n)
	}
	return bad
}

// refuseFiltered refuses paths that a filter the repo defines (and you
// don't) applies to.
func (r *Repo) refuseFiltered(ctx context.Context, paths []string) error {
	bad := r.untrustedFilters(ctx)
	if len(bad) == 0 {
		return nil
	}
	out, err := r.gitOut(ctx, nil, nil, append([]string{"check-attr", "-z", "filter", "--"}, paths...)...)
	if err != nil {
		return err
	}
	f := strings.Split(string(out), "\x00")
	for i := 0; i+2 < len(f); i += 3 {
		if bad[f[i+2]] {
			return fmt.Errorf("%s uses the %s filter, which the repo's own config defines, so agentyard doesn't run it: do this one in a terminal there", f[i], f[i+2])
		}
	}
	return nil
}

// refuseFilteredRepo refuses a write of many files (switch, pull) when a
// filter the repo defines (and you don't) applies to any file in it.
func (r *Repo) refuseFilteredRepo(ctx context.Context) error {
	for n := range r.untrustedFilters(ctx) {
		// attr: pathspec magic: not literal for this one.
		out, err := gitsafe.Output(ctx, r.dir, nil, nil, "ls-files", "-z", "--", ":(top,attr:filter="+n+")")
		if err == nil && len(out) > 0 {
			return fmt.Errorf("files here use the %s filter, which the repo's own config defines, so agentyard doesn't run it: do this in a terminal there", n)
		}
	}
	return nil
}

// Stage stages paths: their changes, new files and deletions.
func (r *Repo) Stage(ctx context.Context, paths []string) error {
	ps, err := cleanAll(paths)
	if err != nil {
		return err
	}
	if ps, err = r.onDisk(ctx, ps); err != nil {
		return err
	}
	return r.write(ctx, time.Minute, func(ctx context.Context) error {
		if err := r.refuseFiltered(ctx, ps); err != nil {
			return err
		}
		// git add runs git status in a submodule, with that one's config,
		// which nobody read; update-index only takes its HEAD. Folders are
		// add's all the same: update-index takes files.
		var files, dirs []string
		for _, p := range ps {
			full := filepath.Join(r.dir, filepath.FromSlash(p))
			if fi, err := os.Lstat(full); err == nil && fi.IsDir() {
				if _, err := os.Lstat(filepath.Join(full, ".git")); err != nil {
					dirs = append(dirs, p)
					continue
				}
			}
			files = append(files, p)
		}
		mine := trustedFilters(ctx)
		if len(files) > 0 {
			if _, err := r.git(ctx, mine, append([]string{"update-index", "--add", "--remove", "--replace", "--"}, files...)...); err != nil {
				return err
			}
		}
		if len(dirs) > 0 {
			_, err := r.git(ctx, mine, append([]string{"add", "-A", "--"}, dirs...)...)
			return err
		}
		return nil
	})
}

// Unstage takes paths' staged changes out of the index, leaving the
// files as they are.
func (r *Repo) Unstage(ctx context.Context, paths []string) error {
	ps, err := cleanAll(paths)
	if err != nil {
		return err
	}
	if ps, err = r.onDisk(ctx, ps); err != nil {
		return err
	}
	return r.write(ctx, time.Minute, func(ctx context.Context) error {
		if _, err := r.git(ctx, nil, "rev-parse", "--verify", "-q", "HEAD"); err != nil {
			_, err := r.git(ctx, nil, append([]string{"rm", "--cached", "-r", "-q", "--"}, ps...)...)
			return err
		}
		_, err := r.git(ctx, nil, append([]string{"restore", "--staged", "--"}, ps...)...)
		return err
	})
}

// Discard throws paths' unstaged changes away: a tracked file goes back
// to the index's version, an untracked one is deleted.
func (r *Repo) Discard(ctx context.Context, paths []string) error {
	ps, err := cleanAll(paths)
	if err != nil {
		return err
	}
	if ps, err = r.onDisk(ctx, ps); err != nil {
		return err
	}
	return r.write(ctx, time.Minute, func(ctx context.Context) error {
		out, err := r.gitOut(ctx, nil, nil, append([]string{"ls-files", "-z", "--others", "--exclude-standard", "--"}, ps...)...)
		if err != nil {
			return err
		}
		pre, _ := r.prefix(ctx)
		untracked := map[string]bool{}
		for p := range strings.SplitSeq(string(out), "\x00") {
			if p != "" {
				untracked[strings.TrimPrefix(p, pre)] = true
			}
		}
		var tracked []string
		for _, p := range ps {
			if !untracked[p] {
				tracked = append(tracked, p)
			}
		}
		if len(tracked) > 0 {
			if err := r.refuseFiltered(ctx, tracked); err != nil {
				return err
			}
			if _, err := r.git(ctx, trustedFilters(ctx), append([]string{"restore", "--worktree", "--"}, tracked...)...); err != nil {
				return err
			}
		}
		root, err := os.OpenRoot(r.dir)
		if err != nil {
			return err
		}
		defer root.Close()
		for _, p := range ps {
			if untracked[p] {
				if err := root.Remove(filepath.FromSlash(p)); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// ErrNoIdentity: your git config has no name or email to commit with.
var ErrNoIdentity = errors.New("git doesn't know who you are on this machine: set them with git config --global user.name and user.email")

// Commit commits what's staged with message, as you (your own user.name
// and user.email, and your signing if you sign), with no hooks. Amend
// replaces the last commit; with no message it keeps the last one's.
func (r *Repo) Commit(ctx context.Context, message string, amend bool) error {
	message = strings.TrimSpace(message)
	if message == "" && !amend {
		return errors.New("a commit needs a message")
	}
	return r.write(ctx, 2*time.Minute, func(ctx context.Context) error {
		you := gitsafe.Trusted(ctx, `^(user\.(name|email|signingkey)|commit\.gpgsign|gpg\..*)$`)
		name, email := "", ""
		for i := 1; i < len(you); i += 2 {
			k, v, _ := strings.Cut(you[i], "=")
			switch k {
			case "user.name":
				name = v
			case "user.email":
				email = v
			}
		}
		if name == "" || email == "" {
			return ErrNoIdentity
		}
		// Your identity by environment, which wins over every config
		// (the repo's author.* and committer.* included).
		env := []string{"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + email, "GIT_COMMITTER_NAME=" + name, "GIT_COMMITTER_EMAIL=" + email}
		extra := append([]string{"-c", "commit.gpgsign=false"}, you...)
		args := []string{"commit", "-q", "--no-verify"}
		if amend {
			args = append(args, "--amend")
			if message == "" {
				args = append(args, "--no-edit")
			}
		}
		if message != "" {
			args = append(args, "-m", message)
		}
		_, err := r.gitOut(ctx, append(trustedFilters(ctx), extra...), env, args...)
		return err
	})
}

var branchName = regexp.MustCompile(`^[^\s~^:?*\[\\]+$`)

// Switch checks out branch, or makes it at HEAD and checks it out.
func (r *Repo) Switch(ctx context.Context, branch string, create bool) error {
	if !branchName.MatchString(branch) || strings.HasPrefix(branch, "-") {
		return fmt.Errorf("%q isn't a branch name", branch)
	}
	return r.write(ctx, 2*time.Minute, func(ctx context.Context) error {
		if _, err := r.git(ctx, nil, "check-ref-format", "--branch", branch); err != nil {
			return fmt.Errorf("%q isn't a branch name", branch)
		}
		if err := r.refuseFilteredRepo(ctx); err != nil {
			return err
		}
		args := []string{"switch", "--no-guess", branch}
		if create {
			args = []string{"switch", "-c", branch}
		}
		_, err := r.git(ctx, trustedFilters(ctx), args...)
		return err
	})
}

// connects says whether a config key decides where fetch, pull and push
// connect and with what: set by the repo itself, your login could go where
// it says (a proxy, a rewritten URL, a helper of its own).
func connects(k gitsafe.Key) bool {
	switch k.Section {
	case "http", "https", "credential", "url", "protocol":
		return true
	case "core":
		return slices.Contains([]string{"sshcommand", "askpass", "gitproxy"}, k.Name)
	case "remote":
		return slices.Contains([]string{"uploadpack", "receivepack", "vcs", "proxy", "proxyauthmethod"}, k.Name)
	}
	return false
}

// refuseConnect refuses sync when the repo's own config (not yours) sets
// such a key.
func (r *Repo) refuseConnect(ctx context.Context) error {
	ks, err := gitsafe.Keys(ctx, r.dir, false)
	if err != nil {
		return friendly(err)
	}
	for _, k := range ks {
		if connects(k) {
			return fmt.Errorf("the repo's own config sets %s, which decides where git connects, so agentyard won't use your login with it: sync from a terminal there", k.Full)
		}
	}
	return nil
}

// yourLogin is your own credential helper and ssh command, for sync.
func yourLogin(ctx context.Context) []string {
	return append(trustedFilters(ctx), gitsafe.Trusted(ctx, `^(credential\..*|core\.(sshcommand|askpass))$`)...)
}

// Fetch fetches from the branch's remote (or origin), with your login.
func (r *Repo) Fetch(ctx context.Context) error {
	return r.write(ctx, 3*time.Minute, func(ctx context.Context) error {
		if err := r.refuseConnect(ctx); err != nil {
			return err
		}
		_, err := r.gitOut(ctx, yourLogin(ctx), []string{gitsafe.Sync}, "fetch", "--quiet")
		return err
	})
}

// Pull pulls the branch's upstream into it, as git pull does by your
// config (merge, rebase or fast-forward only), with your login.
func (r *Repo) Pull(ctx context.Context) error {
	return r.write(ctx, 3*time.Minute, func(ctx context.Context) error {
		if err := r.refuseConnect(ctx); err != nil {
			return err
		}
		if err := r.refuseFilteredRepo(ctx); err != nil {
			return err
		}
		_, err := r.gitOut(ctx, yourLogin(ctx), []string{gitsafe.Sync}, "pull", "--quiet", "--no-edit")
		return err
	})
}

// pushBranch is the branch of st.Remote that a push writes: the one of the
// same name, as git's push.default simple and current have it, or the
// upstream when your own config says so.
func (r *Repo) pushBranch(ctx context.Context, st Status) string {
	mode := gitsafe.Trusted(ctx, `^push\.default$`)
	if len(mode) > 0 && (strings.HasSuffix(mode[len(mode)-1], "=upstream") || strings.HasSuffix(mode[len(mode)-1], "=tracking")) {
		from, _ := r.git(ctx, nil, "config", "--get", "branch."+st.Branch+".remote")
		merge, _ := r.git(ctx, nil, "config", "--get", "branch."+st.Branch+".merge")
		if b, ok := strings.CutPrefix(merge, "refs/heads/"); ok && from == st.Remote {
			return b
		}
	}
	return st.Branch
}

// ErrPushChanged: where a push goes isn't where the user was told.
var ErrPushChanged = errors.New("where it would push to changed since you were asked, so nothing was pushed: look again")

// Push pushes the branch, setting its upstream on remote when it has none,
// with your login. It pushes that branch alone, to PushTo: the repo's config
// could have a plain git push write or delete others (remote.*.push, mirror).
// to and url are the status' PushTo and PushURL that the user agreed to, ""
// when nobody was asked: the agent may have changed them since.
func (r *Repo) Push(ctx context.Context, to, url string) error {
	return r.write(ctx, 3*time.Minute, func(ctx context.Context) error {
		if err := r.refuseConnect(ctx); err != nil {
			return err
		}
		st, err := r.Status(ctx)
		if err != nil {
			return err
		}
		switch {
		case st.Branch == "":
			return errors.New("HEAD isn't on a branch: switch to one to push it")
		case st.Remote == "":
			return errors.New("the repo has no remote to push to")
		case strings.HasPrefix(st.Remote, "-"):
			return fmt.Errorf("%q isn't a remote's name", st.Remote)
		case to != "" && to != st.PushTo || url != "" && url != st.PushURL:
			return ErrPushChanged
		}
		dest := "refs/heads/" + strings.TrimPrefix(st.PushTo, st.Remote+"/")
		if _, err = r.gitOut(ctx, yourLogin(ctx), []string{gitsafe.Sync}, "push", "--quiet", "--no-verify", st.Remote, "refs/heads/"+st.Branch+":"+dest); err != nil || st.Upstream != "" {
			return err
		}
		return r.setUpstream(ctx, st.Branch, st.Remote)
	})
}

// setUpstream is push -u's last step, in the repo's own config: the git that
// pushed saw a copy (gitsafe). git config runs nothing.
func (r *Repo) setUpstream(ctx context.Context, branch, remote string) error {
	for _, kv := range [][2]string{{"remote", remote}, {"merge", "refs/heads/" + branch}} {
		cmd := proc.CommandContext(ctx, "git", "-C", r.dir, "config", "--local", "--replace-all", "branch."+branch+"."+kv[0], kv[1])
		cmd.Env = gitenv.Environ()
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("pushed, but its upstream isn't set: %s", firstLine(string(out)))
		}
	}
	return nil
}

// Unlock removes the repo's index.lock, left by a git that crashed. Only
// for when no git is running there: the daemon asks only while the agent
// is idle, and the app asks you first.
func (r *Repo) Unlock(ctx context.Context) error {
	return r.write(ctx, 10*time.Second, func(ctx context.Context) error {
		gd := r.gitDir(ctx)
		if gd == "" {
			return errors.New("the folder isn't in a git repo")
		}
		err := os.Remove(filepath.Join(gd, "index.lock"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	})
}
