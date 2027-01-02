package vcs

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/projectfs"
)

// MaxNames is the most names Files returns; together, as JSON, they take at
// most projectfs.MaxEncoded.
const MaxNames = 200_000

// Names are a project's files, by their paths in its folder with forward
// slashes, sorted. More: there are others, which didn't fit.
type Names struct {
	Files []string `json:"files"`
	More  bool     `json:"more,omitempty"`
	ids   []string // a branch's: what each has in it, by git's name for that
}

// notYours are the folders passed over where no .gitignore speaks: what
// tools fill, not what the user wrote.
var notYours = []string{".git", ".hg", ".svn", "node_modules", ".venv", "__pycache__"}

// Files lists the files of folder and its folders, to go to one by its name.
// Git says what they are, for the folder's repo and those inside it: tracked
// or new, and not ignored. Where there's no repo, or git can't say, they're
// looked up, less notYours.
func Files(ctx context.Context, folder string) (Names, error) {
	r, err := Open(folder)
	if err != nil {
		return Names{}, err
	}
	return r.files(ctx)
}

func (r *Repo) files(ctx context.Context) (Names, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return Names{}, err
	}
	defer root.Close()
	l := lister{r: r, root: root, dir: r.dir, room: projectfs.MaxEncoded}
	err = l.repo(ctx, "")
	if err == errNotRepo || err == nil && len(l.out.Files) == 0 { // or the repo it's in ignores all of it
		err = l.walk(ctx, ".")
	}
	if err != nil && ctx.Err() == nil {
		return Names{}, err
	}
	slices.Sort(l.out.Files)
	l.out.Files = slices.Compact(l.out.Files)
	l.out.More = l.out.More || err != nil // out of time: what was found
	return l.out, nil
}

type lister struct {
	r    *Repo // the folder's own
	root *os.Root
	dir  string
	out  Names
	room int
}

type notRepo struct{}

func (notRepo) Error() string { return "no repo that git can list" }

var errNotRepo error = notRepo{}

// add keeps a file, and says whether there's room for more.
func (l *lister) add(p string) bool {
	l.room -= projectfs.EncodedSize(p) + 1
	if l.room < 0 || len(l.out.Files) >= MaxNames {
		l.out.More = true
		return false
	}
	l.out.Files = append(l.out.Files, p)
	return true
}

// repo adds what git lists in a folder of the project ("" itself), and in
// the repos inside it.
func (l *lister) repo(ctx context.Context, at string) error {
	r := l.r
	if at != "" {
		var err error
		if r, err = Open(filepath.Join(l.dir, filepath.FromSlash(at))); err != nil {
			return errNotRepo
		}
	}
	if _, ok, err := r.prefix(ctx); err != nil || !ok {
		return errNotRepo
	}
	ls := func(args ...string) ([]string, error) {
		out, err := r.gitOut(ctx, nil, nil, append([]string{"ls-files", "-z"}, args...)...)
		return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 }), err
	}
	tracked, err := ls("--stage")
	if err != nil {
		return errNotRepo
	}
	fresh, err := ls("--others", "--exclude-standard")
	if err != nil {
		return errNotRepo
	}
	gone := map[string]bool{}
	if ps, err := ls("--deleted"); err == nil {
		for _, p := range ps {
			gone[p] = true
		}
	}
	var inside []string
	for _, line := range tracked { // "<mode> <object> <stage>\t<path>"
		about, p, ok := strings.Cut(line, "\t")
		switch {
		case !ok || gone[p]:
		case strings.HasPrefix(about, "160000 "): // a submodule
			inside = append(inside, p)
		case !l.add(path.Join(at, p)):
			return nil
		}
	}
	for _, p := range fresh {
		if d, ok := strings.CutSuffix(p, "/"); ok { // a repo that isn't this one's
			inside = append(inside, d)
		} else if !l.add(path.Join(at, p)) {
			return nil
		}
	}
	for _, p := range inside {
		if l.out.More || ctx.Err() != nil {
			break
		}
		l.nested(ctx, path.Join(at, p))
	}
	return ctx.Err()
}

// nested adds the repo at p, unless p leads out of the project, has none of
// its own (a submodule that wasn't fetched), or is only a link.
func (l *lister) nested(ctx context.Context, p string) {
	if fi, err := l.root.Lstat(p); err != nil || !fi.IsDir() {
		return
	}
	if _, err := l.root.Lstat(path.Join(p, ".git")); err == nil {
		_ = l.repo(ctx, p) // one that git can't list is left out
	}
}

// walk adds the files in a folder without a repo; a repo in it lists itself.
func (l *lister) walk(ctx context.Context, at string) error {
	return fs.WalkDir(l.root.FS(), at, func(p string, e fs.DirEntry, err error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil: // not ours to read, or just deleted
			if e != nil && e.IsDir() && p != at {
				return fs.SkipDir
			}
			return nil
		case p == at:
			return nil
		case e.IsDir():
			if slices.Contains(notYours, e.Name()) {
				return fs.SkipDir
			}
			if _, err := l.root.Lstat(path.Join(p, ".git")); err == nil && l.repo(ctx, p) == nil {
				return fs.SkipDir
			}
			return nil
		case !e.Type().IsRegular() && e.Type()&fs.ModeSymlink == 0:
			return nil
		}
		if !l.add(p) {
			return fs.SkipAll
		}
		return nil
	})
}
