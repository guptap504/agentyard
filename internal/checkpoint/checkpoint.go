// Package checkpoint records a project folder's state in git before an
// inbound task (PLAN.md §4.2 "Checkpoints"), so `smolmesh rollback` can
// undo the task in one step. Project folders are host mounts, so VM
// checkpoints don't capture them; git does.
package checkpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// RefPrefix is where checkpoints live.
const RefPrefix = "refs/smolmesh/checkpoints/"

// ErrNotRepo means the folder isn't in a git work tree.
var ErrNotRepo = errors.New("not a git work tree")

// Git takes checkpoints with the git CLI.
type Git struct{}

// Ref is the checkpoint ref for a task.
func Ref(task string) string { return RefPrefix + task }

// Checkpoint commits dir's current state, tracked and untracked files (but
// not ignored ones), to refs/smolmesh/checkpoints/<task>, with HEAD as the
// parent. It uses a throwaway index, so the working tree, the index, HEAD
// and the branch are untouched. It returns the commit's SHA.
func (Git) Checkpoint(ctx context.Context, dir, task string) (string, error) {
	if out, err := git(ctx, dir, nil, "rev-parse", "--is-inside-work-tree"); err != nil || out != "true" {
		return "", fmt.Errorf("checkpoint %s: %w", dir, ErrNotRepo)
	}
	tmp, err := os.MkdirTemp("", "smolmesh-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	env := []string{
		"GIT_INDEX_FILE=" + filepath.Join(tmp, "index"),
		"GIT_AUTHOR_NAME=smolmesh", "GIT_AUTHOR_EMAIL=checkpoint@smolmesh.invalid",
		"GIT_COMMITTER_NAME=smolmesh", "GIT_COMMITTER_EMAIL=checkpoint@smolmesh.invalid",
	}
	head, err := git(ctx, dir, env, "rev-parse", "--verify", "-q", "HEAD")
	hasHead := err == nil && head != ""
	if hasHead {
		if _, err := git(ctx, dir, env, "read-tree", "HEAD"); err != nil {
			return "", err
		}
	}
	if _, err := git(ctx, dir, env, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	tree, err := git(ctx, dir, env, "write-tree")
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree, "-m", "smolmesh checkpoint before task " + task}
	if hasHead {
		args = append(args, "-p", head)
	}
	sha, err := git(ctx, dir, env, args...)
	if err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, env, "update-ref", Ref(task), sha); err != nil {
		return "", err
	}
	return sha, nil
}

func git(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// RollbackRef is where Restore saves the state it replaced, so a rollback
// can be undone too.
func RollbackRef(task string) string { return "refs/smolmesh/rollbacks/" + task }

// Restore puts dir back to the checkpoint taken before task (smolmesh
// rollback): the branch moves back to the commit that was HEAD then, and
// the working tree gets the checkpoint's files, uncommitted changes
// included, with nothing staged. Ignored files are left alone. What it
// replaced is first saved at RollbackRef(task); it returns that commit.
func (g Git) Restore(ctx context.Context, dir, task string) (saved string, err error) {
	sha, err := git(ctx, dir, nil, "rev-parse", "--verify", "-q", Ref(task)+"^{commit}")
	if err != nil || sha == "" {
		return "", fmt.Errorf("no checkpoint for task %s in %s", task, dir)
	}
	if saved, err = g.Checkpoint(ctx, dir, "rollback-"+task); err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, nil, "update-ref", RollbackRef(task), saved); err != nil {
		return "", err
	}
	_, _ = git(ctx, dir, nil, "update-ref", "-d", Ref("rollback-"+task))
	if parent, err := git(ctx, dir, nil, "rev-parse", "--verify", "-q", sha+"^"); err == nil && parent != "" {
		if _, err := git(ctx, dir, nil, "reset", "-q", "--hard", parent); err != nil {
			return saved, err
		}
	}
	if _, err := git(ctx, dir, nil, "clean", "-q", "-fd"); err != nil {
		return saved, err
	}
	if _, err := git(ctx, dir, nil, "checkout", sha, "--", "."); err != nil {
		return saved, err
	}
	_, err = git(ctx, dir, nil, "reset", "-q")
	return saved, err
}
