package daemon

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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
	stop := func() {
		t.Helper()
		if _, err := b.Broker.Hook("y", wire.HookParams{Event: "Stop", Input: json.RawMessage(`{}`)}, time.Now()); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			st, err := a.GitStatus(ctx, p)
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
	st, err := a.GitStatus(ctx, p)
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
		last, lastErr = a.GitStatus(ctx, p)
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
