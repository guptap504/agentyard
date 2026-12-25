package vcs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/checkpoint"
)

// The real Git LFS, set up as its own installer does it (git lfs install):
// the pane, a checkpoint and its undo see files, never pointers.
func TestRealLFS(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("no Git LFS here")
	}
	ctx := context.Background()
	home := filepath.Dir(you(t))
	run(t, home, "lfs", "install", "--skip-repo")
	dir := repo(t)
	big, bin := strings.Repeat("big\x00\xff", 50000), filepath.Join(dir, "a.bin")
	r := open(t, dir)
	write(t, filepath.Join(dir, ".gitattributes"), "*.bin filter=lfs diff=lfs merge=lfs -text\n")
	write(t, bin, big)
	if err := r.Stage(ctx, []string{"a.bin", ".gitattributes"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(ctx, "big", false); err != nil {
		t.Fatal(err)
	}
	if p := run(t, dir, "cat-file", "-p", "HEAD:a.bin"); !strings.HasPrefix(p, "version https://git-lfs") {
		t.Fatalf("committed %.60q, not a pointer", p)
	}
	if st := must(r.Status(ctx)); len(st.Files) != 0 {
		t.Errorf("status after the commit: %+v", st.Files)
	}
	is := func(when, want string) {
		t.Helper()
		if b, _ := os.ReadFile(bin); string(b) != want {
			t.Errorf("%s: a.bin is %d bytes: %.60q", when, len(b), b)
		}
	}
	if _, err := (checkpoint.Git{}).Checkpoint(ctx, dir, "t-1"); err != nil {
		t.Fatal(err)
	}
	write(t, bin, "small\n")
	if err := r.Stage(ctx, []string{"a.bin"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(ctx, "small", false); err != nil {
		t.Fatal(err)
	}
	if _, err := (checkpoint.Git{}).Restore(ctx, dir, "t-1"); err != nil {
		t.Fatal(err)
	}
	is("undone", big)
	write(t, bin, "edited\n")
	if err := r.Discard(ctx, []string{"a.bin"}); err != nil {
		t.Fatal(err)
	}
	is("discarded", big)
	if err := r.Switch(ctx, "other", true); err != nil {
		t.Fatal(err)
	}
	write(t, bin, "other\n")
	if err := r.Stage(ctx, []string{"a.bin"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(ctx, "other", false); err != nil {
		t.Fatal(err)
	}
	if err := r.Switch(ctx, "main", false); err != nil {
		t.Fatal(err)
	}
	is("switched back", big)

	// No hook runs here, so a push would leave the files behind: it's refused
	// until they're there, also from a folder below the repo's.
	remote := filepath.Join(t.TempDir(), "remote.git")
	run(t, dir, "init", "-q", "--bare", remote)
	run(t, dir, "remote", "add", "origin", remote)
	for _, d := range []string{dir, filepath.Join(dir, "sub")} {
		if err := open(t, d).Push(ctx); err == nil || !strings.Contains(err.Error(), "a.bin is in Git LFS") {
			t.Errorf("push from %s: %v", d, err)
		}
	}
	run(t, dir, "lfs", "install") // the hook
	run(t, dir, "push", "-q", "origin", "main")
	write(t, filepath.Join(dir, "a.txt"), "more\n")
	if err := r.Stage(ctx, []string{"a.txt"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(ctx, "text", false); err != nil {
		t.Fatal(err)
	}
	if err := r.Push(ctx); err != nil {
		t.Errorf("a push with no new LFS file: %v", err)
	}
	clone := filepath.Join(t.TempDir(), "clone")
	run(t, home, "clone", "-q", remote, clone)
	if b, _ := os.ReadFile(filepath.Join(clone, "a.bin")); string(b) != big {
		t.Errorf("cloned: a.bin is %d bytes: %.60q", len(b), b)
	}

	// Pulled, a file comes from the remote.
	write(t, filepath.Join(clone, "a.bin"), "theirs\n")
	run(t, clone, "commit", "-qam", "theirs")
	run(t, clone, "push", "-q")
	if err := r.Pull(ctx); err != nil {
		t.Fatal(err)
	}
	is("pulled", "theirs\n")
}
