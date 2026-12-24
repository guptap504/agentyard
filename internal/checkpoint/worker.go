package checkpoint

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/gitsafe"
)

// An ephemeral project's workers (PLAN.md §2, spike P10) each
// work in a `git clone --shared` of the project. Every host git call here
// goes through git(), so the repo's command-running config keys are off
// (safe.go). The host never runs git in a clone once its worker's VM has
// started: the clone's .git is the worker's to write. Results come back as
// a git bundle, which is data only.

// BaseHead is the default worker base: the project's current HEAD.
const BaseHead = "head"

// WorkerBase resolves a worker's base in the project dir ("head" or a ref)
// to a commit, and says whether the checkout has uncommitted changes
// (tracked or untracked), which a clone doesn't carry.
func WorkerBase(ctx context.Context, dir, base string) (sha string, dirty bool, err error) {
	if out, err := git(ctx, dir, nil, "rev-parse", "--is-inside-work-tree"); err != nil || out != "true" {
		return "", false, fmt.Errorf("%s: %w, so it can't have ephemeral workers", dir, ErrNotRepo)
	}
	ref := base
	if ref == "" || ref == BaseHead {
		ref = "HEAD"
	}
	sha, err = git(ctx, dir, nil, "rev-parse", "--verify", "-q", "--end-of-options", ref+"^{commit}")
	if err != nil || sha == "" {
		if ref == "HEAD" {
			return "", false, fmt.Errorf("%s has no commits yet, so a worker has nothing to start from: commit first", dir)
		}
		return "", false, fmt.Errorf("ephemeral base %q isn't a commit in %s", base, dir)
	}
	st, err := git(ctx, dir, nil, "status", "--porcelain", "--ignore-submodules")
	if err != nil {
		return "", false, err
	}
	return sha, st != "", nil
}

// CloneWorker makes dst a `git clone --shared` of the project dir, checked
// out on a new branch at base. dst must not exist. It returns the object
// store the clone borrows from (its alternates), which the worker's VM
// mounts read-only: at the same path, or at guest when that's set (a
// Windows host's), which the clone's alternates then name, for the VM's
// git; Alternates still reads the host's path.
func CloneWorker(ctx context.Context, dir, dst, branch, base, guest string) (objects string, err error) {
	if _, err := os.Lstat(dst); err == nil {
		return "", fmt.Errorf("worker workspace %s exists already", dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", err
	}
	// The clone keeps the repo's bytes as committed (no autocrlf): its
	// VM's git, on Linux, would commit what a Windows checkout's CRLF made.
	args := []string{"clone", "--shared", "--no-checkout", "-q", "-c", "core.autocrlf=false"}
	if guest != "" {
		// A Windows host's: the VM sees every file as 0755 (NTFS keeps no
		// mode), so its git must not commit modes.
		args = append(args, "-c", "core.filemode=false")
	}
	if _, err := git(ctx, dir, []string{gitsafe.LocalOnly}, append(args, "--", dir, dst)...); err != nil {
		os.RemoveAll(dst)
		return "", err
	}
	if _, err := git(ctx, dst, nil, "checkout", "-q", "-b", branch, base); err != nil {
		os.RemoveAll(dst)
		return "", err
	}
	if objects, err = Alternates(dst); err != nil {
		os.RemoveAll(dst)
		return "", err
	}
	if guest != "" {
		info := filepath.Join(dst, ".git", "objects", "info")
		err := os.WriteFile(filepath.Join(dst, ".git", hostObjectsFile), []byte(objects+"\n"), 0o600)
		if err == nil {
			err = os.WriteFile(filepath.Join(info, "alternates"), []byte(guest+"\n"), 0o644)
		}
		if err != nil {
			os.RemoveAll(dst)
			return "", err
		}
	}
	return objects, nil
}

// hostObjectsFile, in a worker clone's .git, holds the host's path of the
// object store its alternates name by the VM's path.
const hostObjectsFile = "agentyard-host-objects"

// Alternates is the object store a clone made by CloneWorker borrows from.
// It reads the file agentyard's own clone wrote, before any VM runs.
func Alternates(clone string) (string, error) {
	if b, err := os.ReadFile(filepath.Join(clone, ".git", hostObjectsFile)); err == nil {
		if p := strings.TrimSpace(string(b)); filepath.IsAbs(p) {
			return filepath.Clean(p), nil
		}
	}
	f, err := os.Open(filepath.Join(clone, ".git", "objects", "info", "alternates"))
	if err != nil {
		return "", fmt.Errorf("worker workspace %s: %w", clone, err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" && !strings.HasPrefix(line, "#") {
			if !filepath.IsAbs(line) {
				return "", fmt.Errorf("worker workspace %s borrows from a relative path %q", clone, line)
			}
			return filepath.Clean(line), nil
		}
	}
	return "", fmt.Errorf("worker workspace %s has no alternates", clone)
}

// ErrBundleRefs means a bundle doesn't hold exactly the branch it should.
var ErrBundleRefs = errors.New("the bundle doesn't hold just the worker's branch")

// LandBundle verifies a worker's bundle against the project dir and
// fetches its branch into the project as the same branch: a new branch,
// or a fast-forward of one landed before. The checkout, the index and
// HEAD are never touched. It returns the branch's commit.
func LandBundle(ctx context.Context, dir, bundle, branch string) (string, error) {
	ref := "refs/heads/" + branch
	// verify checks the bundle's prerequisites (the base) are in the repo.
	if _, err := git(ctx, dir, nil, "bundle", "verify", "-q", bundle); err != nil {
		return "", err
	}
	heads, err := git(ctx, dir, nil, "bundle", "list-heads", bundle)
	if err != nil {
		return "", err
	}
	var refs []string
	for line := range strings.SplitSeq(heads, "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			refs = append(refs, f[1])
		}
	}
	if len(refs) != 1 || refs[0] != ref {
		return "", fmt.Errorf("%w: it has %q, want %s", ErrBundleRefs, refs, ref)
	}
	// The objects come from the worker: check them as a fetch from a
	// stranger would, and run no maintenance in the user's repo.
	if _, err := git(ctx, dir, []string{gitsafe.LocalOnly}, "-c", "transfer.fsckObjects=true", "-c", "gc.auto=0", "-c", "maintenance.auto=false",
		"fetch", "-q", "--no-tags", "--no-write-fetch-head", "--", bundle, ref+":"+ref); err != nil {
		return "", err
	}
	return git(ctx, dir, nil, "rev-parse", "--verify", "-q", ref)
}

// BundleScript is what a worker's VM runs (as the agent user, in
// /workspace) to bundle its commits for LandBundle: the branch's commits
// since base, in /out/result.bundle. With no new commits it writes
// /out/none instead; with the branch gone it fails (exit 3), so its work
// isn't taken for none. Arguments: the branch, the base commit.
var BundleScript = []string{"sh", "-c", `cd /workspace || exit 1
rm -f /out/result.bundle /out/none
git rev-parse -q --verify "refs/heads/$1^{commit}" >/dev/null || { echo "branch $1 is gone from /workspace" >&2; exit 3; }
if [ -z "$(git rev-list -n 1 "refs/heads/$1" "^$2" --)" ]; then
  : > /out/none
  exit 0
fi
git bundle create -q /out/result.bundle "refs/heads/$1" "^$2"`, "agentyard-bundle"}
