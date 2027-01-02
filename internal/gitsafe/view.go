package gitsafe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/projectfs"
	"github.com/guptap504/agentyard/internal/sys"
)

// view is how one git run sees a repo. The agent can rewrite .git/config at
// any time, also between a look at it and the git that reads it, so git never
// reads it here: it gets a folder of ours for the repo's common one
// (GIT_COMMON_DIR), whose config has only the harmless keys of what was read
// once, and whose refs and objects are links to the repo's. A program git
// starts (Git LFS, which runs what lfs.extension.* names) sees the same.
//
// Without links (Windows, by default) git reads the repo's own config, with
// the commands in it turned off by name, and the files it's read from are kept
// from changing until git is done (hold).
type view struct {
	tmp  string // "" without one
	env  []string
	es   []entry // the config git sees that isn't ours
	held []io.Closer
}

func (v *view) close() {
	for _, c := range v.held {
		c.Close()
	}
	if v.tmp != "" {
		os.RemoveAll(v.tmp) // the links, not what they lead to
	}
}

// ErrElsewhere: the project's .git leads to a repo that isn't the project's.
var ErrElsewhere = errors.New("the project's .git points at another repo, so agentyard runs no git here")

// Repo is where the repo of a folder is: the folder with its .git, its own git
// folder, and the one that all its worktrees share.
type Repo struct{ Top, GitDir, Common string }

// Where finds dir's repo; its Top is "" when it's in none.
func Where(ctx context.Context, dir string) (Repo, error) {
	es, err := entries(ctx, dir)
	if err != nil {
		return Repo{}, err
	}
	return where(ctx, dir, es)
}

func where(ctx context.Context, dir string, es []entry) (Repo, error) {
	top := topOf(dir)
	if top == "" {
		return Repo{}, nil
	}
	cmd := sys.CommandContext(ctx, "git", "-C", top, "rev-parse", "--absolute-git-dir", "--git-common-dir")
	cmd.Env = Environ()
	out, err := cmd.Output()
	at := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	if err != nil || len(at) != 2 {
		return Repo{}, nil // a .git that isn't one
	}
	gitDir, common := filepath.FromSlash(strings.TrimSpace(at[0])), filepath.FromSlash(strings.TrimSpace(at[1]))
	if !filepath.IsAbs(common) {
		common = filepath.Join(top, common)
	}
	if !belongs(top, gitDir, common, es) {
		return Repo{}, ErrElsewhere
	}
	return Repo{top, gitDir, common}, nil
}

// look makes a view of the repo dir is in, whose config is es.
func look(ctx context.Context, dir string, es []entry) (*view, error) {
	r, err := where(ctx, dir, es)
	if err != nil {
		return nil, err
	}
	top, gitDir, common := r.Top, r.GitDir, r.Common
	if top == "" { // no repo, and none that appears in the meantime
		return &view{env: []string{"GIT_DIR=" + os.DevNull}, es: es}, nil
	}
	v := &view{env: []string{"GIT_DIR=" + gitDir, "GIT_WORK_TREE=" + top}}
	tmp, err := os.MkdirTemp("", "agentyard-git-")
	if err != nil {
		return nil, err
	}
	if err := fill(tmp, common, es); err != nil {
		os.RemoveAll(tmp)
		if !errors.Is(err, errNoLinks) {
			return nil, err
		}
		return hold(ctx, v, top, gitDir, common, es)
	}
	v.tmp = tmp
	// Nothing of the repo's config is left but what's harmless.
	v.es = slices.DeleteFunc(slices.Clone(es), func(e entry) bool { return !e.mine() })
	v.env = append(v.env, "GIT_COMMON_DIR="+tmp)
	return v, nil
}

// topOf is the folder at or above dir that has a .git, whatever
// core.worktree says: set to your home, a switch would write there.
func topOf(dir string) string {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
}

// belongs says whether the repo in gitDir is top's: its .git folder, or one
// elsewhere that says so itself (a linked worktree, a submodule). An agent
// can point its .git at another repo, but not have that one point back.
func belongs(top, gitDir, common string, es []entry) bool {
	own := same(gitDir, filepath.Join(top, ".git")) && !link(filepath.Join(top, ".git"))
	if own {
		return same(common, gitDir)
	}
	if !same(common, gitDir) {
		b, err := projectfs.ReadSmallAt(filepath.Join(gitDir, "gitdir"), 64<<10)
		if err != nil || !same(filepath.Dir(filepath.Dir(gitDir)), common) {
			return false
		}
		back := filepath.FromSlash(strings.TrimSpace(string(b)))
		if !filepath.IsAbs(back) {
			back = filepath.Join(gitDir, back)
		}
		return same(back, filepath.Join(top, ".git"))
	}
	for _, e := range es {
		if e.Full == "core.worktree" && !e.mine() {
			to := filepath.FromSlash(e.value)
			if !filepath.IsAbs(to) {
				to = filepath.Join(gitDir, to)
			}
			return same(to, top)
		}
	}
	return false
}

func link(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

func same(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

var errNoLinks = errors.New("no symbolic links here")

// fill makes tmp the common folder that git sees in place of common.
func fill(tmp, common string, es []entry) error {
	for _, e := range es {
		if e.mine() && e.Section == "filter" && e.Sub == "lfs" {
			// LFS keeps what it cleans beside the repo's objects.
			if err := os.Mkdir(filepath.Join(common, "lfs"), 0o755); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			break
		}
	}
	// hooks isn't here, nor is config.worktree. A file that isn't there yet is
	// made where its link leads; a folder has to be there.
	for _, n := range []string{"objects", "refs", "reftable", "logs", "worktrees", "info", "lfs", "packed-refs", "shallow"} {
		from := filepath.Join(common, n)
		if _, err := os.Stat(from); err != nil && n != "packed-refs" && n != "shallow" {
			continue
		}
		if err := os.Symlink(from, filepath.Join(tmp, n)); err != nil {
			return fmt.Errorf("%w: %v", errNoLinks, err)
		}
	}
	var b strings.Builder
	for _, e := range es {
		if e.mine() || !harmless(e.Key) {
			continue
		}
		fmt.Fprintf(&b, "[%s", e.Section)
		if e.Sub != "" {
			fmt.Fprintf(&b, " \"%s\"", quoteSub.Replace(e.Sub))
		}
		fmt.Fprintf(&b, "]\n\t%s", e.Name)
		if !e.bare {
			fmt.Fprintf(&b, " = \"%s\"", quoteValue.Replace(e.value))
		}
		b.WriteString("\n")
	}
	return os.WriteFile(filepath.Join(tmp, "config"), []byte(b.String()), 0o600)
}

var (
	quoteSub   = strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	quoteValue = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`, "\b", `\b`)
)

// harmless are the keys of a repo's own config that git may see: the ones
// that say how the repo is stored, how its files are written and where its
// branches go. None names a command, a file to read, another work tree, or
// what else a push writes.
func harmless(k Key) bool {
	in := func(names ...string) bool { return slices.Contains(names, k.Name) }
	switch k.Section {
	case "core":
		return k.Sub == "" && in("repositoryformatversion", "bare", "filemode", "ignorecase", "precomposeunicode", "symlinks", "autocrlf", "eol", "safecrlf",
			"checkroundtripencoding", "logallrefupdates", "sharedrepository", "sparsecheckout", "sparsecheckoutcone", "longpaths", "bigfilethreshold", "untrackedcache",
			"splitindex", "whitespace", "abbrev", "commentchar", "commentstring", "compression", "protecthfs", "protectntfs", "preloadindex")
	case "extensions":
		return in("objectformat", "compatobjectformat", "refstorage", "noop", "noop-v1", "preciousobjects", "relativeworktrees")
	case "branch":
		return in("remote", "pushremote", "merge", "rebase", "autosetupmerge", "autosetuprebase")
	case "remote":
		return in("url", "pushurl", "fetch", "tagopt", "prune", "prunetags", "pushdefault", "skipdefaultupdate", "skipfetchall")
	case "url":
		return in("insteadof", "pushinsteadof")
	case "pull":
		return in("rebase", "ff")
	case "fetch":
		return in("prune", "prunetags", "fsckobjects", "unpacklimit", "all")
	case "merge":
		return k.Sub == "" && in("ff", "conflictstyle", "renames", "renamelimit", "directoryrenames")
	case "diff":
		return k.Sub == "" && in("renames", "renamelimit", "algorithm")
	case "status":
		return in("renames", "renamelimit", "aheadbehind")
	case "i18n", "index":
		return k.Sub == ""
	}
	return false
}
