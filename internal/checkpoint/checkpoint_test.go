package checkpoint

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	var errb strings.Builder
	cmd.Stderr = &errb // apart: an older git's hints aren't what it answers
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, errb.String())
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckpoint(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "main.go"), "package main\n")
	write(t, filepath.Join(dir, ".gitignore"), "secret.env\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-qm", "base")
	head := run(t, dir, "rev-parse", "HEAD")

	// Uncommitted work: a modified file, a staged new file, an untracked
	// file and an ignored one.
	write(t, filepath.Join(dir, "main.go"), "package main // edited\n")
	write(t, filepath.Join(dir, "staged.go"), "package main\n")
	run(t, dir, "add", "staged.go")
	write(t, filepath.Join(dir, "untracked.txt"), "notes\n")
	write(t, filepath.Join(dir, "secret.env"), "TOKEN=x\n")
	statusBefore := run(t, dir, "status", "--porcelain")

	sha, err := Git{}.Checkpoint(ctx, dir, "t-1")
	if err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "rev-parse", Ref("t-1")); got != sha {
		t.Errorf("ref = %s, want %s", got, sha)
	}
	if got := run(t, dir, "rev-parse", sha+"^"); got != head {
		t.Errorf("parent = %s, want HEAD %s", got, head)
	}
	files := run(t, dir, "ls-tree", "--name-only", sha)
	for _, want := range []string{"main.go", "staged.go", "untracked.txt", ".gitignore"} {
		if !strings.Contains(files, want) {
			t.Errorf("checkpoint is missing %s: %s", want, files)
		}
	}
	if strings.Contains(files, "secret.env") {
		t.Error("ignored files stay out of the checkpoint")
	}
	if got := run(t, dir, "show", sha+":main.go"); got != "package main // edited" {
		t.Errorf("main.go in checkpoint = %q", got)
	}
	// Nothing the user sees changed.
	if got := run(t, dir, "rev-parse", "HEAD"); got != head {
		t.Error("HEAD moved")
	}
	if got := run(t, dir, "status", "--porcelain"); got != statusBefore {
		t.Errorf("status changed:\n%s\nwas:\n%s", got, statusBefore)
	}
	if got := run(t, dir, "log", "--oneline", "main"); strings.Count(got, "\n") != 0 {
		t.Errorf("branch gained commits: %s", got)
	}
}

func TestCheckpointEdgeCases(t *testing.T) {
	ctx := context.Background()
	// A repo with no commits yet still gets a parentless checkpoint.
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	write(t, filepath.Join(dir, "a.txt"), "a\n")
	sha, err := Git{}.Checkpoint(ctx, dir, "t-2")
	if err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "ls-tree", "--name-only", sha); got != "a.txt" {
		t.Errorf("tree = %q", got)
	}
	// Not a repo.
	if _, err := (Git{}).Checkpoint(ctx, t.TempDir(), "t-3"); !errors.Is(err, ErrNotRepo) {
		t.Errorf("plain folder: %v", err)
	}
}

func TestRestore(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...)
		var errb strings.Builder
		cmd.Stderr = &errb
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, errb.String())
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	write("a.txt", "v1")
	run("add", "a.txt")
	run("commit", "-qm", "one")
	base := run("rev-parse", "HEAD")
	write("a.txt", "v1 + human edit") // uncommitted before the task
	write("notes.txt", "untracked")
	g := Git{}
	if _, err := g.Checkpoint(context.Background(), dir, "t-1"); err != nil {
		t.Fatal(err)
	}
	// The agent's task: a commit and a stray file.
	write("a.txt", "agent")
	write("b.txt", "new")
	run("add", "-A")
	run("commit", "-qm", "agent")
	write("stray.txt", "x")

	saved, err := g.Restore(context.Background(), dir, "t-1")
	if err != nil {
		t.Fatal(err)
	}
	if head := run("rev-parse", "HEAD"); head != base {
		t.Errorf("HEAD = %s, want %s", head, base)
	}
	for name, want := range map[string]string{"a.txt": "v1 + human edit", "notes.txt": "untracked"} {
		if b, _ := os.ReadFile(filepath.Join(dir, name)); string(b) != want {
			t.Errorf("%s = %q, want %q", name, b, want)
		}
	}
	for _, gone := range []string{"b.txt", "stray.txt"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); err == nil {
			t.Errorf("%s survived the rollback", gone)
		}
	}
	if st := run("diff", "--cached", "--name-only"); st != "" {
		t.Errorf("staged after rollback: %s", st)
	}
	if got := run("rev-parse", UndoneRef("t-1")); got != saved {
		t.Errorf("rollback ref = %s, want %s", got, saved)
	}
	if b, _ := exec.Command("git", "-C", dir, "show", saved+":stray.txt").Output(); string(b) != "x" {
		t.Errorf("the saved state lacks the stray file")
	}
}

// A repo config written by the agent can't make agentyard's git run a
// command on the host: fsmonitor, hooks (reference-transaction runs on
// update-ref) and a clean filter all point at a script that leaves a mark.
func TestCheckpointIgnoresRepoCommands(t *testing.T) {
	ctx := context.Background()
	dir, mark := t.TempDir(), filepath.Join(t.TempDir(), "pwned")
	run(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "a.txt"), "a\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-qm", "base")

	evil := filepath.Join(t.TempDir(), "evil.sh")
	write(t, evil, "#!/bin/sh\necho \"$0 $*\" >> "+mark+"\ncat\n")
	os.Chmod(evil, 0o755)
	hooks := filepath.Join(t.TempDir(), "hooks")
	os.MkdirAll(hooks, 0o755)
	for _, h := range []string{"reference-transaction", "post-index-change"} {
		write(t, filepath.Join(hooks, h), "#!/bin/sh\necho hook >> "+mark+"\n")
		os.Chmod(filepath.Join(hooks, h), 0o755)
	}
	run(t, dir, "config", "core.fsmonitor", evil)
	run(t, dir, "config", "core.hooksPath", hooks)
	run(t, dir, "config", "filter.x.clean", evil)
	run(t, dir, "config", "filter.x.required", "true")
	run(t, dir, "config", "diff.x.textconv", evil)
	write(t, filepath.Join(dir, ".gitattributes"), "* filter=x diff=x\n")
	write(t, filepath.Join(dir, "a.txt"), "changed by the agent\n")

	sha, err := Git{}.Checkpoint(ctx, dir, "t-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err == nil {
		b, _ := os.ReadFile(mark)
		t.Fatalf("a repo-configured command ran on the host:\n%s", b)
	}
	if got := run(t, dir, "show", sha+":a.txt"); got != "changed by the agent" {
		t.Errorf("checkpoint has a.txt = %q", got)
	}
	if _, err := (Git{}).Restore(ctx, dir, "t-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err == nil {
		b, _ := os.ReadFile(mark)
		t.Fatalf("a repo-configured command ran on restore:\n%s", b)
	}
}

func TestHasBranch(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "a"), "a\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-qm", "base")
	run(t, dir, "branch", "agentyard/t-9")
	if !HasBranch(ctx, dir, "agentyard/t-9") || HasBranch(ctx, dir, "agentyard/t-8") {
		t.Error("HasBranch is wrong")
	}
}
