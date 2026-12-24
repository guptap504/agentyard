package vcs

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// states are the repos a pane may find itself on. Each starts as repo().
var states = []struct {
	name string
	make func(t *testing.T, d string) string // "" d, else the folder to open
}{
	{"plain", func(t *testing.T, d string) string { return "" }},
	{"detached", func(t *testing.T, d string) string { run(t, d, "checkout", "-q", "--detach"); return "" }},
	{"merge", func(t *testing.T, d string) string { clash(t, d); fails(d, "merge", "other"); return "" }},
	{"merge resolved", func(t *testing.T, d string) string {
		clash(t, d)
		fails(d, "merge", "other")
		write(t, filepath.Join(d, "a.txt"), "both\n")
		run(t, d, "add", "a.txt")
		return ""
	}},
	{"rebase", func(t *testing.T, d string) string { clash(t, d); fails(d, "rebase", "other"); return "" }},
	{"cherry-pick", func(t *testing.T, d string) string { clash(t, d); fails(d, "cherry-pick", "other"); return "" }},
	{"revert", func(t *testing.T, d string) string {
		clash(t, d)
		write(t, filepath.Join(d, "a.txt"), "again\n")
		run(t, d, "commit", "-qam", "again")
		fails(d, "revert", "--no-edit", "HEAD~1")
		return ""
	}},
	{"bisect", func(t *testing.T, d string) string {
		for _, s := range []string{"1", "2", "3", "4"} {
			write(t, filepath.Join(d, "b.txt"), s)
			run(t, d, "commit", "-qam", s)
		}
		run(t, d, "bisect", "start", "HEAD", "HEAD~4")
		return ""
	}},
	{"deleted by them", func(t *testing.T, d string) string {
		run(t, d, "checkout", "-qb", "other")
		run(t, d, "rm", "-q", "a.txt")
		run(t, d, "commit", "-qm", "gone")
		run(t, d, "checkout", "-q", "main")
		write(t, filepath.Join(d, "a.txt"), "mine\n")
		run(t, d, "commit", "-qam", "mine")
		fails(d, "merge", "other")
		return ""
	}},
	{"file against folder", func(t *testing.T, d string) string {
		run(t, d, "checkout", "-qb", "other")
		write(t, filepath.Join(d, "x", "in"), "folder\n")
		run(t, d, "add", ".")
		run(t, d, "commit", "-qm", "folder")
		run(t, d, "checkout", "-q", "main")
		write(t, filepath.Join(d, "x"), "file\n")
		run(t, d, "add", ".")
		run(t, d, "commit", "-qm", "file")
		fails(d, "merge", "other")
		return ""
	}},
	{"worktree", func(t *testing.T, d string) string {
		w := filepath.Join(t.TempDir(), "wt")
		run(t, d, "worktree", "add", "-q", "-b", "wt", w)
		return w
	}},
	{"shallow", func(t *testing.T, d string) string {
		write(t, filepath.Join(d, "b.txt"), "2\n")
		run(t, d, "commit", "-qam", "2")
		w := filepath.Join(t.TempDir(), "s")
		run(t, d, "clone", "-q", "--depth=1", "file://"+d, w)
		return w
	}},
	{"sparse", func(t *testing.T, d string) string {
		write(t, filepath.Join(d, "out", "o.txt"), "o\n")
		run(t, d, "add", ".")
		run(t, d, "commit", "-qm", "out")
		run(t, d, "sparse-checkout", "set", "sub")
		return ""
	}},
	{"stash and intent to add", func(t *testing.T, d string) string {
		write(t, filepath.Join(d, "a.txt"), "stashed\n")
		run(t, d, "stash", "-q")
		write(t, filepath.Join(d, "ita"), "ita\n")
		run(t, d, "add", "-N", "ita")
		return ""
	}},
	{"assume unchanged", func(t *testing.T, d string) string {
		run(t, d, "update-index", "--skip-worktree", "a.txt")
		run(t, d, "update-index", "--assume-unchanged", "sub/c.txt")
		write(t, filepath.Join(d, "a.txt"), "local only\n")
		write(t, filepath.Join(d, "sub", "c.txt"), "local only 2\n")
		return ""
	}},
}

// clash makes main and other change a.txt, main checked out.
func clash(t *testing.T, d string) {
	run(t, d, "checkout", "-qb", "other")
	write(t, filepath.Join(d, "a.txt"), "theirs\n")
	run(t, d, "commit", "-qam", "theirs")
	run(t, d, "checkout", "-q", "main")
	write(t, filepath.Join(d, "a.txt"), "ours\n")
	run(t, d, "commit", "-qam", "ours")
}

func fails(d string, args ...string) {
	_ = exec.Command("git", append([]string{"-C", d}, args...)...).Run()
}

// contents are the files below d, git's own left out.
func contents(d string) map[string]string {
	m := map[string]string{}
	_ = filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
		if err == nil && e.Name() == ".git" {
			if e.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if err == nil && e.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(d, p)
			m[filepath.ToSlash(rel)] = string(b)
		}
		return nil
	})
	return m
}

// Whatever state the repo is in, no write loses what a file held: it's in a
// file still, or in the repo. Only a discard may, of the file it was asked
// about. And one that fails says why, and leaves the operation under way.
func TestEveryWriteInEveryState(t *testing.T) {
	all := os.Getenv("AGENTYARD_GIT_STATES") != "" // else a tenth of them: each is a second
	you(t)
	ctx := t.Context()
	writes := []struct {
		name string
		may  string // the file it may lose
		do   func(r *Repo, st Status) error
	}{
		{"stage all", "", func(r *Repo, st Status) error { return r.Stage(ctx, paths(st)) }},
		{"unstage all", "", func(r *Repo, st Status) error { return r.Unstage(ctx, paths(st)) }},
		{"commit", "", func(r *Repo, st Status) error { return r.Commit(ctx, "m", false) }},
		{"amend", "", func(r *Repo, st Status) error { return r.Commit(ctx, "m", true) }},
		{"switch to other", "", func(r *Repo, st Status) error { return r.Switch(ctx, "target", false) }},
		{"new branch", "", func(r *Repo, st Status) error { return r.Switch(ctx, "fresh", true) }},
		{"discard edited", "sub/c.txt", func(r *Repo, st Status) error { return r.Discard(ctx, []string{"sub/c.txt"}) }},
		{"discard a.txt", "a.txt", func(r *Repo, st Status) error { return r.Discard(ctx, []string{"a.txt"}) }},
		{"pull", "", func(r *Repo, st Status) error { return r.Pull(ctx) }},
		{"push", "", func(r *Repo, st Status) error { return r.Push(ctx) }},
	}
	for i, s := range states {
		for j, w := range writes {
			if !all && (i+j)%16 != 0 {
				continue
			}
			t.Run(s.name+"/"+w.name, func(t *testing.T) {
				d := repo(t)
				// A branch with files where the user has ones git doesn't know.
				run(t, d, "checkout", "-qb", "target")
				write(t, filepath.Join(d, "new.txt"), "target's\n")
				write(t, filepath.Join(d, ".env"), "target's\n")
				run(t, d, "add", ".")
				run(t, d, "commit", "-qm", "target")
				run(t, d, "checkout", "-q", "main")
				write(t, filepath.Join(d, ".git", "info", "exclude"), ".env\n")
				if in := s.make(t, d); in != "" {
					if s.name != "worktree" {
						run(t, in, "fetch", "-q", "origin", "target:target")
					}
					d = in
				}
				write(t, filepath.Join(d, "new.txt"), "yours\n")
				write(t, filepath.Join(d, ".env"), "yours\n")
				if s.name != "assume unchanged" {
					write(t, filepath.Join(d, "sub", "c.txt"), "edited\n")
				}
				r := open(t, d)
				st, err := r.Status(ctx)
				if err != nil {
					t.Fatal(err)
				}
				before := contents(d)
				err = w.do(r, st)
				if err != nil && strings.TrimSpace(err.Error()) == "" {
					t.Error("it failed without a word")
				}
				after := contents(d)
				held := map[string]bool{}
				for _, c := range after {
					held[c] = true
				}
				for p, c := range before {
					if after[p] == c || held[c] || p == w.may {
						continue
					}
					cmd := exec.Command("git", "-C", d, "hash-object", "--stdin")
					cmd.Stdin = strings.NewReader(c)
					id, _ := cmd.Output()
					if exec.Command("git", "-C", d, "cat-file", "-e", strings.TrimSpace(string(id))).Run() != nil {
						t.Errorf("%s is lost: it held %q (%v)", p, c, err)
					}
				}
				now, serr := r.Status(ctx)
				if serr != nil {
					t.Fatal(serr)
				}
				if err != nil && now.Op != st.Op {
					t.Errorf("it failed (%v), and ended the %s", err, st.Op)
				}
				t.Logf("op %q -> %q: %v", st.Op, now.Op, err)
			})
		}
	}
}

func paths(st Status) []string {
	var out []string
	for _, f := range st.Files {
		out = append(out, f.Path)
	}
	return out
}
