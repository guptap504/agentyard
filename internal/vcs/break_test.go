package vcs

// What broke the pane by hand, each as it was.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func text(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		return "(" + err.Error() + ")"
	}
	return string(b)
}

func has(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v, want one with %q", err, want)
	}
}

func nothing(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Error(err)
	}
}

// Git deletes what stands where it puts a file back. The user was asked
// about that file alone.
func TestDiscardDeletesNothingElse(t *testing.T) {
	you(t)
	ctx := context.Background()
	t.Run("a folder in a file's place", func(t *testing.T) {
		dir := repo(t)
		a, mine := filepath.Join(dir, "a.txt"), filepath.Join(dir, "a.txt", "mine")
		os.Remove(a)
		write(t, mine, "mine\n")
		r := open(t, dir)
		has(t, r.Discard(ctx, []string{"a.txt"}), "would be deleted")
		if got := text(t, mine); got != "mine\n" {
			t.Errorf("the untracked file: %q", got)
		}
		nothing(t, r.Discard(ctx, []string{"a.txt", "a.txt/mine"})) // all of them, as asked
		if got := text(t, a); got != "a\n" {
			t.Errorf("a.txt: %q", got)
		}
	})
	t.Run("a file in a folder's place", func(t *testing.T) {
		dir := repo(t)
		sub := filepath.Join(dir, "sub")
		os.RemoveAll(sub)
		write(t, sub, "mine\n")
		r := open(t, dir)
		has(t, r.Discard(ctx, []string{"sub/c.txt"}), "would be deleted")
		if got := text(t, sub); got != "mine\n" {
			t.Errorf("the untracked file: %q", got)
		}
		nothing(t, r.Discard(ctx, []string{"sub", "sub/c.txt"}))
		if got := text(t, filepath.Join(sub, "c.txt")); got != "c\n" {
			t.Errorf("sub/c.txt: %q", got)
		}
	})
	t.Run("an ignored file in a file's place", func(t *testing.T) {
		dir := repo(t)
		os.Remove(filepath.Join(dir, "a.txt"))
		write(t, filepath.Join(dir, ".git", "info", "exclude"), "secret\n")
		write(t, filepath.Join(dir, "a.txt", "secret"), "mine\n")
		has(t, open(t, dir).Discard(ctx, []string{"a.txt"}), "would be deleted")
	})
	t.Run("the same name in a folder of the project's name", func(t *testing.T) {
		dir := repo(t)
		write(t, filepath.Join(dir, "sub", "c.txt"), "changed\n")
		write(t, filepath.Join(dir, "sub", "sub", "c.txt"), "new\n")
		nothing(t, open(t, filepath.Join(dir, "sub")).Discard(ctx, []string{"c.txt", "sub/c.txt"}))
		if got := text(t, filepath.Join(dir, "sub", "c.txt")); got != "c\n" {
			t.Errorf("the tracked file: %q", got)
		}
	})
	t.Run("a repo of its own, and a submodule", func(t *testing.T) {
		dir := repo(t)
		in := filepath.Join(dir, "own")
		os.Mkdir(in, 0o755)
		run(t, in, "init", "-q")
		write(t, filepath.Join(in, "f"), "1\n")
		run(t, in, "add", ".")
		run(t, in, "commit", "-qm", "own")
		r := open(t, dir)
		has(t, r.Discard(ctx, []string{"own/"}), "repo of its own")
		nothing(t, r.Stage(ctx, []string{"own/"}))
		if d, err := r.Diff(ctx, "own", "", true); err != nil || !strings.Contains(d.Note, "submodule") {
			t.Errorf("its diff: %+v %v", d, err)
		}
		run(t, dir, "commit", "-qm", "own")
		write(t, filepath.Join(in, "f"), "2\n")
		has(t, r.Discard(ctx, []string{"own"}), "submodule")
	})
}

// The question said what's deleted, and git may have changed since.
func TestWritesGoByWhatWasSeen(t *testing.T) {
	you(t)
	ctx := context.Background()
	dir := repo(t)
	write(t, filepath.Join(dir, "a.txt"), "changed\n")
	r := open(t, dir)
	st, err := r.Status(ctx)
	nothing(t, err)
	r.Seen = &Seen{Discard: true}
	run(t, dir, "rm", "-q", "--cached", "a.txt")
	has(t, r.Discard(ctx, []string{"a.txt"}), "untracked now")
	if got := text(t, filepath.Join(dir, "a.txt")); got != "changed\n" {
		t.Errorf("a.txt: %q", got)
	}
	r.Seen.Untracked = []string{"a.txt"}
	nothing(t, r.Discard(ctx, []string{"a.txt"}))

	run(t, dir, "commit", "-qm", "another")
	r.Seen = &Seen{Head: st.Head}
	has(t, r.Commit(ctx, "amended", true), "another one now")
	r.Seen = &Seen{Branch: "main"}
	run(t, dir, "switch", "-qc", "other")
	has(t, r.Push(ctx), "no longer on main")
	run(t, dir, "remote", "add", "origin", "https://there.invalid/x")
	r.Seen = &Seen{Branch: "other", PushURL: "https://here.invalid/x"}
	has(t, r.Push(ctx), "another address")
}

// A branch's file isn't written over one that git ignores here.
func TestSwitchKeepsIgnoredFiles(t *testing.T) {
	you(t)
	dir := repo(t)
	run(t, dir, "switch", "-qc", "other")
	write(t, filepath.Join(dir, ".env"), "theirs\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-qm", "env")
	run(t, dir, "switch", "-q", "main")
	write(t, filepath.Join(dir, ".git", "info", "exclude"), ".env\n")
	write(t, filepath.Join(dir, ".env"), "mine\n")
	has(t, open(t, dir).Switch(context.Background(), "other", false), ".env")
	if got := text(t, filepath.Join(dir, ".env")); got != "mine\n" {
		t.Errorf(".env: %q", got)
	}
}

func TestUnstageWithNoCommits(t *testing.T) {
	you(t)
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	write(t, filepath.Join(dir, "f"), "1\n")
	run(t, dir, "add", ".")
	write(t, filepath.Join(dir, "f"), "2\n")
	nothing(t, open(t, dir).Unstage(context.Background(), []string{"f"}))
	if got := text(t, filepath.Join(dir, "f")); got != "2\n" {
		t.Errorf("f: %q", got)
	}
}

// A tag of a branch's name doesn't change the branch's.
func TestBranchWithATagsName(t *testing.T) {
	you(t)
	ctx := context.Background()
	dir := repo(t)
	run(t, dir, "branch", "v1")
	run(t, dir, "tag", "v1")
	r := open(t, dir)
	st, err := r.Status(ctx)
	if err != nil || !slices.Equal(st.Branches, []string{"main", "v1"}) {
		t.Fatalf("branches %q %v", st.Branches, err)
	}
	nothing(t, r.Switch(ctx, "v1", false))
}

func TestOddNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no such names there")
	}
	you(t)
	ctx := context.Background()
	dir := repo(t)
	names := []string{"new\nline", "quo\"te", "-dash", "--", `a\b`, " lead", "trail ", "*", ":(top)", "\x01"}
	for _, n := range names {
		write(t, filepath.Join(dir, n), "1\n")
	}
	r := open(t, dir)
	nothing(t, r.Stage(ctx, names))
	for _, n := range names {
		if d, err := r.Diff(ctx, n, "", true); err != nil || d.Modified != "1\n" {
			t.Errorf("%q: %+v %v", n, d, err)
		}
	}
	nothing(t, r.Unstage(ctx, names))
	nothing(t, r.Discard(ctx, names))
	if st, err := r.Status(ctx); err != nil || len(st.Files) != 0 {
		t.Errorf("left: %+v %v", st.Files, err)
	}
	in := filepath.Join(dir, "odd\nfolder")
	write(t, filepath.Join(in, "f"), "1\n")
	if st, err := open(t, in).Status(ctx); err != nil || len(st.Files) != 1 || st.Files[0].Path != "f" {
		t.Errorf("a project folder with a newline in its name: %+v %v", st.Files, err)
	}
}

// More than a command line holds.
func TestLongCommandLines(t *testing.T) {
	you(t)
	ctx := context.Background()
	dir := repo(t)
	var names []string
	long, count := 200, 3000
	if runtime.GOOS == "windows" {
		long, count = 60, 4000 // a git there takes 260 characters, unless its user has it take more
	}
	for i := range count {
		n := strings.Repeat("d", long) + "/" + strings.Repeat("n", long) + fmt.Sprint(i)
		names = append(names, n)
		write(t, filepath.Join(dir, n), "")
	}
	r := open(t, dir)
	nothing(t, r.Stage(ctx, names))
	nothing(t, r.Commit(ctx, strings.Repeat("# a line\n", 200_000), false))
	if got := run(t, dir, "log", "-1", "--format=%s"); !strings.HasPrefix(got, "# a line") {
		t.Errorf("subject %.40q", got)
	}
	for _, n := range names {
		os.Remove(filepath.Join(dir, n))
	}
	nothing(t, r.Discard(ctx, names))
	nothing(t, r.Unstage(ctx, names))
}

// A symlink's change is where it leads, not what's there.
func TestSymlinkDiff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege there")
	}
	you(t)
	dir := repo(t)
	l := filepath.Join(dir, "l")
	os.Symlink("a.txt", l)
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-qm", "l")
	os.Remove(l)
	os.Symlink("/nowhere", l)
	if d, err := open(t, dir).Diff(context.Background(), "l", "", false); err != nil || d.Original != "a.txt" || d.Modified != "/nowhere" {
		t.Errorf("%+v %v", d, err)
	}
}

// A remote that never answers: git stops when told, says so, leaves nothing
// that holds the pane, and no lock.
func TestRemoteThatHangs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for ssh")
	}
	ssh := filepath.Join(t.TempDir(), "ssh")
	write(t, ssh, "#!/bin/sh\nsleep 60 &\nwait\n")
	os.Chmod(ssh, 0o755)
	you(t, "[core]\n\tsshCommand = "+ssh)
	dir := repo(t)
	run(t, dir, "remote", "add", "origin", "ssh://nowhere.invalid/x")
	r := open(t, dir)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	began := time.Now()
	has(t, r.Fetch(ctx), "took too long")
	if took := time.Since(began); took > 15*time.Second {
		t.Errorf("stopped after %v", took)
	}
	nothing(t, r.Stage(context.Background(), []string{"a.txt"}))
}

// A write is asked about as it runs, not as it's asked for: the one before
// it may take minutes.
func TestMayIsAskedInTurn(t *testing.T) {
	you(t)
	dir := repo(t)
	write(t, filepath.Join(dir, "a.txt"), "changed\n")
	r := open(t, dir)
	busy := false
	r.May = func(context.Context) error {
		if busy {
			return errors.New("busy")
		}
		return nil
	}
	l := folderLock(dir)
	l.Lock()
	done := make(chan error)
	go func() { done <- r.Discard(context.Background(), []string{"a.txt"}) }()
	busy = true
	l.Unlock()
	has(t, <-done, "busy")
}

// A git that can't start says why.
func TestNoGit(t *testing.T) {
	you(t)
	dir := repo(t)
	r := open(t, dir)
	t.Setenv("PATH", t.TempDir())
	if _, err := exec.LookPath("git"); err == nil {
		t.Skip("git is found without PATH")
	}
	if err := r.Stage(context.Background(), []string{"a.txt"}); err == nil || err.Error() == "" {
		t.Errorf("error %v", err)
	}
	if _, err := r.Status(context.Background()); err == nil {
		t.Error("with no git, the folder isn't in a repo")
	}
}

// What the repo's config breaks is said, not that there is no repo.
func TestBrokenConfig(t *testing.T) {
	you(t)
	dir := repo(t)
	write(t, filepath.Join(dir, ".git", "config"), "[core\n")
	_, err := open(t, dir).Status(context.Background())
	has(t, err, "config")
	if st, err := open(t, t.TempDir()).Status(context.Background()); err != nil || st.Repo {
		t.Errorf("a plain folder: %+v %v", st, err)
	}
}

// A pull doesn't write over a file git doesn't know, an ignored one either.
func TestPullKeepsIgnoredFiles(t *testing.T) {
	you(t)
	src := repo(t)
	d := filepath.Join(t.TempDir(), "clone")
	run(t, src, "clone", "-q", src, d)
	write(t, filepath.Join(d, ".git", "info", "exclude"), ".env\nlogs\n")
	write(t, filepath.Join(src, ".env"), "theirs\n")
	write(t, filepath.Join(src, "logs", "in"), "theirs\n")
	run(t, src, "add", ".")
	run(t, src, "commit", "-qm", "more")
	write(t, filepath.Join(d, ".env"), "yours\n")
	write(t, filepath.Join(d, "logs"), "yours\n")
	err := open(t, d).Pull(t.Context())
	has(t, err, "aren't in git: .env, logs.")
	if text(t, filepath.Join(d, ".env")) != "yours\n" || text(t, filepath.Join(d, "logs")) != "yours\n" {
		t.Error("written over")
	}
	os.Remove(filepath.Join(d, ".env"))
	os.Remove(filepath.Join(d, "logs"))
	nothing(t, open(t, d).Pull(t.Context()))
	if text(t, filepath.Join(d, ".env")) != "theirs\n" {
		t.Error("not pulled")
	}
}
