package vcs

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/projectfs"
)

func agentGit(dir string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=agent@x", "GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=agent@x", "GIT_EDITOR=true")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %v: %v: %s", args, err, out)
	}
	return nil
}

// work is an agent's git for a while: every command it may run that takes a
// lock. It returns how many rounds it did, and what failed.
func work(d, wt string, until time.Time) (rounds int, failed []error) {
	do := func(args ...string) {
		if err := agentGit(d, args...); err != nil {
			failed = append(failed, err)
		}
	}
	for ; time.Now().Before(until) && len(failed) < 50; rounds++ {
		b := fmt.Sprintf("side-%d", rounds)
		_ = os.WriteFile(filepath.Join(d, "b.txt"), fmt.Appendf(nil, "%d\n", rounds), 0o644)
		do("commit", "-qam", "on main")
		do("switch", "-qc", b, "HEAD~1")
		_ = os.WriteFile(filepath.Join(d, "a.txt"), fmt.Appendf(nil, "%d\n", rounds), 0o644)
		do("add", "-A")
		do("commit", "-qm", "on side")
		do("rebase", "-q", "main")
		do("branch", "-f", "login", "HEAD")
		do("switch", "-q", "main")
		do("worktree", "add", "-q", wt, b)
		do("merge", "-q", "--no-edit", "--no-ff", b)
		do("worktree", "remove", "--force", wt)
		do("branch", "-qD", b)
		if rounds%3 == 0 {
			do("pack-refs", "--all")
			do("gc", "-q", "--prune=now")
		}
	}
	return rounds, failed
}

// TestReadsDontGetInTheWay: an agent's git never fails for what the app
// reads, however much of it, and what the app reads fails only for what has
// gone. AGENTYARD_BESIDE is for how long ("1m").
func TestReadsDontGetInTheWay(t *testing.T) {
	you(t)
	long := 4 * time.Second
	if d, err := time.ParseDuration(os.Getenv("AGENTYARD_BESIDE")); err == nil {
		long = d
	}
	d := repo(t)
	for i := range 600 {
		write(t, filepath.Join(d, "many", fmt.Sprint(i%50), fmt.Sprint(i)), fmt.Sprint(i))
	}
	run(t, d, "add", ".")
	run(t, d, "commit", "-qm", "many")
	run(t, d, "branch", "login")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	all := func(at string) func() error {
		return func() error {
			tr, err := Look(ctx, d, at, "")
			if err != nil {
				return err
			}
			if _, err := tr.List(ctx, "many"); err != nil {
				return err
			}
			if _, err := tr.Read(ctx, "a.txt"); err != nil {
				return err
			}
			if _, err := tr.Status(ctx); err != nil {
				return err
			}
			if _, err := tr.Change(ctx, "a.txt", "", false, at != ""); err != nil {
				return err
			}
			ns, err := tr.Names(ctx)
			if err != nil {
				return err
			}
			_, err = tr.Search(ctx, ns, projectfs.Query{Text: "nowhere"})
			return err
		}
	}
	reads := []struct {
		of string
		// mayFail: what it reads comes and goes
		mayFail bool
		fn      func() error
	}{
		{"the folder", false, all("")}, {"a branch", false, all("refs/heads/login")}, {"a worktree", true, all("worktree/wt")},
		{"the list", false, func() error { _, _, err := open(t, d).Places(ctx, ""); return err }},
	}
	var wg sync.WaitGroup
	var n atomic.Int64
	for _, r := range reads {
		wg.Go(func() {
			for ctx.Err() == nil {
				err := r.fn()
				if r.of == "the folder" && err != nil && err.Error() == "a.txt: no such file or directory" {
					err = nil // git replaces a file by deleting it first
				}
				if err != nil && ctx.Err() == nil && !r.mayFail {
					t.Errorf("%s: %v", r.of, err)
				}
				n.Add(1)
			}
		})
	}
	rounds, failed := work(d, filepath.Join(d, "wt"), time.Now().Add(long))
	stop()
	wg.Wait()
	t.Logf("%d rounds of the agent's, %d times everything was read", rounds, n.Load())
	for _, err := range failed {
		t.Errorf("the agent's git failed: %v", err)
	}
	err := filepath.WalkDir(filepath.Join(d, ".git"), func(p string, _ os.DirEntry, err error) error {
		if strings.HasSuffix(p, ".lock") {
			t.Errorf("a lock stayed: %s", p)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
}
