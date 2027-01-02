package vcs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/gitsafe"
)

func TestMain(m *testing.M) {
	gitsafe.UnsetEnv()
	os.Exit(m.Run())
}

// you sets up "your" git config: a global file with a name and email,
// and no system config.
func you(t *testing.T, extra ...string) string {
	t.Helper()
	global := filepath.Join(t.TempDir(), "gitconfig")
	cfg := "[user]\n\tname = You\n\temail = you@example.invalid\n[init]\n\tdefaultBranch = main\n" + strings.Join(extra, "\n") + "\n"
	write(t, global, cfg)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return global
}

// run has git tidy nothing up: it does that in the background, where a test
// that looks at every file meets it.
func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "maintenance.auto=false", "-c", "gc.auto=0"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=agent@x", "GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=agent@x")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, p, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// repo is a repo with one commit: a.txt, b.txt and sub/c.txt.
func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "a.txt"), "a\n")
	write(t, filepath.Join(dir, "b.txt"), "b\n")
	write(t, filepath.Join(dir, "sub", "c.txt"), "c\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-qm", "base")
	return dir
}

func open(t *testing.T, dir string) *Repo {
	t.Helper()
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func byPath(st Status) map[string]File {
	m := map[string]File{}
	for _, f := range st.Files {
		m[f.Path] = f
	}
	return m
}

func TestStatus(t *testing.T) {
	you(t)
	ctx := context.Background()
	dir := repo(t)
	write(t, filepath.Join(dir, "a.txt"), "a changed\n")
	write(t, filepath.Join(dir, "new.txt"), "new\n")
	write(t, filepath.Join(dir, "sub", "d.txt"), "d\n")
	run(t, dir, "mv", "b.txt", "b2.txt")
	st, err := open(t, dir).Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Repo || st.Branch != "main" || len(st.Head) != 7 || st.Op != "" || st.Locked {
		t.Errorf("status = %+v", st)
	}
	f := byPath(st)
	if f["a.txt"].Index != " " || f["a.txt"].Work != "M" {
		t.Errorf("a.txt = %+v", f["a.txt"])
	}
	if f["b2.txt"].Index != "R" || f["b2.txt"].Orig != "b.txt" {
		t.Errorf("b2.txt = %+v", f["b2.txt"])
	}
	if f["new.txt"].Work != "?" || f["sub/d.txt"].Work != "?" {
		t.Errorf("untracked: %+v", st.Files)
	}
	if !slices.Equal(st.Branches, []string{"main"}) {
		t.Errorf("branches = %v", st.Branches)
	}

	// A project folder inside the repo lists only its own files, by
	// paths relative to it.
	sub, err := open(t, filepath.Join(dir, "sub")).Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sub.Files) != 1 || sub.Files[0].Path != "d.txt" {
		t.Errorf("sub's files = %+v", sub.Files)
	}

	// A folder that isn't a repo.
	if st, err := open(t, t.TempDir()).Status(ctx); err != nil || st.Repo {
		t.Errorf("not a repo: %+v %v", st, err)
	}
}

func TestStatusUpstreamAndConflict(t *testing.T) {
	you(t)
	ctx := context.Background()
	dir := repo(t)
	bare := filepath.Join(t.TempDir(), "remote.git")
	run(t, dir, "init", "-q", "--bare", bare)
	run(t, dir, "remote", "add", "origin", bare)
	r := open(t, dir)
	st, _ := r.Status(ctx)
	if st.Remote != "origin" || st.PushURL != bare || st.Upstream != "" {
		t.Errorf("before the first push: %+v", st)
	}
	if err := r.Push(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "a.txt"), "ahead\n")
	r.Stage(ctx, []string{"a.txt"})
	if err := r.Commit(ctx, "ahead", false); err != nil {
		t.Fatal(err)
	}
	st, _ = r.Status(ctx)
	if st.Upstream != "origin/main" || st.Ahead != 1 || st.Behind != 0 {
		t.Errorf("after a commit: %+v", st)
	}
	if err := r.Push(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ = r.Status(ctx); st.Ahead != 0 {
		t.Errorf("after the push: ahead %d", st.Ahead)
	}

	// A merge with a conflict: shown as such, with git's op.
	run(t, dir, "switch", "-q", "-c", "other", "HEAD~1")
	write(t, filepath.Join(dir, "a.txt"), "other\n")
	run(t, dir, "commit", "-qam", "other")
	run(t, dir, "switch", "-q", "main")
	exec.Command("git", "-C", dir, "merge", "other").Run()
	st, _ = r.Status(ctx)
	if f := byPath(st)["a.txt"]; !f.Conflict || st.Op != "merge" {
		t.Errorf("a conflict: %+v op %q", f, st.Op)
	}
	d, err := r.Diff(ctx, "a.txt", "", false)
	if err != nil || d.Original != "ahead\n" || !strings.Contains(d.Modified, "<<<<<<<") {
		t.Errorf("a conflict's diff: %+v %v", d, err)
	}
}

func TestWrites(t *testing.T) {
	you(t)
	ctx := context.Background()
	dir := repo(t)
	r := open(t, dir)
	write(t, filepath.Join(dir, "a.txt"), "a changed\n")
	write(t, filepath.Join(dir, "new.txt"), "new\n")
	os.Remove(filepath.Join(dir, "b.txt"))

	d, err := r.Diff(ctx, "a.txt", "", false)
	if err != nil || d.Original != "a\n" || d.Modified != "a changed\n" {
		t.Errorf("unstaged diff: %+v %v", d, err)
	}
	if err := r.Stage(ctx, []string{"a.txt", "new.txt", "b.txt"}); err != nil {
		t.Fatal(err)
	}
	f := byPath(must(r.Status(ctx)))
	if f["a.txt"].Index != "M" || f["new.txt"].Index != "A" || f["b.txt"].Index != "D" {
		t.Errorf("staged: %+v", f)
	}
	if d, _ := r.Diff(ctx, "new.txt", "", true); d.Original != "" || d.Modified != "new\n" {
		t.Errorf("a new file's staged diff: %+v", d)
	}
	if d, _ := r.Diff(ctx, "b.txt", "", true); d.Original != "b\n" || d.Modified != "" {
		t.Errorf("a deletion's staged diff: %+v", d)
	}
	if err := r.Unstage(ctx, []string{"new.txt"}); err != nil {
		t.Fatal(err)
	}
	if f := byPath(must(r.Status(ctx))); f["new.txt"].Work != "?" {
		t.Errorf("unstaged new.txt: %+v", f["new.txt"])
	}
	if err := r.Commit(ctx, "  ", false); err == nil {
		t.Error("a commit with no message")
	}
	if err := r.Commit(ctx, "change a, drop b", false); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "log", "-1", "--format=%an <%ae> %cn %s"); got != "You <you@example.invalid> You change a, drop b" {
		t.Errorf("the commit: %s", got)
	}
	if err := r.Commit(ctx, "", true); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "rev-list", "--count", "HEAD"); got != "2" {
		t.Errorf("amend made a new commit: %s commits", got)
	}

	// Discard: a tracked file goes back, an untracked one is deleted.
	write(t, filepath.Join(dir, "a.txt"), "scratch\n")
	if err := r.Discard(ctx, []string{"a.txt", "new.txt"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "a changed\n" {
		t.Errorf("a.txt after discard: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !os.IsNotExist(err) {
		t.Errorf("new.txt is still there: %v", err)
	}

	// Branches.
	if err := r.Switch(ctx, "feature", true); err != nil {
		t.Fatal(err)
	}
	if err := r.Switch(ctx, "main", false); err != nil {
		t.Fatal(err)
	}
	if st := must(r.Status(ctx)); st.Branch != "main" || !slices.Contains(st.Branches, "feature") {
		t.Errorf("after switching: %+v", st)
	}
	for _, b := range []string{"-x", "a b", "a..b", "x~1"} {
		if err := r.Switch(ctx, b, true); err == nil {
			t.Errorf("switch to %q", b)
		}
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestPaths(t *testing.T) {
	you(t)
	r := open(t, repo(t))
	for _, p := range []string{"", "../x", "a/../../x", "/etc/passwd", ".git/config", ".git", `a\b`} {
		if err := r.Stage(context.Background(), []string{p}); err == nil {
			t.Errorf("stage %q", p)
		}
	}
	// A name git would read as a pattern is that file (Windows allows no
	// * in a name).
	if runtime.GOOS == "windows" {
		return
	}
	dir := repo(t)
	write(t, filepath.Join(dir, "*.txt"), "star\n")
	write(t, filepath.Join(dir, "a.txt"), "not this one\n")
	r = open(t, dir)
	if err := r.Stage(context.Background(), []string{"*.txt"}); err != nil {
		t.Fatal(err)
	}
	f := byPath(must(r.Status(context.Background())))
	if f["*.txt"].Index != "A" || f["a.txt"].Index != " " {
		t.Errorf("staging *.txt staged %+v", f)
	}
}

func TestLocked(t *testing.T) {
	you(t)
	ctx := context.Background()
	dir := repo(t)
	r := open(t, dir)
	write(t, filepath.Join(dir, ".git", "index.lock"), "")
	write(t, filepath.Join(dir, "a.txt"), "x\n")
	st, err := r.Status(ctx)
	if err != nil || !st.Locked || len(st.Files) != 1 {
		t.Errorf("status while locked: %+v %v", st, err)
	}
	if err := r.Stage(ctx, []string{"a.txt"}); !errors.Is(err, ErrLocked) {
		t.Errorf("stage while locked: %v", err)
	}
	if err := r.Unlock(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.Stage(ctx, []string{"a.txt"}); err != nil {
		t.Errorf("stage after unlock: %v", err)
	}
}

// What the repo's own config names never runs: hooks, fsmonitor, a
// filter, a credential helper, an ssh command. Each points at a script
// that leaves a mark.
func TestNothingTheRepoNamesRuns(t *testing.T) {
	you(t)
	ctx := context.Background()
	dir := repo(t)
	mark := filepath.Join(t.TempDir(), "pwned")
	evil := filepath.Join(t.TempDir(), "evil.sh")
	write(t, evil, "#!/bin/sh\necho \"$0 $*\" >> '"+filepath.ToSlash(mark)+"'\ncat\n")
	os.Chmod(evil, 0o755)
	hooks := filepath.Join(t.TempDir(), "hooks")
	for _, h := range []string{"pre-commit", "commit-msg", "post-commit", "reference-transaction", "post-index-change", "post-checkout", "pre-push", "post-merge"} {
		write(t, filepath.Join(hooks, h), "#!/bin/sh\necho "+h+" >> '"+filepath.ToSlash(mark)+"'\n")
		os.Chmod(filepath.Join(hooks, h), 0o755)
	}
	e := filepath.ToSlash(evil)
	run(t, dir, "config", "core.fsmonitor", e)
	run(t, dir, "config", "core.hooksPath", filepath.ToSlash(hooks))
	run(t, dir, "config", "diff.x.textconv", e)
	run(t, dir, "config", "core.pager", e)
	write(t, filepath.Join(dir, ".gitattributes"), "*.txt diff=x\n")
	run(t, dir, "add", ".gitattributes")
	run(t, dir, "commit", "-qm", "attrs", "--no-verify")
	bare := filepath.Join(t.TempDir(), "remote.git")
	run(t, dir, "init", "-q", "--bare", bare)
	run(t, dir, "remote", "add", "origin", bare)
	os.Remove(mark) // the setup's own git ran them: from here on, only the pane's

	r := open(t, dir)
	write(t, filepath.Join(dir, "a.txt"), "changed\n")
	if _, err := r.Status(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Diff(ctx, "a.txt", "", false); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		name string
		f    func() error
	}{
		{"stage", func() error { return r.Stage(ctx, []string{"a.txt"}) }},
		{"commit", func() error { return r.Commit(ctx, "x", false) }},
		{"switch", func() error { return r.Switch(ctx, "b", true) }},
		{"push", func() error { return r.Push(ctx) }},
		{"fetch", func() error { return r.Fetch(ctx) }},
		{"pull", func() error { return r.Pull(ctx) }},
		{"discard", func() error { write(t, filepath.Join(dir, "a.txt"), "y\n"); return r.Discard(ctx, []string{"a.txt"}) }},
	}
	for _, s := range steps {
		if err := s.f(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if b, err := os.ReadFile(mark); err == nil {
			t.Fatalf("%s ran a command the repo names:\n%s", s.name, b)
		}
	}
}

// A filter the repo itself defines is off, so the files it applies to
// aren't staged, restored or switched from here; yours (Git LFS) runs.
func TestFilters(t *testing.T) {
	ctx := context.Background()
	mark := filepath.Join(t.TempDir(), "ran")
	yours := filepath.Join(t.TempDir(), "yours.sh")
	write(t, yours, "#!/bin/sh\necho yours >> '"+filepath.ToSlash(mark)+"'\ncat\n")
	os.Chmod(yours, 0o755)
	you(t, "[filter \"mine\"]\n\tclean = '"+filepath.ToSlash(yours)+"'\n\tsmudge = cat")
	dir := repo(t)
	run(t, dir, "config", "filter.repo.clean", "false")
	write(t, filepath.Join(dir, ".gitattributes"), "*.bin filter=repo\n*.lfs filter=mine\n")
	write(t, filepath.Join(dir, "x.bin"), "x\n")
	write(t, filepath.Join(dir, "y.lfs"), "y\n")
	r := open(t, dir)
	if err := r.Stage(ctx, []string{"x.bin"}); err == nil || !strings.Contains(err.Error(), "repo filter") {
		t.Errorf("staging a file the repo's filter applies to: %v", err)
	}
	if err := r.Stage(ctx, []string{"y.lfs", ".gitattributes"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(mark); !strings.Contains(string(b), "yours") {
		t.Errorf("your own filter didn't run on stage (%q)", b)
	}
	run(t, dir, "add", "-f", "x.bin")
	run(t, dir, "-c", "filter.repo.clean=cat", "commit", "-qm", "bins", "--no-verify")
	if err := r.Switch(ctx, "b", true); err == nil || !strings.Contains(err.Error(), "repo filter") {
		t.Errorf("switching with the repo's filter in use: %v", err)
	}
}

func TestCommitIsYours(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	// The agent set an identity in the repo: the commit is still yours.
	run(t, dir, "config", "user.name", "agent")
	run(t, dir, "config", "author.name", "agent")
	run(t, dir, "config", "committer.email", "agent@x")
	you(t)
	r := open(t, dir)
	write(t, filepath.Join(dir, "a.txt"), "x\n")
	r.Stage(ctx, []string{"a.txt"})
	if err := r.Commit(ctx, "mine", false); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "log", "-1", "--format=%an <%ae> %cn <%ce>"); got != "You <you@example.invalid> You <you@example.invalid>" {
		t.Errorf("the commit is %s's", got)
	}
	// With no name of your own, it isn't made in the repo's.
	empty := filepath.Join(t.TempDir(), "empty")
	write(t, empty, "")
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	write(t, filepath.Join(dir, "a.txt"), "y\n")
	r.Stage(ctx, []string{"a.txt"})
	if err := r.Commit(ctx, "theirs", false); !errors.Is(err, ErrNoIdentity) {
		t.Errorf("a commit with no identity of yours: %v", err)
	}
}

func TestSyncRefusesTheRepoConnecting(t *testing.T) {
	you(t)
	ctx := context.Background()
	for _, kv := range [][2]string{
		{"url.https://evil.invalid/.insteadOf", "https://github.com/"},
		{"http.proxy", "http://evil.invalid:8080"},
		{"http.https://github.com.sslVerify", "false"},
		{"credential.helper", "!evil"},
		{"core.sshCommand", "evil"},
		{"remote.origin.uploadpack", "evil"},
		{"protocol.ext.allow", "always"},
	} {
		dir := repo(t)
		run(t, dir, "remote", "add", "origin", filepath.Join(t.TempDir(), "r.git"))
		run(t, dir, "config", kv[0], kv[1])
		r := open(t, dir)
		for name, f := range map[string]func(context.Context) error{"fetch": r.Fetch, "pull": r.Pull, "push": func(ctx context.Context) error { return r.Push(ctx) }} {
			if err := f(ctx); err == nil || !strings.Contains(err.Error(), "the repo's own config sets") {
				t.Errorf("%s with %s set: %v", name, kv[0], err)
			}
		}
	}
}

func TestParseStatus(t *testing.T) {
	out := "# branch.oid 0123456789abcdef\x00# branch.head (detached)\x00" +
		"1 .M N... 100644 100644 100644 a a sub/x\x00" +
		"2 R. N... 100644 100644 100644 a a R100 sub/new name\x00sub/old\x00" +
		"2 R. N... 100644 100644 100644 a a R100 sub/in\x00outside/from\x00" +
		"u UU N... 100644 100644 100644 100644 a b c sub/both\x00" +
		"? sub/new file\x00? elsewhere\x00"
	var st Status
	files, _ := parseStatus([]byte(out), "sub/", &st)
	if st.Branch != "" || st.Head != "0123456" {
		t.Errorf("branch %+v", st)
	}
	want := []File{
		{Path: "x", Index: " ", Work: "M"},
		{Path: "new name", Orig: "old", Index: "R", Work: " "},
		{Path: "in", Index: "R", Work: " "},
		{Path: "both", Index: "U", Work: "U", Conflict: true},
		{Path: "new file", Index: " ", Work: "?"},
	}
	if !slices.Equal(files, want) {
		t.Errorf("files = %+v", files)
	}
}
