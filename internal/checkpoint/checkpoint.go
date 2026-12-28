// Package checkpoint records a project folder's state in git before an
// inbound task (PLAN.md §4.2 "Checkpoints"), so `agentyard rollback` can
// undo the task in one step. Project folders are host mounts, so VM
// checkpoints don't capture them; git does.
package checkpoint

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/guptap504/agentyard/internal/gitsafe"
)

// RefPrefix is where checkpoints live.
const RefPrefix = "refs/agentyard/checkpoints/"

// ErrNotRepo means the folder isn't in a git work tree.
var ErrNotRepo = errors.New("not a git work tree")

// Git takes checkpoints with the git CLI.
type Git struct{}

// None takes none: for a mesh whose folders hold nothing to go back to.
type None struct{}

func (None) Checkpoint(context.Context, string, string) (string, error) { return "", nil }
func (None) Changed(context.Context, string, string) (bool, error)      { return false, nil }

// Ref is the checkpoint ref for a task.
func Ref(task string) string { return RefPrefix + task }

// Checkpoint commits dir's current state, tracked and untracked files (but
// not ignored ones), to refs/agentyard/checkpoints/<task>, with HEAD as the
// parent. It uses a throwaway index, so the working tree, the index, HEAD
// and the branch are untouched. It returns the commit's SHA.
func (Git) Checkpoint(ctx context.Context, dir, task string) (string, error) {
	tree, head, err := snapshot(ctx, dir)
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree, "-m", "agentyard checkpoint before task " + task}
	if head != "" {
		args = append(args, "-p", head)
	}
	sha, err := git(ctx, dir, identity, args...)
	if err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, identity, "update-ref", Ref(task), sha); err != nil {
		return "", err
	}
	return sha, nil
}

// Changed reports whether dir's files, tracked and untracked (not ignored
// ones), differ from those of the checkpoint sha.
func (Git) Changed(ctx context.Context, dir, sha string) (bool, error) {
	was, err := git(ctx, dir, nil, "rev-parse", "--verify", "-q", sha+"^{tree}")
	if err != nil {
		return false, err
	}
	now, _, err := snapshot(ctx, dir)
	return now != was, err
}

// identity is the committer of agentyard's own commits.
var identity = []string{
	"GIT_AUTHOR_NAME=agentyard", "GIT_AUTHOR_EMAIL=checkpoint@agentyard.invalid",
	"GIT_COMMITTER_NAME=agentyard", "GIT_COMMITTER_EMAIL=checkpoint@agentyard.invalid",
}

// snapshot writes dir's current files, tracked and untracked (not
// ignored ones), as a tree, through a throwaway index so nothing the user
// sees changes. It returns the tree and HEAD ("" in a repo with no
// commits).
func snapshot(ctx context.Context, dir string) (tree, head string, err error) {
	if out, err := git(ctx, dir, nil, "rev-parse", "--is-inside-work-tree"); err != nil || out != "true" {
		return "", "", fmt.Errorf("checkpoint %s: %w", dir, ErrNotRepo)
	}
	tmp, err := os.MkdirTemp("", "agentyard-index-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmp)
	env := append([]string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}, identity...)
	head, herr := git(ctx, dir, env, "rev-parse", "--verify", "-q", "HEAD")
	if herr != nil {
		head = ""
	}
	if head != "" {
		if _, err := git(ctx, dir, env, "read-tree", "HEAD"); err != nil {
			return "", "", err
		}
	}
	// git add runs git status in each submodule, with that one's own config,
	// which the agent writes and nobody read: update-index takes its HEAD only.
	index, err := git(ctx, dir, env, "ls-files", "-s", "-z", "--", ".")
	if err != nil {
		return "", "", err
	}
	add, subs := []string{"add", "-A", "--", "."}, []string{"update-index", "--remove", "--replace", "--"}
	for e := range strings.SplitSeq(index, "\x00") {
		if at, p, ok := strings.Cut(e, "\t"); ok && strings.HasPrefix(at, "160000 ") {
			add, subs = append(add, ":(exclude,literal)"+p), append(subs, p)
		}
	}
	if _, err := git(ctx, dir, env, add...); err != nil {
		return "", "", err
	}
	if len(subs) > 4 {
		if _, err := git(ctx, dir, env, subs...); err != nil {
			return "", "", err
		}
	}
	tree, err = git(ctx, dir, env, "write-tree")
	return tree, head, err
}

func git(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	return gitsafe.Run(ctx, dir, env, args...)
}

// HasBranch reports whether dir's repo has the branch (run with the
// hardened git, as every host git call is).
func HasBranch(ctx context.Context, dir, branch string) bool {
	_, err := git(ctx, dir, nil, "rev-parse", "-q", "--verify", "refs/heads/"+branch)
	return err == nil
}

// UndoneRef is where Restore saves the state it replaced, so a rollback
// can be undone too: a commit of the files as they were (uncommitted ones
// included), whose parent is the HEAD they were on.
func UndoneRef(task string) string { return "refs/agentyard/undone/" + task }

// UndoCommand is the shell command that undoes a rollback of task in dir:
// the branch back to its old HEAD, then the files as they were, with
// nothing staged.
func UndoCommand(dir, task string) string {
	ref := UndoneRef(task)
	if runtime.GOOS == "windows" {
		// cmd and PowerShell read neither ~ nor '…', and Windows
		// PowerShell has no &&: one git per line, dir (a full path) in
		// double quotes, which no Windows path holds.
		d := `"` + dir + `"`
		return fmt.Sprintf("git -C %s reset -q --hard %s~1\n  git -C %s checkout %s -- .\n  git -C %s reset -q", d, ref, d, ref, d)
	}
	return fmt.Sprintf("git -C %s reset -q --hard %s~1 && git -C %s checkout %s -- . && git -C %s reset -q", quote(dir), ref, quote(dir), ref, quote(dir))
}

func quote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-~") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Preview is what a rollback of one task would undo.
type Preview struct {
	Checkpoint string   // the checkpoint commit
	Base       string   // HEAD when it was taken ("" in a repo with no commits then)
	Head       string   // HEAD now
	Branch     string   // the branch checked out now ("" when detached)
	Commits    []string // the commits since Base, newest first: "abc1234 subject"
	DiffStat   string   // git diff --stat from the checkpoint's files to the files now
	Files      int      // files that differ from the checkpoint
	Dirty      []string // uncommitted changes now (git status --porcelain), which the rollback replaces too
}

// Nothing reports whether the rollback would change nothing.
func (p Preview) Nothing() bool { return len(p.Commits) == 0 && p.Files == 0 && p.Head == p.Base }

// Preview says what Restore would undo for task, changing nothing.
func (Git) Preview(ctx context.Context, dir, task string) (Preview, error) {
	sha, err := git(ctx, dir, nil, "rev-parse", "--verify", "-q", Ref(task)+"^{commit}")
	if err != nil || sha == "" {
		return Preview{}, fmt.Errorf("no checkpoint for task %s in %s", task, dir)
	}
	p := Preview{Checkpoint: sha}
	if base, err := git(ctx, dir, nil, "rev-parse", "--verify", "-q", sha+"^"); err == nil {
		p.Base = base
	}
	tree, head, err := snapshot(ctx, dir)
	if err != nil {
		return p, err
	}
	p.Head = head
	if b, err := git(ctx, dir, nil, "symbolic-ref", "-q", "--short", "HEAD"); err == nil {
		p.Branch = b
	}
	if p.Base != "" && head != "" {
		out, err := git(ctx, dir, nil, "log", "--no-decorate", "--format=%h %s", p.Base+".."+head)
		if err != nil {
			return p, err
		}
		p.Commits = lines(out)
	}
	if p.DiffStat, err = git(ctx, dir, nil, "diff", "--stat=100", sha+"^{tree}", tree); err != nil {
		return p, err
	}
	names, err := git(ctx, dir, nil, "diff", "--name-only", sha+"^{tree}", tree)
	if err != nil {
		return p, err
	}
	p.Files = len(lines(names))
	status, err := git(ctx, dir, nil, "status", "--porcelain", "--ignore-submodules=dirty")
	if err != nil {
		return p, err
	}
	p.Dirty = lines(status)
	return p, nil
}

func lines(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// Restore puts dir back to the checkpoint taken before task (agentyard
// rollback): the branch moves back to the commit that was HEAD then, and
// the working tree gets the checkpoint's files, uncommitted changes
// included, with nothing staged. Ignored files are left alone. What it
// replaced is first saved at UndoneRef(task); it returns that commit.
func (g Git) Restore(ctx context.Context, dir, task string) (saved string, err error) {
	sha, err := git(ctx, dir, nil, "rev-parse", "--verify", "-q", Ref(task)+"^{commit}")
	if err != nil || sha == "" {
		return "", fmt.Errorf("no checkpoint for task %s in %s", task, dir)
	}
	if saved, err = g.Checkpoint(ctx, dir, "rollback-"+task); err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, nil, "update-ref", UndoneRef(task), saved); err != nil {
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
