package vcs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/projectfs"
)

func look(t *testing.T, folder, at, mount string) Tree {
	t.Helper()
	tr, err := Look(context.Background(), folder, at, mount)
	if err != nil {
		t.Fatalf("looking at %s: %v", at, err)
	}
	return tr
}

func names(l projectfs.List) string {
	var out []string
	for _, e := range l.Entries {
		n := e.Name
		if e.Dir {
			n += "/"
		}
		if e.Link {
			n += "@"
		}
		if e.Outside {
			n += "!"
		}
		out = append(out, n)
	}
	return strings.Join(out, " ")
}

func changed(fs []File) string {
	var out []string
	for _, f := range fs {
		c := f.Index + f.Work + " " + f.Path
		if f.Orig != "" {
			c += "<" + f.Orig
		}
		out = append(out, c)
	}
	return strings.Join(out, ", ")
}

func place(t *testing.T, folder, at, mount string) *Place {
	t.Helper()
	ps, _, err := open(t, folder).Places(context.Background(), mount)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Look == at {
			return &p
		}
	}
	return nil
}

// snapshot is every file under a folder, to see that nothing was written.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, de os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p) // Windows is late with a folder's own list of these
		if err != nil {
			return err
		}
		m[p] = fmt.Sprint(fi.Mode(), fi.ModTime().UnixNano())
		if fi.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			m[p] += string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func sameFiles(t *testing.T, was, now map[string]string) {
	t.Helper()
	for p, x := range now {
		if was[p] != x {
			t.Errorf("%s was written", p)
		}
	}
	for p := range was {
		if _, ok := now[p]; !ok {
			t.Errorf("%s is gone", p)
		}
	}
}

func TestLookAtBranch(t *testing.T) {
	you(t)
	ctx := context.Background()
	d := repo(t)
	run(t, d, "switch", "-qc", "login")
	write(t, filepath.Join(d, "a.txt"), "a on login\n")
	write(t, filepath.Join(d, "src", "über uns.txt"), "find me\nfind me too\n")
	write(t, filepath.Join(d, "src", "b.bin"), "find me\x00")
	write(t, filepath.Join(d, "big.txt"), strings.Repeat("find me\n", projectfs.MaxEncoded/8+10))
	run(t, d, "mv", "sub/c.txt", "sub/moved.txt")
	if runtime.GOOS != "windows" {
		for name, to := range map[string]string{"in": "src/über uns.txt", "dir": "src", "out": "../../etc/passwd", "abs": "/etc/passwd", "gone": "nothing", "loop": "loop"} {
			if err := os.Symlink(to, filepath.Join(d, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	run(t, d, "add", "-A")
	run(t, d, "commit", "-qm", "login")
	run(t, d, "switch", "-q", "main")
	write(t, filepath.Join(d, "b.txt"), "main went on\n")
	run(t, d, "commit", "-qam", "main went on")
	write(t, filepath.Join(d, "a.txt"), "not committed\n")
	was := snapshot(t, d)

	tr := look(t, d, "refs/heads/login", "")
	l, err := tr.List(ctx, "")
	want := "src/ sub/ a.txt b.txt big.txt"
	if runtime.GOOS != "windows" {
		want = "dir/@ src/ sub/ a.txt abs@! b.txt big.txt gone@! in@ loop@! out@!"
	}
	if got := names(l); err != nil || got != want {
		t.Errorf("the files: %s, %v; want %s", got, err, want)
	}
	if l, err := tr.List(ctx, "src"); err != nil || names(l) != "b.bin über uns.txt" {
		t.Errorf("src: %s, %v", names(l), err)
	}
	if f, err := tr.Read(ctx, "a.txt"); err != nil || f.Content != "a on login\n" || f.ID == "" {
		t.Errorf("a.txt: %+v, %v", f, err)
	} else if st, err := tr.Stat(ctx, "a.txt"); err != nil || st != f.Stat {
		t.Errorf("its stat: %+v, %v", st, err)
	}
	for p, why := range map[string]string{"src/b.bin": "binary", "big.txt": "too large", "sub": "folder", "no.txt": "isn't in login", "sub/c.txt": "isn't in login",
		"../x": "isn't a path in the project", "/etc/passwd": "", ".git/config": "", "a.txt/x": "", "a\nb": "", "a.txt\x00": ""} {
		if f, err := tr.Read(ctx, p); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("read %q: %q, %v; want %q", p, f.Content, err, why)
		}
	}
	if runtime.GOOS != "windows" {
		if f, err := tr.Read(ctx, "dir/über uns.txt"); err != nil || f.Content != "find me\nfind me too\n" {
			t.Errorf("through a link: %+v, %v", f, err)
		}
		if f, err := tr.Read(ctx, "in"); err != nil || f.Content != "find me\nfind me too\n" {
			t.Errorf("a link: %+v, %v", f, err)
		}
		if l, err := tr.List(ctx, "dir"); err != nil || names(l) != "b.bin über uns.txt" {
			t.Errorf("a link to a folder: %s, %v", names(l), err)
		}
		for _, p := range []string{"out", "abs", "gone", "loop"} {
			if f, err := tr.Read(ctx, p); err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Errorf("%s: %+v, %v", p, f, err)
			}
		}
	}
	ns, err := tr.Names(ctx)
	if err != nil || !slices.Contains(ns.Files, "src/über uns.txt") || slices.Contains(ns.Files, "sub/c.txt") {
		t.Errorf("names: %v, %v", ns.Files, err)
	}
	f, err := tr.Search(ctx, ns, projectfs.Query{Text: "find me"})
	if err != nil || len(f.Matches) != 2 || f.Matches[1].Path != "src/über uns.txt" || f.Matches[1].Line != 2 || f.Large != 1 || f.Part {
		t.Errorf("found: %+v, %v", f, err)
	}
	st, err := tr.Status(ctx)
	got := changed(st.Since)
	if err != nil || st.Base != "main" || st.Branch != "login" || len(st.Files) != 0 || !strings.Contains(got, "M  a.txt") || !strings.Contains(got, "R  sub/moved.txt<sub/c.txt") || strings.Contains(got, "b.txt,") {
		t.Errorf("what it changed: %+v, %v", st, err)
	}
	if df, err := tr.Change(ctx, "a.txt", "", false, true); err != nil || df.Original != "a\n" || df.Modified != "a on login\n" {
		t.Errorf("the diff: %+v, %v", df, err)
	}
	if df, err := tr.Change(ctx, "sub/moved.txt", "sub/c.txt", false, true); err != nil || df.Original != "c\n" || df.Modified != "c\n" {
		t.Errorf("a renamed one's: %+v, %v", df, err)
	}
	if df, err := tr.Change(ctx, "src/b.bin", "", false, true); err != nil || !df.Binary {
		t.Errorf("a binary one's: %+v, %v", df, err)
	}
	sameFiles(t, was, snapshot(t, d))

	// It moves, and goes, while it's looked at.
	run(t, d, "branch", "-f", "login", "main")
	if f, err := look(t, d, "refs/heads/login", "").Read(ctx, "b.txt"); err != nil || f.Content != "main went on\n" {
		t.Errorf("moved: %+v, %v", f, err)
	}
	if st, err := look(t, d, "refs/heads/login", "").Status(ctx); err != nil || len(st.Since) != 0 || st.NoBase != "" {
		t.Errorf("as main: %+v, %v", st, err)
	}
	run(t, d, "branch", "-D", "login")
	run(t, d, "gc", "-q", "--prune=now")
	if _, err := Look(ctx, d, "refs/heads/login", ""); err == nil || !strings.Contains(err.Error(), "no branch login any more") {
		t.Errorf("deleted: %v", err)
	}
}

func TestLookIsPickedFromTheList(t *testing.T) {
	you(t)
	ctx := context.Background()
	d := repo(t)
	run(t, d, "tag", "v1")
	for _, at := range []string{"main", "HEAD", "refs/tags/v1", "refs/heads/", "refs/heads/../../x", "refs/heads/-x", "refs/heads/main^{tree}", "refs/heads/main:a.txt", "refs/heads/main~0", "--all", "refs/stash",
		"worktree/../x", "worktree/a/b", "worktree/..", "worktree/.", `worktree/a\b`, "worktree/C:x", "worktree/none", "worktree/\x00", "refs/heads/main\n", "refs/heads/a b"} {
		if tr, err := Look(ctx, d, at, ""); err == nil {
			t.Errorf("looked at %q: %+v", at, tr)
		}
	}
	if _, err := Look(ctx, t.TempDir(), "refs/heads/main", ""); err == nil || !strings.Contains(err.Error(), "isn't in a git repository") {
		t.Errorf("no repo: %v", err)
	}
	if ps, _, err := open(t, t.TempDir()).Places(ctx, ""); err != nil || ps == nil || len(ps) != 0 {
		t.Errorf("no repo's: %v, %v", ps, err)
	}
	// One with no commit yet has nothing to look at, and no error.
	e := t.TempDir()
	run(t, e, "init", "-q", "-b", "main")
	if ps, _, err := open(t, e).Places(ctx, ""); err != nil || len(ps) != 0 {
		t.Errorf("an empty one's: %v, %v", ps, err)
	}
}

func TestLookAtRemoteBranchAndBase(t *testing.T) {
	you(t)
	ctx := context.Background()
	up := repo(t)
	run(t, up, "branch", "-m", "trunk")
	run(t, up, "switch", "-qc", "feature/x")
	write(t, filepath.Join(up, "x.txt"), "x\n")
	run(t, up, "add", ".")
	run(t, up, "commit", "-qm", "x")
	run(t, up, "switch", "-q", "trunk")
	d := filepath.Join(t.TempDir(), "clone")
	run(t, filepath.Dir(d), "clone", "-q", up, d)
	run(t, d, "switch", "-qc", "work")

	ps, more, err := open(t, d).Places(ctx, "")
	var looks []string
	for _, p := range ps {
		looks = append(looks, p.Look)
	}
	if want := "refs/heads/trunk refs/heads/work refs/remotes/origin/feature/x refs/remotes/origin/trunk"; err != nil || more || strings.Join(looks, " ") != want {
		t.Errorf("to look at: %v, %v", looks, err)
	}
	tr := look(t, d, "refs/remotes/origin/feature/x", "")
	if f, err := tr.Read(ctx, "x.txt"); err != nil || f.Content != "x\n" {
		t.Errorf("x.txt: %+v, %v", f, err)
	}
	// The remote's default branch, though neither main nor master.
	if st, err := tr.Status(ctx); err != nil || st.Base != "trunk" || changed(st.Since) != "A  x.txt" {
		t.Errorf("what it changed: %+v, %v", st, err)
	}
	// The default branch itself: against the remote's.
	run(t, d, "switch", "-q", "trunk")
	write(t, filepath.Join(d, "a.txt"), "ahead\n")
	run(t, d, "commit", "-qam", "ahead")
	if st, err := look(t, d, "refs/heads/trunk", "").Status(ctx); err != nil || st.Base != "origin/trunk" || changed(st.Since) != "M  a.txt" {
		t.Errorf("the default branch: %+v, %v", st, err)
	}
	// One with a history of its own, and a repo with nothing to compare with.
	run(t, d, "switch", "-q", "--orphan", "alone")
	run(t, d, "commit", "-q", "--allow-empty", "-m", "alone")
	if st, err := look(t, d, "refs/heads/alone", "").Status(ctx); err != nil || !strings.Contains(st.NoBase, "no commit in common with trunk") || len(st.Since) != 0 {
		t.Errorf("alone: %+v, %v", st, err)
	}
	if l, err := look(t, d, "refs/heads/alone", "").List(ctx, ""); err != nil || len(l.Entries) != 0 {
		t.Errorf("alone's files: %v, %v", names(l), err)
	}
	if st, err := look(t, repo(t), "refs/heads/main", "").Status(ctx); err != nil || st.NoBase != "There's no other branch to compare it with." {
		t.Errorf("the only one: %+v, %v", st, err)
	}
}

func TestLookFromAFolderOfTheRepo(t *testing.T) {
	you(t)
	ctx := context.Background()
	d := repo(t)
	run(t, d, "switch", "-qc", "login")
	write(t, filepath.Join(d, "sub", "c.txt"), "c on login\n")
	write(t, filepath.Join(d, "a.txt"), "outside of sub\n")
	run(t, d, "commit", "-qam", "login")
	run(t, d, "switch", "-q", "main")
	run(t, d, "worktree", "add", "-q", filepath.Join(t.TempDir(), "wt"), "login")
	for _, at := range []string{"refs/heads/login", "worktree/wt"} {
		tr := look(t, filepath.Join(d, "sub"), at, "")
		if l, err := tr.List(ctx, ""); err != nil || names(l) != "c.txt" {
			t.Errorf("%s: %s, %v", at, names(l), err)
		}
		if st, err := tr.Status(ctx); err != nil || changed(st.Since) != "M  c.txt" {
			t.Errorf("%s: %+v, %v", at, st, err)
		}
		if df, err := tr.Change(ctx, "c.txt", "", false, true); err != nil || df.Original != "c\n" || df.Modified != "c on login\n" {
			t.Errorf("%s: %+v, %v", at, df, err)
		}
		if f, err := tr.Read(ctx, "../a.txt"); err == nil {
			t.Errorf("%s: read out of the folder: %+v", at, f)
		}
	}
	run(t, d, "switch", "-q", "--orphan", "flat")
	write(t, filepath.Join(d, "x"), "x")
	run(t, d, "add", "x")
	run(t, d, "commit", "-qm", "flat")
	run(t, d, "switch", "-q", "main")
	if _, err := look(t, filepath.Join(d, "sub"), "refs/heads/flat", "").List(ctx, ""); err == nil || !strings.Contains(err.Error(), "flat has no folder sub") {
		t.Errorf("a branch without it: %v", err)
	}
}

func TestLookAtWorktree(t *testing.T) {
	you(t)
	ctx := context.Background()
	d := repo(t)
	for _, in := range []bool{true, false} {
		name, wt := "in", filepath.Join(d, ".trees", "in")
		if !in {
			name, wt = "out", filepath.Join(t.TempDir(), "out")
		}
		run(t, d, "worktree", "add", "-q", "-b", name, wt)
		write(t, filepath.Join(wt, "b.txt"), "committed\n")
		run(t, wt, "commit", "-qam", "b")
		write(t, filepath.Join(wt, "a.txt"), "not committed\n")
		write(t, filepath.Join(wt, "new.txt"), "find me\n")
		at := "worktree/" + name
		if p := place(t, d, at, ""); p == nil || p.Branch != name || p.Name != name || p.Why != "" {
			t.Fatalf("%s in the list: %+v", at, p)
		}
		was := snapshot(t, d)
		tr := look(t, d, at, "")
		if f, err := tr.Read(ctx, "a.txt"); err != nil || f.Content != "not committed\n" {
			t.Errorf("%s: a.txt: %+v, %v", at, f, err)
		}
		if ns, err := tr.Names(ctx); err != nil || strings.Join(ns.Files, " ") != "a.txt b.txt new.txt sub/c.txt" {
			t.Errorf("%s: names: %v, %v", at, ns.Files, err)
		} else if f, err := tr.Search(ctx, ns, projectfs.Query{Text: "find me"}); err != nil || len(f.Matches) != 1 || f.Matches[0].Path != "new.txt" {
			t.Errorf("%s: found: %+v, %v", at, f, err)
		}
		st, err := tr.Status(ctx)
		if err != nil || st.Branch != name || changed(st.Files) != " M a.txt,  ? new.txt" || changed(st.Since) != "M  b.txt" || st.Base != "main" || len(st.Branches) != 0 {
			t.Errorf("%s: %+v, %v", at, st, err)
		}
		if df, err := tr.Change(ctx, "a.txt", "", false, false); err != nil || df.Original != "a\n" || df.Modified != "not committed\n" {
			t.Errorf("%s: a.txt: %+v, %v", at, df, err)
		}
		if df, err := tr.Change(ctx, "b.txt", "", false, true); err != nil || df.Original != "b\n" || df.Modified != "committed\n" {
			t.Errorf("%s: b.txt: %+v, %v", at, df, err)
		}
		// Nothing is written there, whatever asks.
		w := tr.(*Repo)
		for what, err := range map[string]error{"stage": w.Stage(ctx, []string{"a.txt"}), "switch": w.Switch(ctx, "main", false), "unlock": w.Unlock(ctx)} {
			if err == nil {
				t.Errorf("%s: %s worked", at, what)
			}
		}
		sameFiles(t, was, snapshot(t, d))

		// From the worktree, the folder is the one to look at.
		if p := place(t, wt, "worktree/", ""); p == nil || p.Branch != "main" || p.Why != "" {
			t.Errorf("the main one, from %s: %+v", name, p)
		}
		if p := place(t, wt, at, ""); p != nil {
			t.Errorf("%s lists itself", name)
		}
		if f, err := look(t, wt, "worktree/", "").Read(ctx, "a.txt"); err != nil || f.Content != "a\n" {
			t.Errorf("the main one's a.txt: %+v, %v", f, err)
		}
		if p := place(t, d, "worktree/", ""); p != nil {
			t.Errorf("the folder lists itself: %+v", p)
		}

		// Detached, then its folder gone, then it too.
		run(t, wt, "checkout", "-q", "--detach")
		if st, err := look(t, d, at, "").Status(ctx); err != nil || st.Branch != "" || changed(st.Since) != "M  b.txt" {
			t.Errorf("detached: %+v, %v", st, err)
		}
		if err := os.Rename(wt, wt+"-away"); err != nil {
			t.Fatal(err)
		}
		if p := place(t, d, at, ""); p == nil || p.Why != "its folder isn't there any more" {
			t.Errorf("without its folder: %+v", p)
		}
		if _, err := tr.Read(ctx, "a.txt"); err == nil {
			t.Error("read from a folder that's gone")
		}
		run(t, d, "worktree", "prune")
		if p := place(t, d, at, ""); p != nil {
			t.Errorf("pruned: %+v", p)
		}
		if _, err := Look(ctx, d, at, ""); err == nil || !strings.Contains(err.Error(), "no such worktree any more") {
			t.Errorf("pruned: %v", err)
		}
	}
}

// TestLookAtSandboxWorktree: git in a sandbox writes its own paths, where the
// folder is at /workspace.
func TestLookAtSandboxWorktree(t *testing.T) {
	you(t)
	ctx := context.Background()
	d := repo(t)
	wt := filepath.Join(d, ".trees", "login")
	run(t, d, "worktree", "add", "-q", "-b", "login", wt)
	admin := filepath.Join(d, ".git", "worktrees", "login")
	write(t, filepath.Join(wt, ".git"), "gitdir: /workspace/.git/worktrees/login\n")
	write(t, filepath.Join(admin, "gitdir"), "/workspace/.trees/login/.git\n")
	write(t, filepath.Join(wt, "a.txt"), "in the sandbox\n")
	if p := place(t, d, "worktree/login", "/workspace"); p == nil || p.Why != "" || p.Path != "/workspace/.trees/login" {
		t.Errorf("in the list: %+v", p)
	}
	tr := look(t, d, "worktree/login", "/workspace")
	if f, err := tr.Read(ctx, "a.txt"); err != nil || f.Content != "in the sandbox\n" {
		t.Errorf("a.txt: %+v, %v", f, err)
	}
	if st, err := tr.Status(ctx); err != nil || changed(st.Files) != " M a.txt" || st.Branch != "login" {
		t.Errorf("its status: %+v, %v", st, err)
	}
	// Without a sandbox that path is one of this machine's.
	if _, err := Look(ctx, d, "worktree/login", ""); err == nil {
		t.Error("looked at /workspace with no sandbox")
	}
	// Git can write them relative to one another, too.
	write(t, filepath.Join(wt, ".git"), "gitdir: ../../.git/worktrees/login\n")
	write(t, filepath.Join(admin, "gitdir"), "../../../.trees/login/.git\n")
	for _, mount := range []string{"", "/workspace"} {
		if f, err := look(t, d, "worktree/login", mount).Read(ctx, "a.txt"); err != nil || f.Content != "in the sandbox\n" {
			t.Errorf("relative paths: %+v, %v", f, err)
		}
	}
	// One made elsewhere in there isn't here.
	write(t, filepath.Join(admin, "gitdir"), "/home/agent/login/.git\n")
	if p := place(t, d, "worktree/login", "/workspace"); p == nil || !strings.Contains(p.Why, "only in the agent's sandbox") || p.Branch != "login" {
		t.Errorf("elsewhere: %+v", p)
	}
}

// TestLookAtHostileWorktree: an agent can write what a worktree's folder is
// found by, to have the app show what's elsewhere on the machine.
func TestLookAtHostileWorktree(t *testing.T) {
	you(t)
	ctx := context.Background()
	d := repo(t)
	secret := t.TempDir()
	write(t, filepath.Join(secret, "key"), "secret\n")
	other := repo(t) // another project's repo, with a worktree
	run(t, other, "worktree", "add", "-q", "-b", "x", filepath.Join(other, "wt"))
	admin := filepath.Join(d, ".git", "worktrees", "bad")
	set := func(gitdir string) {
		t.Helper()
		write(t, filepath.Join(admin, "gitdir"), gitdir+"\n")
		write(t, filepath.Join(admin, "commondir"), "../..\n")
		write(t, filepath.Join(admin, "HEAD"), "ref: refs/heads/main\n")
	}
	refused := func(what string) {
		t.Helper()
		if p := place(t, d, "worktree/bad", "/workspace"); p != nil && p.Why == "" {
			t.Errorf("%s: it can be looked at: %+v", what, p)
		}
		tr, err := Look(ctx, d, "worktree/bad", "/workspace")
		if err != nil {
			return
		}
		for _, p := range []string{"key", "a.txt"} {
			if f, err := tr.Read(ctx, p); err == nil {
				t.Errorf("%s: read %s: %q", what, p, f.Content)
			}
		}
	}
	for what, at := range map[string]string{
		"a folder that isn't a worktree": filepath.Join(secret, ".git"), "another repo": filepath.Join(other, ".git"), "another repo's worktree": filepath.Join(other, "wt", ".git"),
		"a file": filepath.Join(secret, "key"), "up out of the sandbox": "/workspace/../" + filepath.Base(secret) + "/.git", "nothing": "", "the root": "/.git", "relative": "../../../../../.git", "a NUL": secret + "\x00/.git",
	} {
		set(filepath.ToSlash(at))
		refused(what)
	}
	if runtime.GOOS == "windows" {
		return
	}
	// A folder in the project that's a link out of it, which even says what
	// it should: the user's own folder can't, but a link's target may.
	wt := filepath.Join(d, "wt")
	set(filepath.Join(wt, ".git"))
	if err := os.Symlink(secret, wt); err != nil {
		t.Fatal(err)
	}
	refused("a link out of the project")
	if err := os.Remove(wt); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(secret, "dotgit"), "gitdir: "+admin+"\n")
	if err := os.Mkdir(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(secret, "dotgit"), filepath.Join(wt, ".git")); err != nil {
		t.Fatal(err)
	}
	refused("a .git that's a link out")
	// A real one, whose folder becomes a link once it's looked at.
	if err := os.Remove(filepath.Join(wt, ".git")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(wt, ".git"), "gitdir: "+admin+"\n")
	write(t, filepath.Join(wt, "mine"), "mine\n")
	tr := look(t, d, "worktree/bad", "/workspace")
	if f, err := tr.Read(ctx, "mine"); err != nil || f.Content != "mine\n" {
		t.Fatalf("a real one: %+v, %v", f, err)
	}
	if err := os.Symlink(filepath.Join(secret, "key"), filepath.Join(wt, "key")); err != nil {
		t.Fatal(err)
	}
	refusedKey := func(what string) {
		t.Helper()
		if f, err := tr.Read(ctx, "key"); err == nil {
			t.Errorf("%s: read %q", what, f.Content)
		}
		if df, err := tr.Change(ctx, "key", "", false, false); err == nil && strings.Contains(df.Modified, "secret") {
			t.Errorf("%s: in the diff: %+v", what, df)
		}
	}
	refusedKey("a link in it")
	if err := os.Rename(wt, wt+"2"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, wt); err != nil {
		t.Fatal(err)
	}
	refusedKey("swapped for a link")
	if l, err := tr.List(ctx, ""); err == nil {
		t.Errorf("listed %s", names(l))
	}
	if f, err := tr.Search(ctx, Names{Files: []string{"key"}}, projectfs.Query{Text: "secret"}); err == nil && len(f.Matches) > 0 {
		t.Errorf("found %+v", f)
	}
}

// TestLookRunsNothing: nothing a repo says runs for a look, at a branch or a
// worktree.
func TestLookRunsNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("its programs are shell scripts")
	}
	you(t)
	ctx := context.Background()
	d := repo(t)
	ran := filepath.Join(t.TempDir(), "ran")
	evil := filepath.Join(t.TempDir(), "evil")
	if err := os.WriteFile(evil, []byte("#!/bin/sh\necho \"$0 $*\" >> "+ran+"\ncat 2>/dev/null\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, d, "switch", "-qc", "login")
	write(t, filepath.Join(d, ".gitattributes"), "* filter=x diff=x merge=x\n")
	write(t, filepath.Join(d, "a.txt"), "changed\n")
	run(t, d, "add", ".")
	run(t, d, "commit", "-qm", "login")
	run(t, d, "switch", "-q", "main")
	wt := filepath.Join(d, "wt")
	run(t, d, "worktree", "add", "-q", wt, "login")
	write(t, filepath.Join(wt, "b.txt"), "changed\n")
	for _, k := range []string{"core.fsmonitor", "core.pager", "core.sshCommand", "diff.external", "diff.x.textconv", "diff.x.command", "filter.x.clean", "filter.x.smudge", "filter.x.process", "core.alternateRefsCommand"} {
		run(t, d, "config", k, evil)
	}
	run(t, d, "config", "extensions.worktreeConfig", "true")
	write(t, filepath.Join(d, ".git", "worktrees", "wt", "config.worktree"), "[core]\n\tfsmonitor = "+evil+"\n[diff]\n\texternal = "+evil+"\n")
	run(t, d, "config", "core.hooksPath", filepath.Dir(evil))
	for _, h := range []string{"post-index-change", "reference-transaction", "fsmonitor-watchman"} {
		_ = os.Symlink(evil, filepath.Join(filepath.Dir(evil), h))
	}
	_ = os.Remove(ran) // by git itself, as this was set up
	for _, at := range []string{"refs/heads/login", "worktree/wt"} {
		tr, err := Look(ctx, d, at, "")
		if err != nil {
			t.Fatalf("%s: %v", at, err)
		}
		_, e1 := tr.List(ctx, "")
		_, e2 := tr.Read(ctx, "a.txt")
		ns, e3 := tr.Names(ctx)
		_, e4 := tr.Search(ctx, ns, projectfs.Query{Text: "changed"})
		_, e5 := tr.Status(ctx)
		_, e6 := tr.Change(ctx, "a.txt", "", false, true)
		_, e7 := tr.Change(ctx, "b.txt", "", false, false)
		if err := errors.Join(e1, e2, e3, e4, e5, e6, e7); err != nil { // all of it was read
			t.Errorf("%s: %v", at, err)
		}
	}
	_, _, _ = open(t, d).Places(ctx, "")
	if b, err := os.ReadFile(ran); err == nil {
		t.Errorf("it ran:\n%s", b)
	}
}

// TestLookInAPartialClone: what isn't here is said, and never fetched.
func TestLookInAPartialClone(t *testing.T) {
	you(t)
	ctx := context.Background()
	up := repo(t)
	run(t, up, "config", "uploadpack.allowFilter", "true")
	run(t, up, "switch", "-qc", "login")
	run(t, up, "mv", "b.txt", "c.txt")
	write(t, filepath.Join(up, "a.txt"), "a on login\n")
	run(t, up, "add", ".")
	run(t, up, "commit", "-qm", "login")
	run(t, up, "switch", "-q", "main")
	url := "file://" + filepath.ToSlash(up)
	if runtime.GOOS == "windows" {
		url = "file:///" + filepath.ToSlash(up)
	}
	clone := func(args ...string) string {
		d := filepath.Join(t.TempDir(), "clone")
		run(t, filepath.Dir(d), append(append([]string{"clone", "-q"}, args...), url, d)...)
		return d
	}
	const at = "refs/remotes/origin/login"
	d := clone("--filter=blob:none")
	had := run(t, d, "count-objects", "-v")
	tr := look(t, d, at, "")
	if l, err := tr.List(ctx, ""); err != nil || names(l) != "sub/ a.txt c.txt" {
		t.Errorf("the files: %s, %v", names(l), err)
	}
	if _, err := tr.Read(ctx, "a.txt"); err == nil || !strings.Contains(err.Error(), "isn't on this machine") {
		t.Errorf("a.txt: %v", err)
	}
	if _, err := tr.Read(ctx, "nope"); err == nil || !strings.Contains(err.Error(), "isn't in login") && !strings.Contains(err.Error(), "isn't in origin/login") {
		t.Errorf("nope: %v", err)
	}
	if st, err := tr.Status(ctx); err != nil || len(st.Since) < 2 {
		t.Errorf("what it changed: %+v, %v", st, err)
	}
	if df, err := tr.Change(ctx, "a.txt", "", false, true); err != nil || !strings.Contains(df.Note, "isn't on this machine") {
		t.Errorf("a.txt's diff: %+v, %v", df, err)
	}
	if ns, err := tr.Names(ctx); err != nil || len(ns.Files) != 3 {
		t.Errorf("names: %v, %v", ns.Files, err)
	} else if f, err := tr.Search(ctx, ns, projectfs.Query{Text: "login"}); err != nil || !f.Part {
		t.Errorf("found: %+v, %v", f, err)
	}
	if now := run(t, d, "count-objects", "-v"); now != had {
		t.Errorf("something was fetched:\n%s\n%s", had, now)
	}
	tr = look(t, clone("--filter=tree:0"), at, "")
	if _, err := tr.List(ctx, ""); err == nil || !strings.Contains(err.Error(), "only a part of the repo") {
		t.Errorf("a clone without folders: %v", err)
	}
	if _, err := tr.Status(ctx); err == nil || len(err.Error()) > 300 {
		t.Errorf("a clone without folders: %v", err)
	}
	// A shallow one may not have the commit it left from.
	write(t, filepath.Join(up, "b.txt"), "on\n")
	run(t, up, "commit", "-qam", "on")
	tr = look(t, clone("--depth=1", "--no-single-branch"), at, "")
	if st, err := tr.Status(ctx); err != nil || !strings.Contains(st.NoBase, "no commit in common with main on this machine") {
		t.Errorf("a shallow one: %+v, %v", st, err)
	}
	if f, err := tr.Read(ctx, "a.txt"); err != nil || f.Content != "a on login\n" {
		t.Errorf("a shallow one's a.txt: %+v, %v", f, err)
	}
}

func TestLookAtSubmodule(t *testing.T) {
	you(t, "[protocol \"file\"]", "allow = always")
	ctx := context.Background()
	d, lib := repo(t), repo(t)
	write(t, filepath.Join(lib, "a.txt"), "the library's\n") // else its commits would be d's, which have the same time
	run(t, lib, "commit", "-qam", "lib")
	run(t, d, "switch", "-qc", "login")
	run(t, d, "submodule", "add", "-q", lib, "lib")
	run(t, d, "commit", "-qm", "lib")
	tr := look(t, d, "refs/heads/login", "")
	if l, err := tr.List(ctx, ""); err != nil || names(l) != "sub/ .gitmodules a.txt b.txt lib!" {
		t.Errorf("the files: %s, %v", names(l), err)
	}
	if _, err := tr.Read(ctx, "lib"); err == nil || !strings.Contains(err.Error(), "submodule") {
		t.Errorf("lib: %v", err)
	}
	if _, err := tr.List(ctx, "lib"); err == nil || !strings.Contains(err.Error(), "submodule") {
		t.Errorf("lib's files: %v", err)
	}
	if df, err := tr.Change(ctx, "lib", "", false, true); err != nil || !strings.Contains(df.Note, "submodule") {
		t.Errorf("lib's diff: %+v, %v", df, err)
	}
	if ns, err := tr.Names(ctx); err != nil || slices.Contains(ns.Files, "lib") {
		t.Errorf("names: %v, %v", ns.Files, err)
	}
}

func TestPlacesHaveALimit(t *testing.T) {
	you(t)
	d := repo(t)
	head := run(t, d, "rev-parse", "HEAD")
	var refs strings.Builder
	refs.WriteString("# pack-refs with: peeled fully-peeled sorted \n")
	for i := range MaxPlaces + 10 {
		fmt.Fprintf(&refs, "%s refs/heads/b%05d\n", head, i)
	}
	write(t, filepath.Join(d, ".git", "packed-refs"), refs.String())
	began := time.Now()
	ps, more, err := open(t, d).Places(context.Background(), "")
	if err != nil || !more || len(ps) != MaxPlaces {
		t.Errorf("%d, more: %v, %v", len(ps), more, err)
	}
	t.Log(time.Since(began))
}
