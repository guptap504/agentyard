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
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/gitsafe"
	"github.com/guptap504/agentyard/internal/projectfs"
	"github.com/guptap504/agentyard/internal/sys"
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
	// Of a branch or a worktree that's looked at (Look): the branch it's
	// compared with, what its commits changed since it left that one, and if
	// that can't be told why.
	Base      string `json:"base,omitempty"`
	Since     []File `json:"since,omitempty"`
	SinceMore bool   `json:"since_more,omitempty"` // than MaxFiles
	NoBase    string `json:"no_base,omitempty"`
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
	// home and env are a worktree's that's looked at: the project's folder,
	// whose config git runs with, and where git finds the worktree.
	home string
	env  []string
	// May, if set, is asked before each write, once the writes before it
	// are done: an error refuses it.
	May func(ctx context.Context) error
	// Seen, if set, is what the user saw as they asked for the write.
	Seen *Seen
}

// Seen is what a write goes by, as the user saw it: a repo that's no longer
// so isn't written to. What's empty isn't compared.
type Seen struct {
	Branch  string `json:"branch,omitempty"`
	Head    string `json:"head,omitempty"`     // Status.Head
	PushTo  string `json:"push_to,omitempty"`  // Status.PushTo
	PushURL string `json:"push_url,omitempty"` // Status.PushURL
	// Untracked are the files of a discard that the user was told are
	// deleted (nil: not said).
	Untracked []string `json:"untracked,omitempty"`
	Discard   bool     `json:"discard,omitempty"` // Untracked is told, if only that there are none
}

// ErrPushChanged: where a push goes isn't where the user was told.
var ErrPushChanged = errors.New("where it would push to changed since you were asked, to another address or branch, so nothing was pushed: look at it again first")

// check compares it with the repo now.
func (n *Seen) check(ctx context.Context, r *Repo) error {
	if n == nil {
		return nil
	}
	if n.Branch != "" {
		if b, _ := r.git(ctx, nil, "symbolic-ref", "-q", "HEAD"); b != "refs/heads/"+n.Branch {
			return fmt.Errorf("the repo is no longer on %s: look at it again first", n.Branch)
		}
	}
	if n.Head != "" {
		if h, _ := r.git(ctx, nil, "rev-parse", "-q", "--verify", "HEAD"); !strings.HasPrefix(h, n.Head) {
			return errors.New("the last commit is another one now: look at it again first")
		}
	}
	if n.PushTo != "" || n.PushURL != "" {
		branch, _ := r.git(ctx, nil, "symbolic-ref", "-q", "HEAD")
		t := r.target(ctx, strings.TrimPrefix(branch, "refs/heads/"))
		return n.agrees(t.to, t.url)
	}
	return nil
}

// agrees says whether a push to there is the one the user saw.
func (n *Seen) agrees(to, url string) error {
	if n != nil && (n.PushTo != "" && to != n.PushTo || n.PushURL != "" && url != n.PushURL) {
		return ErrPushChanged
	}
	return nil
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
	return r.run(ctx, "", extra, env, args...)
}

// feed is gitOut with stdin.
func (r *Repo) feed(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	return r.run(ctx, stdin, nil, nil, args...)
}

func (r *Repo) run(ctx context.Context, stdin string, extra, env []string, args ...string) ([]byte, error) {
	env = append(append([]string{"GIT_LITERAL_PATHSPECS=1"}, r.env...), env...)
	dir := r.dir
	if r.home != "" {
		dir, extra = r.home, append([]string{"-C", r.dir}, extra...)
	}
	var in io.Reader
	if stdin != "" {
		in = strings.NewReader(stdin)
	}
	out, err := gitsafe.Feed(ctx, dir, in, env, extra, args...)
	return out, friendly(err)
}

// gitPaths runs git with paths on its stdin, as many as there are: a command
// line holds only so many (32 KB on Windows). args end in what reads them.
func (r *Repo) gitPaths(ctx context.Context, extra, paths []string, args ...string) ([]byte, error) {
	return r.run(ctx, strings.Join(paths, "\x00")+"\x00", extra, nil, args...)
}

// fromStdin has a command take its pathspecs from stdin.
var fromStdin = []string{"--pathspec-from-file=-", "--pathspec-file-nul"}

// friendly turns git's refusal for a lock into ErrLocked, and keeps
// what git said otherwise.
func friendly(err error) error {
	var ge *gitsafe.Error
	if !errors.As(err, &ge) {
		return err
	}
	msg := ge.Stderr
	switch {
	case errors.Is(ge.Err, context.DeadlineExceeded):
		return errors.New("git took too long, and was stopped" + after(msg))
	case errors.Is(ge.Err, context.Canceled):
		return errors.New("git was stopped" + after(msg))
	case msg == "":
		return fmt.Errorf("git: %w", ge.Err)
	}
	if strings.Contains(msg, ".lock': File exists") || strings.Contains(msg, ".lock\": File exists") {
		return fmt.Errorf("%w: %s", ErrLocked, firstLine(msg))
	}
	return errors.New(strings.TrimPrefix(msg, "fatal: "))
}

func after(msg string) string {
	if msg == "" {
		return ""
	}
	return ": " + msg
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimPrefix(l, "fatal: ")
}

// prefix is the folder's path in its repo ("sub/" or ""), or ok false
// if the folder isn't in a work tree. A git that can't say is an error: it's
// missing, the config is broken, or the folder is someone else's.
func (r *Repo) prefix(ctx context.Context) (pre string, ok bool, err error) {
	out, err := r.gitOut(ctx, nil, nil, "rev-parse", "--is-inside-work-tree", "--show-prefix")
	if err != nil {
		if strings.Contains(err.Error(), "not a git repository") {
			err = nil
		}
		return "", false, err
	}
	in, pre, _ := strings.Cut(string(out), "\n")
	return strings.TrimSuffix(pre, "\n"), in == "true", nil // the folder's name may have a newline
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
	pre, ok, err := r.prefix(ctx)
	if !ok {
		return Status{}, err
	}
	st := Status{Repo: true}
	out, err := r.gitOut(ctx, trustedFilters(ctx), nil,
		"status", "--porcelain=v2", "-z", "--branch", "--untracked-files=all", "--ignore-submodules=dirty", "--", ".")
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
	if r.home != "" { // it's looked at: where it would go isn't asked
		ref, commit := "", "HEAD"
		if st.Branch != "" {
			ref = heads + st.Branch
		}
		if st.Head == "" {
			return st, nil
		}
		return st, r.sinceBase(ctx, &st, ref, commit)
	}
	if b, err := r.git(ctx, nil, "for-each-ref", "--count=200", "--format=%(refname:lstrip=2)", "refs/heads"); err == nil && b != "" {
		st.Branches = strings.Split(b, "\n")
	}
	t := r.target(ctx, st.Branch)
	st.Remote, st.PushTo, st.PushURL = t.remote, t.to, t.url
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
			if len(xy) < 2 {
				continue
			}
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
			if rp, ok := rel(strings.TrimPrefix(rec, "? ")); ok && rec != "? " && strings.HasPrefix(rec, "? ") {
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
	if p == "" || strings.ContainsRune(p, 0) || runtime.GOOS == "windows" && strings.Contains(p, `\`) || path.IsAbs(p) || filepath.IsAbs(p) {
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

// link is where p leads, if it's a symlink itself.
func (r *Repo) link(p string) (string, bool) {
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return "", false
	}
	defer root.Close()
	to, err := root.Readlink(filepath.FromSlash(p))
	return filepath.ToSlash(to), err == nil
}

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
		if in, _ := r.git(ctx, nil, "ls-files", "--stage", "--", p); strings.HasPrefix(in, "160000 ") {
			d.Note = "it's a git repo of its own (a submodule)"
			return d, nil
		}
	} else {
		a, aBig = r.blob(ctx, ":./"+p)
		if a == nil && !aBig {
			a, aBig = r.blob(ctx, "HEAD:./"+p) // a conflict: no stage 0
		}
		st, err := r.fs.Stat(p)
		link, isLink := r.link(p)
		switch {
		case isLink:
			b = []byte(link) // as git has it: where it leads, never what's there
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
	return sides(p, a, b, aBig || bBig), nil
}

// sides is a diff of two texts.
func sides(p string, a, b []byte, tooBig bool) Diff {
	d := Diff{Path: p}
	if tooBig {
		d.Note = fmt.Sprintf("it's larger than %d MB", MaxDiff>>20)
		return d
	}
	if binary(a) || binary(b) {
		d.Binary = true
		return d
	}
	if !utf8.Valid(a) || !utf8.Valid(b) {
		d.Note = "it isn't UTF-8 text"
		return d
	}
	if why := projectfs.TooLarge(string(a) + string(b)); why != "" {
		d.Note = "it's " + why
		return d
	}
	d.Original, d.Modified = string(a), string(b)
	return d
}

// write runs one pane write: one at a time per folder.
func (r *Repo) write(ctx context.Context, timeout time.Duration, f func(ctx context.Context) error) error {
	if r.home != "" {
		return errors.New("this is only to look at: nothing is changed in it from here")
	}
	l := folderLock(r.dir)
	l.Lock()
	defer l.Unlock()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if r.May != nil { // now: the write before it may have taken long
		if err := r.May(ctx); err != nil {
			return err
		}
	}
	if err := r.Seen.check(ctx, r); err != nil {
		return err
	}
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
	out, err := r.gitPaths(ctx, nil, paths, "check-attr", "-z", "--stdin", "filter")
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
		files, err := r.filesOf(ctx, ps)
		if err != nil {
			return err
		}
		// Not git add: that one runs git status in a submodule, with a config
		// that nobody read. update-index only takes its HEAD.
		_, err = r.gitPaths(ctx, trustedFilters(ctx), files, "update-index", "--add", "--remove", "--replace", "--ignore-skip-worktree-entries", "-z", "--stdin")
		return err
	})
}

// filesOf are ps with each folder that isn't a repo of its own as the files
// in it that git has or would add. One that's in neither is an error.
func (r *Repo) filesOf(ctx context.Context, ps []string) ([]string, error) {
	var files, look []string // look: folders, and what's gone
	for _, p := range ps {
		full := filepath.Join(r.dir, filepath.FromSlash(p))
		fi, err := os.Lstat(full)
		if err == nil && fi.IsDir() {
			_, err = os.Lstat(filepath.Join(full, ".git"))
		}
		if err != nil {
			look = append(look, p)
			continue
		}
		files = append(files, p)
	}
	if len(look) == 0 {
		return files, nil
	}
	out, err := r.gitOut(ctx, nil, nil, "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", ".")
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for p := range strings.SplitSeq(string(out), "\x00") {
		known[strings.TrimSuffix(p, "/")] = true // a repo of its own ends in /
	}
	for _, p := range look {
		if known[p] {
			files = append(files, p)
			continue
		}
		n := len(files)
		for q := range known {
			if strings.HasPrefix(q, p+"/") {
				files = append(files, q)
			}
		}
		if fi, err := os.Lstat(filepath.Join(r.dir, filepath.FromSlash(p))); len(files) == n && (err != nil || !fi.IsDir()) {
			return nil, fmt.Errorf("%s isn't there any more", p)
		}
	}
	slices.Sort(files)
	return slices.Compact(files), nil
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
			// -f: a file changed since it was staged too. --cached leaves it as it is.
			_, err := r.gitPaths(ctx, nil, ps, append([]string{"rm", "--cached", "-r", "-q", "-f"}, fromStdin...)...)
			return err
		}
		_, err := r.gitPaths(ctx, nil, ps, append([]string{"restore", "--staged"}, fromStdin...)...)
		return err
	})
}

// Discard throws paths' unstaged changes away: a tracked file goes back
// to the index's version, an untracked one is deleted. Nothing else is:
// where git would make room for a file by deleting others, it's refused.
func (r *Repo) Discard(ctx context.Context, paths []string) error {
	ps, err := cleanAll(paths)
	if err != nil {
		return err
	}
	if ps, err = r.onDisk(ctx, ps); err != nil {
		return err
	}
	return r.write(ctx, time.Minute, func(ctx context.Context) error {
		out, err := r.gitOut(ctx, nil, nil, "ls-files", "-z", "--stage", "--", ".")
		if err != nil {
			return err
		}
		module := map[string]bool{} // the tracked ones, and whether each is a submodule
		for rec := range strings.SplitSeq(string(out), "\x00") {
			if meta, p, ok := strings.Cut(rec, "\t"); ok {
				module[p] = strings.HasPrefix(meta, "160000 ")
			}
		}
		if out, err = r.gitOut(ctx, nil, nil, "ls-files", "-z", "--others", "--exclude-standard", "--", "."); err != nil {
			return err
		}
		others := map[string]bool{}
		for p := range strings.SplitSeq(string(out), "\x00") {
			others[p] = true
		}
		var tracked []string
		untracked := map[string]bool{}
		for _, p := range ps {
			sub, ok := module[p]
			switch {
			case sub:
				return fmt.Errorf("%s is a submodule, a repo of its own: do this in a terminal there", p)
			case ok:
				tracked = append(tracked, p)
			case others[p+"/"]:
				return fmt.Errorf("%s is a git repo of its own, so it isn't deleted here", p)
			case others[p] && r.Seen != nil && r.Seen.Discard && !slices.Contains(r.Seen.Untracked, p):
				return fmt.Errorf("%s is untracked now, and git has no copy of it: look at it again first", p)
			case others[p]:
				untracked[p] = true
			default:
				return fmt.Errorf("%s isn't an untracked file any more, nor one git has", p)
			}
		}
		root, err := os.OpenRoot(r.dir)
		if err != nil {
			return err
		}
		defer root.Close()
		var first []string // untracked files in a tracked one's place
		for _, p := range tracked {
			in, err := inPlaceOf(root, p)
			if err != nil {
				return err
			}
			for _, q := range in {
				if !untracked[q] {
					return fmt.Errorf("%s is in the place of %s, and would be deleted: move it away first", q, p)
				}
				if !slices.Contains(first, q) {
					first = append(first, q)
				}
			}
		}
		if err := r.refuseFiltered(ctx, tracked); err != nil {
			return err
		}
		if p, err := r.lfsMissing(ctx, "", tracked); err != nil {
			return err
		} else if p != "" {
			return fmt.Errorf("%s is in Git LFS, and what was in it isn't on this machine, so nothing was discarded: git lfs pull in a terminal there gets it", p)
		}
		remove := func(p string) error {
			delete(untracked, p)
			if err := root.Remove(filepath.FromSlash(p)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
		for _, p := range first {
			if err := remove(p); err != nil {
				return err
			}
		}
		if len(tracked) > 0 {
			if _, err := r.gitPaths(ctx, trustedFilters(ctx), tracked, append([]string{"restore", "--worktree"}, fromStdin...)...); err != nil {
				return err
			}
		}
		for _, p := range ps {
			if untracked[p] {
				if err := remove(p); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// inPlaceOf are the files that git would delete to write p: what's in a
// folder of its name, or a file or a symlink where a folder around it was.
func inPlaceOf(root *os.Root, p string) ([]string, error) {
	for i := range len(p) {
		if p[i] != '/' {
			continue
		}
		if fi, err := root.Lstat(filepath.FromSlash(p[:i])); err == nil && !fi.IsDir() {
			return []string{p[:i]}, nil
		}
	}
	fi, err := root.Lstat(filepath.FromSlash(p))
	if err != nil || !fi.IsDir() {
		return nil, nil
	}
	var out []string
	err = fs.WalkDir(root.FS(), p, func(q string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, q)
		}
		return err
	})
	return out, err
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
		var in io.Reader
		if message != "" { // on stdin: it may be longer than a command line
			args = append(args, "--cleanup=whitespace", "-F", "-")
			in = strings.NewReader(message)
		}
		_, err := gitsafe.Feed(ctx, r.dir, in, env, append(trustedFilters(ctx), extra...), args...)
		return friendly(err)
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
		// An ignored file (.env) that the branch has too isn't written over.
		if !create {
			if err := r.keepUnknown(ctx, "HEAD", "refs/heads/"+branch); err != nil {
				return err
			}
			if p, err := r.lfsMissing(ctx, "HEAD..refs/heads/"+branch, nil); err != nil {
				return err
			} else if p != "" {
				return fmt.Errorf("%s is in Git LFS, and what's in it on %s isn't on this machine: git switch %s in a terminal there gets it", p, branch, branch)
			}
		}
		args := []string{"switch", "--no-guess", "--no-overwrite-ignore", branch}
		if create {
			args = []string{"switch", "--no-track", "-c", branch} // tracking would be written to the config, which git may only read here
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
		branch, _ := r.git(ctx, nil, "symbolic-ref", "-q", "--short", "HEAD")
		login := yourLogin(ctx)
		if merge, _ := r.git(ctx, nil, "config", "--get", "branch."+branch+".merge"); merge != "" {
			// See first what comes: git pull has no --no-overwrite-ignore.
			if _, err := r.gitOut(ctx, yourLogin(ctx), []string{gitsafe.Sync}, "fetch", "--quiet"); err != nil {
				return err
			}
			up, err := r.git(ctx, nil, "rev-parse", "--symbolic-full-name", "@{upstream}")
			if err != nil {
				up = "FETCH_HEAD" // the remote has no fetch line for it
			}
			if err := r.keepUnknown(ctx, "", up); err != nil {
				return err
			}
			if p, err := r.lfsMissing(ctx, "HEAD..."+up, nil); err != nil {
				return err
			} else if p != "" {
				server, local, err := r.lfsServer(ctx, branch, up)
				if err != nil {
					return fmt.Errorf("%s is in Git LFS, %w: git pull in a terminal there gets it", p, err)
				}
				login = append(login, gitsafe.LFS(ctx, server, local)...)
			}
		}
		_, err := r.gitOut(ctx, login, []string{gitsafe.Sync}, "pull", "--quiet", "--no-edit")
		return err
	})
}

// keepUnknown refuses to go from one commit to another (from "": to merge it
// in) when that brings a file where the folder has one git doesn't know.
// Git writes over such a file without a word when it's ignored (.env), and
// in a sparse checkout any.
func (r *Repo) keepUnknown(ctx context.Context, from, to string) error {
	top, err := r.gitOut(ctx, nil, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	dir := strings.TrimSuffix(string(top), "\n")
	span := []string{from, to}
	if from == "" {
		span = []string{"HEAD..." + to}
	}
	out, err := r.gitOut(ctx, nil, nil, append([]string{"diff", "--name-only", "--no-relative", "--no-ext-diff", "--no-textconv", "--no-renames", "--diff-filter=A", "-z"}, span...)...)
	if err != nil {
		return nil // no commits yet, or none in common: git's own checks are left
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var there []string
	for p := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		for q := p; q != "." && q != ""; q = path.Dir(q) { // or a file where its folder goes
			if fi, err := root.Lstat(filepath.FromSlash(q)); err == nil {
				if (q == p || !fi.IsDir()) && !slices.Contains(there, q) {
					there = append(there, q)
				}
				break
			}
		}
	}
	args := []string{"ls-files", "--others", "-z"}
	if s, _ := r.git(ctx, nil, "config", "--type=bool", "core.sparseCheckout"); s != "true" {
		args = append(args, "--ignored", "--exclude-standard")
	}
	var lost []string
	for some := range slices.Chunk(there, 50) {
		out, err := gitsafe.Output(ctx, dir, []string{"GIT_LITERAL_PATHSPECS=1"}, nil, append(append(slices.Clone(args), "--"), some...)...)
		if err != nil {
			return friendly(err)
		}
		if s := strings.TrimSuffix(string(out), "\x00"); s != "" {
			lost = append(lost, strings.Split(s, "\x00")...)
		}
	}
	if len(lost) == 0 {
		return nil
	}
	more := ""
	if n := len(lost) - 5; n > 0 {
		lost, more = lost[:5], fmt.Sprintf(" and %d more", n)
	}
	return fmt.Errorf("this would write over files that aren't in git: %s%s. Move or delete them first", strings.Join(lost, ", "), more)
}

// target is where a push of branch goes.
type target struct {
	remote string // "" for none
	to     string // the remote and its branch, "" with HEAD detached
	url    string // the remote's addresses: a push goes to each
}

func (r *Repo) target(ctx context.Context, branch string) target {
	t := target{remote: r.pushRemote(ctx, branch)}
	if t.remote == "" {
		return t
	}
	t.url, _ = r.git(ctx, nil, "remote", "get-url", "--push", "--all", "--", t.remote)
	t.url = strings.ReplaceAll(t.url, "\n", " and ")
	if branch != "" {
		t.to = t.remote + "/" + r.pushBranch(ctx, branch, t.remote)
	}
	return t
}

// pushBranch is the branch of remote that a push writes: the one of the
// same name, as git's push.default simple and current have it, or the
// upstream when your own config says so.
func (r *Repo) pushBranch(ctx context.Context, branch, remote string) string {
	mode := gitsafe.Trusted(ctx, `^push\.default$`)
	if len(mode) > 0 && (strings.HasSuffix(mode[len(mode)-1], "=upstream") || strings.HasSuffix(mode[len(mode)-1], "=tracking")) {
		from, _ := r.git(ctx, nil, "config", "--get", "branch."+branch+".remote")
		merge, _ := r.git(ctx, nil, "config", "--get", "branch."+branch+".merge")
		if b, ok := strings.CutPrefix(merge, "refs/heads/"); ok && from == remote {
			return b
		}
	}
	return branch
}

// Push pushes the branch, setting its upstream on remote when it has none,
// with your login. It pushes that branch alone, to PushTo: the repo's config
// could have a plain git push write or delete others (remote.*.push, mirror).
// Seen has what the user agreed to: the agent may have changed it since.
func (r *Repo) Push(ctx context.Context) error {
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
		}
		if err := r.Seen.agrees(st.PushTo, st.PushURL); err != nil { // once more: it's this one that's pushed to
			return err
		}
		if err := r.refuseLFS(ctx, st.Branch, st.Remote); err != nil {
			return err
		}
		dest := "refs/heads/" + strings.TrimPrefix(st.PushTo, st.Remote+"/")
		if _, err = r.gitOut(ctx, yourLogin(ctx), []string{gitsafe.Sync}, "push", "--quiet", "--no-verify", st.Remote, "refs/heads/"+st.Branch+":"+dest); err != nil || st.Upstream != "" {
			return err
		}
		return r.setUpstream(ctx, st.Branch, st.Remote)
	})
}

// refuseLFS refuses a push of commits with files in Git LFS. LFS's own
// pre-push hook uploads those files, and no hook runs here: the remote would
// have pointers to files that nobody can get. Nor can agentyard run LFS for
// it: the project's .lfsconfig, which the agent can write, says where the
// files go.
func (r *Repo) refuseLFS(ctx context.Context, branch, remote string) error {
	names, err := r.gitOut(ctx, nil, nil, "log", "-z", "--format=", "--name-only", "--no-renames", "--diff-filter=AM", "refs/heads/"+branch, "--not", "--remotes="+remote)
	if err != nil || len(names) == 0 {
		return err
	}
	up, err := r.git(ctx, nil, "rev-parse", "--show-cdup")
	if err != nil {
		return err
	}
	out, err := gitsafe.Feed(ctx, filepath.Join(r.dir, up), bytes.NewReader(names), nil, nil, "check-attr", "-z", "--stdin", "filter")
	if err != nil {
		return friendly(err)
	}
	f := strings.Split(string(out), "\x00")
	for i := 0; i+2 < len(f); i += 3 {
		if f[i+2] == "lfs" {
			return fmt.Errorf("%s is in Git LFS, and a push from here wouldn't upload it (agentyard runs no hooks): git push in a terminal there does", f[i])
		}
	}
	return nil
}

// setUpstream is push -u's last step, in the repo's own config: the git that
// pushed saw a copy (gitsafe). git config runs nothing.
func (r *Repo) setUpstream(ctx context.Context, branch, remote string) error {
	for _, kv := range [][2]string{{"remote", remote}, {"merge", "refs/heads/" + branch}} {
		cmd := sys.CommandContext(ctx, "git", "-C", r.dir, "config", "--local", "--replace-all", "branch."+branch+"."+kv[0], kv[1])
		cmd.Env = gitsafe.Environ()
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
