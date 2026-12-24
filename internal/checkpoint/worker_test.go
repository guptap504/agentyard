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

func wgit(t *testing.T, dir string, args ...string) string {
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

func wrepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(dir, 0o755)
	wgit(t, dir, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, "a"), []byte("a\n"), 0o644)
	wgit(t, dir, "add", ".")
	wgit(t, dir, "commit", "-qm", "base")
	return dir
}

func wcommit(t *testing.T, dir, file string) string {
	t.Helper()
	os.WriteFile(filepath.Join(dir, file), []byte(file+"\n"), 0o644)
	wgit(t, dir, "add", file)
	wgit(t, dir, "commit", "-qm", file)
	return wgit(t, dir, "rev-parse", "HEAD")
}

// runBundle runs BundleScript on the host, with /workspace and /out at
// clone and out.
func runBundle(t *testing.T, clone, out, branch, base string) error {
	t.Helper()
	script := strings.NewReplacer("/workspace", filepath.ToSlash(clone), "/out", filepath.ToSlash(out)).Replace(BundleScript[2]) // sh reads \ as an escape
	sh, err := exec.LookPath("sh")
	if err != nil { // Windows: git's own, which isn't on the PATH
		core, _ := exec.Command("git", "--exec-path").Output()
		if sh, err = exec.LookPath(filepath.Join(strings.TrimSpace(string(core)), "..", "..", "..", "usr", "bin", "sh.exe")); err != nil {
			t.Skip("no sh")
		}
	}
	return exec.Command(sh, "-c", script, BundleScript[3], branch, base).Run()
}

func TestWorkerClone(t *testing.T) {
	ctx := context.Background()
	if _, _, err := WorkerBase(ctx, t.TempDir(), BaseHead); err == nil {
		t.Error("base of a non-repo")
	}
	empty := filepath.Join(t.TempDir(), "e")
	os.MkdirAll(empty, 0o755)
	wgit(t, empty, "init", "-q")
	if _, _, err := WorkerBase(ctx, empty, BaseHead); err == nil || !strings.Contains(err.Error(), "no commits") {
		t.Errorf("base of an empty repo: %v", err)
	}
	dir := wrepo(t)
	if _, _, err := WorkerBase(ctx, dir, "nope"); err == nil {
		t.Error("a missing base")
	}
	head := wgit(t, dir, "rev-parse", "HEAD")
	os.WriteFile(filepath.Join(dir, "a"), []byte("edited\n"), 0o644)
	sha, dirty, err := WorkerBase(ctx, dir, BaseHead)
	if err != nil || sha != head || !dirty {
		t.Fatalf("base = %s %v %v", sha, dirty, err)
	}
	if s, _, _ := WorkerBase(ctx, dir, "main"); s != head {
		t.Errorf("base main = %s", s)
	}

	clone := filepath.Join(t.TempDir(), "work", "t-1")
	objects, err := CloneWorker(ctx, dir, clone, "agentyard/t-1", sha, "")
	if err != nil {
		t.Fatal(err)
	}
	if objects != filepath.Join(dir, ".git", "objects") {
		t.Errorf("alternates = %s", objects)
	}
	if b := wgit(t, clone, "rev-parse", "--abbrev-ref", "HEAD"); b != "agentyard/t-1" {
		t.Errorf("branch = %s", b)
	}
	if c, _ := os.ReadFile(filepath.Join(clone, "a")); string(c) != "a\n" {
		t.Errorf("clone has the uncommitted edit: %q", c)
	}
	if _, err := CloneWorker(ctx, dir, clone, "agentyard/t-1", sha, ""); err == nil {
		t.Error("cloned over an existing clone")
	}

	// On Windows the VM sees the object store at a path of its own: the
	// clone's alternates name it, and Alternates still says the host's.
	vmClone := filepath.Join(t.TempDir(), "work", "t-2")
	if o, err := CloneWorker(ctx, dir, vmClone, "agentyard/t-2", sha, "/opt/agentyard-objects"); err != nil || o != objects {
		t.Fatalf("clone for a Windows host: %s %v", o, err)
	}
	if b, _ := os.ReadFile(filepath.Join(vmClone, ".git", "objects", "info", "alternates")); string(b) != "/opt/agentyard-objects\n" {
		t.Errorf("alternates = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(vmClone, ".git", "config")); !strings.Contains(string(b), "filemode = false") {
		t.Errorf("the clone's config keeps file modes:\n%s", b)
	}
	if o, err := Alternates(vmClone); err != nil || o != objects {
		t.Errorf("Alternates = %s %v", o, err)
	}
	if c, _ := os.ReadFile(filepath.Join(vmClone, "a")); string(c) != "a\n" {
		t.Errorf("checked out as %q: the clone keeps the committed bytes", c)
	}

	out := filepath.Join(t.TempDir(), "out")
	os.MkdirAll(out, 0o700)
	// No commits: /out/none.
	if err := runBundle(t, clone, out, "agentyard/t-1", sha); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "none")); err != nil {
		t.Error("no /out/none without commits")
	}
	// Commits land as the branch; the checkout and HEAD stay.
	c1 := wcommit(t, clone, "b")
	if err := runBundle(t, clone, out, "agentyard/t-1", sha); err != nil {
		t.Fatal(err)
	}
	got, err := LandBundle(ctx, dir, filepath.Join(out, "result.bundle"), "agentyard/t-1")
	if err != nil || got != c1 {
		t.Fatalf("land = %s %v", got, err)
	}
	if wgit(t, dir, "rev-parse", "HEAD") != head || wgit(t, dir, "status", "--porcelain") != "M a" {
		t.Error("the checkout changed")
	}
	// More commits fast-forward it.
	c2 := wcommit(t, clone, "c")
	runBundle(t, clone, out, "agentyard/t-1", sha)
	if got, err := LandBundle(ctx, dir, filepath.Join(out, "result.bundle"), "agentyard/t-1"); err != nil || got != c2 {
		t.Errorf("fast-forward = %s %v", got, err)
	}
	// A rewritten branch isn't forced over the landed one.
	wgit(t, clone, "reset", "-q", "--hard", sha)
	wcommit(t, clone, "d")
	runBundle(t, clone, out, "agentyard/t-1", sha)
	if _, err := LandBundle(ctx, dir, filepath.Join(out, "result.bundle"), "agentyard/t-1"); err == nil {
		t.Error("a non-fast-forward landed")
	}
	if wgit(t, dir, "rev-parse", "agentyard/t-1") != c2 {
		t.Error("the landed branch moved")
	}
	// A bundle of another ref is refused.
	wgit(t, clone, "branch", "other")
	wgit(t, clone, "bundle", "create", "-q", filepath.Join(out, "x.bundle"), "refs/heads/other", "^"+sha)
	if _, err := LandBundle(ctx, dir, filepath.Join(out, "x.bundle"), "agentyard/t-1"); !errors.Is(err, ErrBundleRefs) {
		t.Errorf("other ref: %v", err)
	}
	// The branch gone: an error, not "no commits".
	wgit(t, clone, "checkout", "-q", "other")
	wgit(t, clone, "branch", "-q", "-D", "agentyard/t-1")
	if err := runBundle(t, clone, out, "agentyard/t-1", sha); err == nil {
		t.Error("bundle of a deleted branch succeeded")
	}
}
