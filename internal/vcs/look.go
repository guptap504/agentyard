package vcs

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/gitsafe"
	"github.com/guptap504/agentyard/internal/projectfs"
)

// Looking at another branch, or another worktree of the repo, in the place of
// a project's folder: to read only, and at any time, as it changes nothing. A
// branch's files come from git's objects, with no checkout; a worktree's from
// its folder.
//
// A look names one: a branch by git's full name for it (refs/heads/login,
// refs/remotes/origin/login), a worktree by git's name for it after
// "worktree/" (the repo's main one has none). "" is the folder itself.
const (
	heads     = "refs/heads/"
	remotes   = "refs/remotes/"
	worktrees = "worktree/"
)

// MaxPlaces is how many branches there are to choose from.
const MaxPlaces = 10_000

// Place is something to look at.
type Place struct {
	Look   string `json:"look"`
	Name   string `json:"name"`             // the branch, or the worktree's folder's name
	Branch string `json:"branch,omitempty"` // a worktree's
	Path   string `json:"path,omitempty"`   // a worktree's, as git has it
	Why    string `json:"why,omitempty"`    // it can't be looked at
}

// Tree is files to read, and what's changed in them: the folder's, a
// worktree's or a branch's.
type Tree interface {
	List(ctx context.Context, rel string) (projectfs.List, error)
	Read(ctx context.Context, rel string) (projectfs.File, error)
	Stat(ctx context.Context, rel string) (projectfs.Stat, error)
	Names(ctx context.Context) (Names, error)
	Search(ctx context.Context, in Names, q projectfs.Query) (projectfs.Found, error)
	Status(ctx context.Context) (Status, error)
	// Change is a file's diff: what the commits since the base (Status.Base)
	// changed, or as Repo.Diff.
	Change(ctx context.Context, p, orig string, staged, since bool) (Diff, error)
}

// Look opens what look names. mount is where the agent has the folder, if
// that's in a sandbox: git in there writes its paths so.
func Look(ctx context.Context, folder, look, mount string) (Tree, error) {
	r, err := Open(folder)
	if err != nil || look == "" {
		return r, err
	}
	pre, ok, err := r.prefix(ctx)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("the folder isn't in a git repository")
	}
	if name, ok := strings.CutPrefix(look, worktrees); ok {
		return r.worktree(ctx, name, pre, mount)
	}
	name, ok := strings.CutPrefix(look, heads)
	if !ok {
		name, ok = strings.CutPrefix(look, remotes)
	}
	if !ok || !branchName.MatchString(name) {
		return nil, fmt.Errorf("%q isn't something to look at", look)
	}
	commit, err := r.git(ctx, nil, "rev-parse", "-q", "--verify", look+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("there's no branch %s any more", name)
	}
	return &branch{r: r, ref: look, name: name, commit: commit, pre: pre}, nil
}

// Places is what there is to look at: the other worktrees first, then the
// branches here, then those of the remotes, as last fetched.
func (r *Repo) Places(ctx context.Context, mount string) (ps []Place, more bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ps = []Place{}
	pre, ok, err := r.prefix(ctx)
	if !ok {
		return ps, false, err
	}
	w, err := gitsafe.Where(ctx, r.dir)
	if err != nil {
		return ps, false, friendly(err)
	}
	var names []string
	if w.GitDir != w.Common && filepath.Base(w.Common) == ".git" {
		names = append(names, "")
	}
	des, _ := os.ReadDir(filepath.Join(w.Common, "worktrees"))
	for _, de := range des {
		if !same(filepath.Join(w.Common, "worktrees", de.Name()), w.GitDir) {
			names = append(names, de.Name())
		}
	}
	for i, n := range names {
		if i == MaxPlaces {
			more = true
			break
		}
		p := Place{Look: worktrees + n, Name: n}
		t, err := r.worktreeIn(ctx, w, n, pre, mount, &p)
		if err != nil {
			p.Why = err.Error()
		}
		if t != nil || p.Path != "" {
			ps = append(ps, p)
		}
	}
	out, err := r.git(ctx, nil, "for-each-ref", "--format=%(refname) %(symref)", heads, remotes)
	if err != nil {
		return ps, more, err
	}
	n := 0
	for line := range strings.SplitSeq(out, "\n") {
		ref, to, _ := strings.Cut(line, " ")
		if ref == "" || to != "" { // origin/HEAD is another's other name
			continue
		}
		if n++; n > MaxPlaces {
			return ps, true, nil
		}
		ps = append(ps, Place{Look: ref, Name: strings.TrimPrefix(strings.TrimPrefix(ref, heads), remotes)})
	}
	return ps, more, nil
}

func same(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// worktree is the one git calls name, to read.
func (r *Repo) worktree(ctx context.Context, name, pre, mount string) (*Repo, error) {
	if strings.ContainsAny(name, `/\:`) || name == "." || name == ".." || strings.ContainsRune(name, 0) {
		return nil, fmt.Errorf("%q isn't a worktree's name", name)
	}
	w, err := gitsafe.Where(ctx, r.dir)
	if err != nil {
		return nil, friendly(err)
	}
	return r.worktreeIn(ctx, w, name, pre, mount, &Place{})
}

const smallText = 64 << 10

var errGone = errors.New("its folder isn't there any more")

// worktreeIn finds a worktree's folder, and says in p what it found. An agent
// can write what it's found by, so the folder must say itself that it's this
// repo's; and one in the project's folder is read through that one
// (projectfs.OpenIn).
func (r *Repo) worktreeIn(ctx context.Context, w gitsafe.Repo, name, pre, mount string, p *Place) (*Repo, error) {
	admin, top := w.Common, filepath.Dir(w.Common) // the main one's
	inside := func(at string) (string, bool) {     // a path in the sandbox, here
		rest, ok := strings.CutPrefix(at, mount+"/")
		if mount == "" || !ok {
			return at, false
		}
		return filepath.Join(r.dir, filepath.FromSlash(rest)), true
	}
	if name != "" {
		admin = filepath.Join(w.Common, "worktrees", name)
		b, err := projectfs.ReadSmallAt(filepath.Join(admin, "gitdir"), smallText)
		if err != nil {
			return nil, errors.New("there's no such worktree any more")
		}
		at := strings.TrimSpace(string(b))
		p.Path = strings.TrimSuffix(at, "/.git")
		top = filepath.FromSlash(at)
		if to, ok := inside(at); ok {
			top = to
		} else if !filepath.IsAbs(top) && !strings.HasPrefix(at, "/") {
			top = filepath.Join(admin, top)
			p.Path = filepath.Dir(top)
		}
		if filepath.Base(top) != ".git" {
			return nil, errGone
		}
		top = filepath.Dir(top)
	} else {
		p.Path = top
	}
	p.Name = cmp.Or(path.Base(filepath.ToSlash(p.Path)), name)
	p.Branch = r.branchOf(ctx, admin)
	if fi, err := os.Stat(top); !filepath.IsAbs(top) || err != nil || !fi.IsDir() {
		if mount != "" && strings.HasPrefix(p.Path, "/") {
			return nil, errors.New("its folder isn't here: it's gone, or only in the agent's sandbox, as it was made outside the project's folder. Its branch can be looked at")
		}
		return nil, errGone
	}
	var fs *projectfs.FS
	var err error
	if rel, ok := projectfs.Within(r.dir, top); ok {
		fs, err = projectfs.OpenIn(r.dir, rel)
	} else {
		fs, err = projectfs.Open(top)
	}
	if err != nil {
		return nil, err
	}
	ours := name == "" && same(filepath.Join(top, ".git"), w.Common)
	if name != "" {
		if b, err := fs.ReadSmall(".git", smallText); err == nil {
			if at, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: "); ok {
				to, ok := inside(at)
				if to = filepath.FromSlash(to); !ok && !filepath.IsAbs(to) {
					to = filepath.Join(top, to)
				}
				ours = same(to, admin)
			}
		}
	}
	if !ours {
		return nil, errors.New("what's in its folder now isn't of this repo")
	}
	t := &Repo{dir: top, fs: fs, home: r.dir, env: []string{"GIT_DIR=" + admin, "GIT_WORK_TREE=" + top}}
	if pre != "" {
		if t.fs, err = fs.In(pre); err != nil {
			return nil, fmt.Errorf("it has no folder %s", strings.TrimSuffix(pre, "/"))
		}
		t.dir = filepath.Join(top, filepath.FromSlash(pre))
	}
	return t, nil
}

// branchOf is the branch that the worktree with the git folder admin is on.
func (r *Repo) branchOf(ctx context.Context, admin string) string {
	b, _ := projectfs.ReadSmallAt(filepath.Join(admin, "HEAD"), smallText)
	ref, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "ref: ")
	if ok && !strings.HasPrefix(ref, heads) || ok && ref == heads+".invalid" { // a repo that keeps it elsewhere (reftable)
		ref, _ = (&Repo{dir: r.dir, home: r.dir, env: []string{"GIT_DIR=" + admin}}).git(ctx, nil, "symbolic-ref", "-q", "HEAD")
	}
	name, ok := strings.CutPrefix(ref, heads)
	if !ok {
		return ""
	}
	return name
}

// The folder's own files, and a worktree's.

func (r *Repo) List(_ context.Context, rel string) (projectfs.List, error) { return r.fs.List(rel) }
func (r *Repo) Read(_ context.Context, rel string) (projectfs.File, error) { return r.fs.Read(rel) }
func (r *Repo) Stat(_ context.Context, rel string) (projectfs.Stat, error) { return r.fs.Stat(rel) }
func (r *Repo) Names(ctx context.Context) (Names, error)                   { return r.files(ctx) }

func (r *Repo) Search(ctx context.Context, in Names, q projectfs.Query) (projectfs.Found, error) {
	return r.fs.Search(ctx, in.Files, q)
}

func (r *Repo) Change(ctx context.Context, p, orig string, staged, since bool) (Diff, error) {
	if !since {
		return r.Diff(ctx, p, orig, staged)
	}
	ref, _ := r.git(ctx, nil, "symbolic-ref", "-q", "HEAD")
	return r.since(ctx, ref, "HEAD", p, orig)
}

// branch is a branch's files, as its last commit has them.
type branch struct {
	r                 *Repo
	ref, name, commit string
	pre               string // the folder's path in the repo
}

// within is a path from the app, as it's in the commit. "" is the folder.
func (b *branch) within(rel string) (shown, spec string, err error) {
	if rel != "" && rel != "." {
		if shown, err = clean(rel); err != nil {
			return "", "", err
		}
	}
	if strings.ContainsAny(shown, "\n") || strings.ContainsRune(shown, utf8.RuneError) {
		return "", "", fmt.Errorf("%q: a file with such a name isn't shown from a branch", shown)
	}
	return shown, b.commit + ":" + strings.TrimSuffix(b.pre+shown, "/"), nil
}

// object is what git says of one: its kind is blob, tree, or why there's none.
type object struct {
	id, kind string
	size     int64
}

// objects asks for some, links in the repo followed.
func (b *branch) objects(ctx context.Context, specs []string) ([]object, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	out, err := b.r.feed(ctx, strings.Join(specs, "\n")+"\n", "cat-file", "--follow-symlinks", "--batch-check")
	if err != nil {
		return nil, err
	}
	var all []object
	for lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n"); len(lines) > 0; lines = lines[1:] {
		f := strings.Fields(lines[0])
		switch {
		case strings.HasSuffix(lines[0], " missing"):
			all = append(all, object{kind: "missing"})
		case len(f) == 2 && slices.Contains([]string{"symlink", "dangling", "loop", "notdir"}, f[0]):
			all = append(all, object{kind: f[0]}) // and where it leads, on a line of its own
			lines = lines[min(1, len(lines)-1):]
		case len(f) == 3:
			n, _ := strconv.ParseInt(f[2], 10, 64)
			all = append(all, object{f[0], f[1], n})
		}
	}
	if len(all) != len(specs) {
		return nil, errors.New("git's answer couldn't be read")
	}
	return all, nil
}

// lacks says why a path of a commit has no content here.
func (r *Repo) lacks(ctx context.Context, commit, p, in string) error {
	out, err := r.gitOut(ctx, nil, nil, "ls-tree", "-z", commit, "--", "./"+p)
	switch {
	case err != nil || strings.Contains(string(out), " blob ") || strings.Contains(string(out), " tree "):
		return fmt.Errorf("%s isn't on this machine: this clone has only a part of the repo", p)
	case strings.HasPrefix(string(out), "160000 "):
		return fmt.Errorf("%s is a git repo of its own (a submodule)", p)
	}
	return fmt.Errorf("%s isn't in %s", p, in)
}

func (b *branch) List(ctx context.Context, rel string) (projectfs.List, error) {
	shown, spec, err := b.within(rel)
	if err != nil {
		return projectfs.List{}, err
	}
	out, err := b.r.gitOut(ctx, nil, nil, "ls-tree", "--full-tree", "-z", spec)
	if err != nil {
		if shown == "" {
			if b.pre != "" {
				return projectfs.List{}, fmt.Errorf("%s has no folder %s", b.name, strings.TrimSuffix(b.pre, "/"))
			}
			return projectfs.List{}, errors.New("its files aren't on this machine: this clone has only a part of the repo")
		}
		// It may be a link to a folder.
		at, err := b.objects(ctx, []string{spec})
		if err != nil {
			return projectfs.List{}, err
		}
		if at[0].kind != "tree" {
			return projectfs.List{}, b.r.lacks(ctx, b.commit, shown, b.name)
		}
		if out, err = b.r.gitOut(ctx, nil, nil, "ls-tree", "--full-tree", "-z", at[0].id); err != nil {
			return projectfs.List{}, err
		}
	}
	l := projectfs.List{Path: shown, Entries: []projectfs.Entry{}}
	var links []string
	var at []int
	for rec := range strings.SplitSeq(string(out), "\x00") {
		about, name, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		e := projectfs.Entry{Name: name, Dir: strings.Contains(about, " tree "), Link: strings.HasPrefix(about, "120000 "), Outside: strings.HasPrefix(about, "160000 ")}
		if e.Link && !strings.Contains(name, "\n") {
			links, at = append(links, strings.TrimSuffix(spec, "/")+slash(spec)+name), append(at, len(l.Entries))
		}
		l.Entries = append(l.Entries, e)
	}
	to, err := b.objects(ctx, links)
	if err != nil {
		return projectfs.List{}, err
	}
	for i, o := range to {
		e := &l.Entries[at[i]]
		e.Dir, e.Outside = o.kind == "tree", o.kind != "tree" && o.kind != "blob" && o.kind != "missing"
	}
	projectfs.Sort(&l)
	return l, nil
}

// slash is what's between a folder's spec and a name in it.
func slash(spec string) string {
	if strings.HasSuffix(spec, ":") {
		return ""
	}
	return "/"
}

func (b *branch) Stat(ctx context.Context, rel string) (projectfs.Stat, error) {
	shown, spec, err := b.within(rel)
	if err != nil {
		return projectfs.Stat{}, err
	}
	o, err := b.objects(ctx, []string{spec})
	if err != nil {
		return projectfs.Stat{}, err
	}
	if o[0].kind != "blob" {
		return projectfs.Stat{Path: shown}, nil
	}
	return projectfs.Stat{Path: shown, Exists: true, Size: o[0].size, ID: o[0].id}, nil
}

func (b *branch) Read(ctx context.Context, rel string) (projectfs.File, error) {
	shown, spec, err := b.within(rel)
	if err != nil {
		return projectfs.File{}, err
	}
	all, err := b.objects(ctx, []string{spec})
	if err != nil {
		return projectfs.File{}, err
	}
	switch o := all[0]; o.kind {
	case "blob":
		if err := projectfs.Fits(shown, o.size); err != nil {
			return projectfs.File{}, err
		}
		data, err := b.r.gitOut(ctx, nil, nil, "cat-file", "blob", o.id)
		if err != nil {
			return projectfs.File{}, err
		}
		if err := projectfs.Text(shown, data); err != nil {
			return projectfs.File{}, err
		}
		return projectfs.File{Stat: projectfs.Stat{Path: shown, Exists: true, Size: o.size, ID: o.id}, Content: string(data)}, nil
	case "tree":
		return projectfs.File{}, fmt.Errorf("%s is a folder", shown)
	case "missing":
		return projectfs.File{}, b.r.lacks(ctx, b.commit, shown, b.name)
	default:
		return projectfs.File{}, fmt.Errorf("%s: a symlink that leads out of the repo, or nowhere", shown)
	}
}

func (b *branch) Names(ctx context.Context) (Names, error) {
	out, err := b.r.gitOut(ctx, nil, nil, "ls-tree", "--full-tree", "-r", "-z", b.commit+":"+strings.TrimSuffix(b.pre, "/"))
	if err != nil {
		return Names{}, err
	}
	n := Names{Files: []string{}}
	room := projectfs.MaxEncoded
	for rec := range strings.SplitSeq(string(out), "\x00") {
		about, p, ok := strings.Cut(rec, "\t")
		f := strings.Fields(about)
		if !ok || len(f) != 3 || f[1] != "blob" {
			continue
		}
		if room -= projectfs.EncodedSize(p) + 1; room < 0 || len(n.Files) >= MaxNames {
			n.More = true
			break
		}
		id := f[2]
		if f[0] == "120000" {
			id = "" // a link isn't searched: what it leads to is, by its own name
		}
		n.Files, n.ids = append(n.Files, p), append(n.ids, id)
	}
	return n, nil
}

func (b *branch) Search(ctx context.Context, in Names, q projectfs.Query) (projectfs.Found, error) {
	t := projectfs.Blobs{}
	var ids []string
	for i, p := range in.Files {
		if in.ids[i] != "" {
			t.Names, ids = append(t.Names, p), append(ids, in.ids[i])
		}
	}
	if len(ids) > 0 {
		sizes, err := b.objects(ctx, ids)
		if err != nil {
			return projectfs.Found{Matches: []projectfs.Match{}}, err
		}
		for _, o := range sizes {
			if o.kind != "blob" {
				o.size = -1
			}
			t.Sizes = append(t.Sizes, o.size)
		}
	}
	t.Read = func(ctx context.Context, from, to int) ([][]byte, error) {
		var ask []string
		for k := from; k < to; k++ {
			if t.Sizes[k] >= 0 && t.Sizes[k] <= projectfs.MaxEncoded {
				ask = append(ask, ids[k])
			}
		}
		out, err := b.r.feed(ctx, strings.Join(ask, "\n")+"\n", "cat-file", "--batch", "--buffer")
		if err != nil {
			return nil, err
		}
		texts := make([][]byte, to-from)
		for k := from; k < to; k++ { // "<id> blob <size>\n", the content, "\n"
			if t.Sizes[k] < 0 || t.Sizes[k] > projectfs.MaxEncoded {
				continue
			}
			head, rest, ok := bytes.Cut(out, []byte("\n"))
			if !ok || !strings.HasPrefix(string(head), ids[k]) {
				return nil, errors.New("git's answer couldn't be read")
			}
			if bytes.HasSuffix(head, []byte(" missing")) { // since: a gc
				out = rest
				continue
			}
			n := int(t.Sizes[k])
			if len(rest) < n+1 {
				return nil, errors.New("git's answer was cut short")
			}
			texts[k-from], out = rest[:n:n], rest[n+1:]
		}
		return texts, nil
	}
	return t.Search(ctx, q)
}

func (b *branch) Status(ctx context.Context) (Status, error) {
	st := Status{Repo: true, Branch: b.name, Head: b.commit[:7]}
	return st, b.r.sinceBase(ctx, &st, b.ref, b.commit)
}

func (b *branch) Change(ctx context.Context, p, orig string, _, _ bool) (Diff, error) {
	return b.r.since(ctx, b.ref, b.commit, p, orig)
}

// base is where the branch ref left the repo's default branch: the last commit
// they have in common, and that branch's name. Not the branch the folder is
// on: the agent changes that, and with it what the same branch would show. The
// default one is what the remote says, or main or master, or with none of them
// the folder's. The remote's copy of it counts too, so that what was merged
// there isn't taken for the branch's own.
func (r *Repo) base(ctx context.Context, ref, commit string) (name, id, why string) {
	out, _ := r.git(ctx, nil, "for-each-ref", "--format=%(refname) %(symref)", remotes+"origin/HEAD",
		heads+"main", remotes+"origin/main", heads+"master", remotes+"origin/master")
	refs := strings.Fields(out)
	var def []string
	if i := slices.Index(refs, remotes+"origin/HEAD"); i >= 0 && i+1 < len(refs) && strings.HasPrefix(refs[i+1], remotes+"origin/") {
		n := strings.TrimPrefix(refs[i+1], remotes+"origin/")
		def = []string{heads + n, remotes + "origin/" + n}
	} else if slices.Contains(refs, heads+"main") || slices.Contains(refs, remotes+"origin/main") {
		def = []string{heads + "main", remotes + "origin/main"}
	} else if slices.Contains(refs, heads+"master") || slices.Contains(refs, remotes+"origin/master") {
		def = []string{heads + "master", remotes + "origin/master"}
	} else {
		home := r
		if r.home != "" {
			home = &Repo{dir: r.home}
		}
		at, _ := home.git(ctx, nil, "symbolic-ref", "-q", "HEAD")
		def = []string{at}
	}
	var with []string
	for _, d := range def {
		if d == "" || d == ref {
			continue
		}
		if _, err := r.git(ctx, nil, "rev-parse", "-q", "--verify", d+"^{commit}"); err == nil {
			with = append(with, d)
		}
	}
	if len(with) == 0 {
		return "", "", "There's no other branch to compare it with."
	}
	name = strings.TrimPrefix(strings.TrimPrefix(with[0], heads), remotes)
	id, err := r.git(ctx, nil, append([]string{"merge-base", commit}, with...)...)
	if err != nil || id == "" {
		return name, "", "It has no commit in common with " + name + " on this machine, so what it changed can't be told."
	}
	return name, id, ""
}

// sinceBase puts in st what the commits of ref changed since its base.
func (r *Repo) sinceBase(ctx context.Context, st *Status, ref, commit string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var id string
	if st.Base, id, st.NoBase = r.base(ctx, ref, commit); id == "" {
		return nil
	}
	args := func(renames string) []string {
		return []string{"diff", "--name-status", "-z", "--relative", "--no-ext-diff", "--no-textconv", renames, id, commit, "--", "."}
	}
	out, err := r.gitOut(ctx, nil, nil, args("--find-renames")...)
	if err != nil { // finding renames reads files, which a part of a repo lacks
		if out, err = r.gitOut(ctx, nil, nil, args("--no-renames")...); err != nil {
			return err
		}
	}
	f := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	for i := 0; i+1 < len(f); i += 2 {
		c := File{Index: f[i][:min(1, len(f[i]))], Work: " ", Path: f[i+1]}
		if (c.Index == "R" || c.Index == "C") && i+2 < len(f) {
			c.Orig, c.Path = f[i+1], f[i+2]
			i++
		}
		if len(st.Since) == MaxFiles {
			st.SinceMore = true
			break
		}
		st.Since = append(st.Since, c)
	}
	return nil
}

// since is what the commits of ref changed in p since its base.
func (r *Repo) since(ctx context.Context, ref, commit, p, orig string) (Diff, error) {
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
	_, id, why := r.base(ctx, ref, commit)
	if id == "" {
		return Diff{}, errors.New(why)
	}
	a, aBig := r.blob(ctx, id+":./"+from)
	b, bBig := r.blob(ctx, commit+":./"+p)
	// One that's nil isn't there, or isn't on this machine.
	for _, x := range []struct {
		none   bool
		at, in string
	}{{a == nil && !aBig, id, from}, {b == nil && !bBig, commit, p}} {
		if !x.none {
			continue
		}
		if err := r.lacks(ctx, x.at, x.in, ""); !strings.HasSuffix(err.Error(), " isn't in ") {
			return Diff{Path: p, Note: strings.TrimPrefix(err.Error(), x.in+" ")}, nil
		}
	}
	return sides(p, a, b, aBig || bBig), nil
}
