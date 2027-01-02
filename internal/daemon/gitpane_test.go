package daemon

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// testGitOverTheLink is TestLinkedDaemons' part for the git pane: A reads
// and writes y's repo on B over the link, and B refuses a write while y
// is in a turn. y is up on B (maybe still in the turn of an earlier part
// of the test); repo holds its folder.
func testGitOverTheLink(t *testing.T, ctx context.Context, a, b *Daemon, repo string) {
	t.Helper()
	global := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(global, []byte("[user]\n\tname = You\n\temail = you@example.invalid\n"), 0o600)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := filepath.Join(repo, "y")
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-qm", "base"}} {
		testkit.Git(t, dir, args...)
	}
	os.WriteFile(filepath.Join(dir, "change.txt"), []byte("from you\n"), 0o644)

	p := control.GitParams{Agent: "y@b"}
	ask := control.GitStatusParams{GitParams: p}
	stop := func() {
		t.Helper()
		if _, err := b.Broker.Hook("y", wire.HookParams{Event: "Stop", Input: json.RawMessage(`{}`)}, time.Now()); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			st, err := a.GitStatus(ctx, ask)
			if st.Writable {
				return
			}
			if time.Now().After(deadline) {
				live, _ := b.Broker.Live(ctx)
				t.Fatalf("timed out waiting for y's repo writable once it's idle: why %q, err %v; y on B: %+v", st.Why, err, live["y"])
			}
		}
	}
	stop()
	st, err := a.GitStatus(ctx, ask)
	if err != nil || !st.Repo || st.Branch != "main" || !st.Writable || len(st.Files) != 1 || st.Files[0].Path != "change.txt" {
		t.Fatalf("y@b's repo from A: %+v %v", st, err)
	}
	d, err := a.GitDiff(ctx, control.GitDiffParams{GitParams: p, Path: "change.txt"})
	if err != nil || d.Original != "" || d.Modified != "from you\n" {
		t.Errorf("a diff over the link: %+v %v", d, err)
	}

	// y in a turn: B refuses the write, and says why.
	raw, _ := json.Marshal(map[string]any{"prompt": "work"})
	if _, err := b.Broker.Hook("y", wire.HookParams{Event: "UserPromptSubmit", Input: raw}, time.Now()); err != nil {
		t.Fatal(err)
	}
	var last control.GitStatus
	var lastErr error
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		last, lastErr = a.GitStatus(ctx, ask)
		if !last.Writable && strings.Contains(last.Why, "may be using git") {
			break
		}
		if time.Now().After(deadline) {
			live, _ := b.Broker.Live(ctx)
			t.Fatalf("timed out waiting for y's repo read-only while it works: writable %v, why %q, err %v; y on B: %+v", last.Writable, last.Why, lastErr, live["y"])
		}
	}
	if _, err := a.GitDo(ctx, control.GitDoParams{GitParams: p, Op: control.GitStage, Paths: []string{"change.txt"}}); err == nil || !strings.Contains(err.Error(), "wait until it's idle") {
		t.Errorf("a stage while y works: %v", err)
	}
	testLookOverTheLink(t, ctx, a, dir)
	stop()

	st, err = a.GitDo(ctx, control.GitDoParams{GitParams: p, Op: control.GitStage, Paths: []string{"change.txt"}})
	if err != nil || len(st.Files) != 1 || st.Files[0].Index != "A" {
		t.Fatalf("stage over the link: %+v %v", st, err)
	}
	if _, err := a.GitDo(ctx, control.GitDoParams{GitParams: p, Op: control.GitCommit, Message: "from A"}); err != nil {
		t.Fatalf("commit over the link: %v", err)
	}
	out, _ := exec.Command("git", "-C", dir, "log", "-1", "--format=%an %s").Output()
	if got := strings.TrimSpace(string(out)); got != "You from A" {
		t.Errorf("the commit on B: %q", got)
	}
	// From the link, a project of B's only.
	if _, err := b.gitFromLink(ctx, "a", control.MethodGitStatus, json.RawMessage(`{"agent":"x@a"}`)); err == nil {
		t.Error("a git call from the link for another hop")
	}
}

// testLookOverTheLink looks at a branch and a worktree of y's repo on B, from
// A and while y works: all of it is read there, nothing is changed.
func testLookOverTheLink(t *testing.T, ctx context.Context, a *Daemon, dir string) {
	t.Helper()
	wt := filepath.Join(dir, ".trees", "login")
	testkit.Git(t, dir, "worktree", "add", "-q", "-b", "login", wt)
	write(t, filepath.Join(wt, "look.txt"), "lookfor on login\n")
	testkit.Git(t, wt, "add", "-A")
	testkit.Git(t, wt, "commit", "-qm", "login")
	write(t, filepath.Join(wt, "later.txt"), "lookfor, not committed\n")
	p := control.GitParams{Agent: "y@b"}
	st, err := a.GitStatus(ctx, control.GitStatusParams{GitParams: p, Places: true})
	var looks []string
	for _, x := range st.Places {
		looks = append(looks, x.Look+x.Why)
	}
	if want := "worktree/login refs/heads/login refs/heads/main"; err != nil || strings.Join(looks, " ") != want {
		t.Fatalf("what there is to look at: %v, %v", looks, err)
	}
	for look, files := range map[string]string{"refs/heads/login": "look.txt", "worktree/login": "later.txt look.txt"} {
		g, f := p, control.FileParams{Agent: "y@b", Look: look}
		g.Look = look
		st, err := a.GitStatus(ctx, control.GitStatusParams{GitParams: g})
		if err != nil || st.Writable || st.Branch != "login" || st.Base != "main" || len(st.Since) != 1 || st.Since[0].Path != "look.txt" {
			t.Errorf("%s: %+v, %v", look, st, err)
		}
		if d, err := a.GitDiff(ctx, control.GitDiffParams{GitParams: g, Path: "look.txt", Since: true}); err != nil || d.Original != "" || d.Modified != "lookfor on login\n" {
			t.Errorf("%s: its diff: %+v, %v", look, d, err)
		}
		if l, err := a.FileList(ctx, f); err != nil || !hasEntry(l, "look.txt") || hasEntry(l, "change.txt") {
			t.Errorf("%s: its files: %+v, %v", look, l, err)
		}
		if l, err := a.FileNames(ctx, f); err != nil || !slices.Contains(l.Files, "look.txt") || slices.Contains(l.Files, "change.txt") {
			t.Errorf("%s: its names: %+v, %v", look, l, err)
		}
		if l, err := a.FileSearch(ctx, control.FileSearchParams{FileParams: f, Query: control.FileQuery{Text: "lookfor"}}); err != nil || paths(l) != files {
			t.Errorf("%s: found in %q, %v", look, paths(l), err)
		}
		f.Path = "look.txt"
		r, err := a.FileRead(ctx, f)
		if err != nil || r.Content != "lookfor on login\n" {
			t.Errorf("%s: %+v, %v", look, r, err)
		}
		if st, err := a.FileStat(ctx, f); err != nil || !st.Exists || st.ID != r.ID {
			t.Errorf("%s: %+v, %v", look, st, err)
		}
		// Nothing is written there.
		if _, err := a.FileWrite(ctx, control.FileWriteParams{FileParams: f, Content: "x"}); err == nil || !strings.Contains(err.Error(), "only to look at") {
			t.Errorf("%s: a save: %v", look, err)
		}
		for _, op := range []string{control.GitStage, control.GitUnstage, control.GitDiscard, control.GitCommit, control.GitSwitch, control.GitFetch, control.GitPull, control.GitPush, control.GitUnlock} {
			if _, err := a.GitDo(ctx, control.GitDoParams{GitParams: g, Op: op, Paths: []string{"later.txt"}, Message: "x", Branch: "main"}); err == nil || !strings.Contains(err.Error(), "only to look at") {
				t.Errorf("%s: %s: %v", look, op, err)
			}
		}
	}
	testkit.Git(t, dir, "worktree", "remove", "--force", wt)
	testkit.Git(t, dir, "branch", "-D", "login")
}

// An agent has none of the app's calls: what it may ask for is the broker's.
func testNoAgentHasTheAppsCalls(t *testing.T, ctx context.Context, d *Daemon, agent string) {
	t.Helper()
	for _, m := range []string{control.MethodGitStatus, control.MethodGitDiff, control.MethodGitDo, control.MethodFileList, control.MethodFileRead, control.MethodFileStat, control.MethodFileWrite, control.MethodFileNames, control.MethodFileSearch} {
		if r, err := d.Broker.Call(ctx, agent, m, json.RawMessage(`{"agent":"backend","look":"refs/heads/main","places":true}`), nil); err == nil || !strings.Contains(err.Error(), "unknown method") {
			t.Errorf("an agent's %s: %v, %v", m, r, err)
		}
	}
}
