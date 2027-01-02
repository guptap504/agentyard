package changes_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/vcs"
)

// open is web's git pane, with web idle unless change says otherwise.
func open(t *testing.T, change ...func(m *coretest.Mesh)) *uitest.Rig {
	t.Helper()
	r := uitest.New(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.SetState("web", state.Idle, "")
		for _, fn := range change {
			r.Daemon.Update(fn)
		}
	}})
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	r.Click("Changes")
	return r
}

func git(fn func(g *control.GitStatus)) func(m *coretest.Mesh) {
	return func(m *coretest.Mesh) {
		g := m.Git["web"]
		g.Files = slices.Clone(g.Files)
		fn(&g)
		m.Git["web"] = g
	}
}

func again(r *uitest.Rig) { r.Sys.FolderChanged(); r.Settle() }

func writes(r *uitest.Rig) []string {
	return slices.DeleteFunc(r.Daemon.Calls(), func(c string) bool { return !strings.HasPrefix(c, "GitDo") })
}

func answer(r *uitest.Rig, i int) *[]native.Question {
	var asked []native.Question
	r.Sys.Answer = func(q native.Question) int { asked = append(asked, q); return i }
	return &asked
}

func TestStageUnstageDiscard(t *testing.T) {
	r := open(t)
	r.Has("login-form", "↑1", "Staged", "Login.tsx", "Login.css", "App.tsx", "src/login")
	r.Shots("changes")
	if err := r.Hover("src/App.tsx, modified"); err != nil {
		t.Fatal(err)
	}
	r.Click("Stage them all")
	r.Called("GitDo web stage src/App.tsx src/login/Login.css")
	r.Click("Unstage them all")
	asked := answer(r, 1)
	r.Click("Discard them all…")
	if q := (*asked)[0]; q.Message != "Discard 3 files' changes?" || !strings.Contains(q.Detail, "This can't be undone.") || q.Buttons[q.Destructive] != "Discard" {
		t.Errorf("asked %+v", q)
	}
	r.Has("App.tsx")
	answer(r, 0)
	r.Click("Discard them all…")
	r.Has("No changes.")
}

// Both names of a rename go back.
func TestUnstageRename(t *testing.T) {
	r := open(t, git(func(g *control.GitStatus) {
		g.Files = []vcs.File{{Path: "b.txt", Orig: "a.txt", Index: "R", Work: " "}}
	}))
	r.Click("b.txt, renamed from a.txt")
	r.Has("Renamed from a.txt. The text is the same.")
	r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"]["b.txt"] = "one\ntwo\n" })
	again(r)
	r.Has("HEAD (a.txt)", "staged change", "staged")
	r.Click("Unstage")
	r.Called("GitDo web unstage b.txt a.txt")
}

func TestCommit(t *testing.T) {
	r := open(t)
	if err := r.Focus("Commit message"); err != nil {
		t.Fatal(err)
	}
	r.Key(ui.Cmd, ui.KeyEnter) // no message yet
	r.Settle()
	r.Type("Add the login form")
	r.Settle()
	release := r.Daemon.Hold("GitDo")
	r.Key(ui.Cmd, ui.KeyEnter)
	r.Frame()
	r.Frame()
	r.Has("Committing…")
	release()
	r.Until("the commit", func() bool { return !r.HasText("Staged") })
	r.Called("GitDo web commit Add the login form")
	if n := len(writes(r)); n != 1 {
		t.Errorf("calls %q", writes(r))
	}
	r.Click("Amend")
	r.Click("Amend the commit")
	r.Called("GitDo web commit")
}

func TestFailureKeepsTheMessage(t *testing.T) {
	r := open(t)
	if err := r.Focus("Commit message"); err != nil {
		t.Fatal(err)
	}
	r.Type("Mine")
	r.Daemon.Fail("GitDo", errors.New("tell git who you are"))
	r.Click("Commit")
	r.Has("Not committed", "tell git who you are", "Mine")
}

func TestBranchesAndSync(t *testing.T) {
	r := open(t, git(func(g *control.GitStatus) {
		g.Behind = 2
		g.PushURL = "https://me:token@example.com/acme/web.git and https://me:token@example.org/b"
	}))
	asked := answer(r, 0)
	r.Click("Push")
	if q := (*asked)[0]; q.Message != "Push login-form to origin/login-form?" || q.Detail != "To https://example.com/acme/web.git and https://example.org/b, with your own git login on this computer." {
		t.Errorf("asked %+v", q)
	}
	r.Has("Pushed login-form")
	r.Click("Pull")
	r.Has("Pulled")
	r.Click("Fetch")
	r.Called("GitDo web push", "GitDo web pull", "GitDo web fetch")
	r.Click("Branches: look at one, or switch")
	if err := r.ChooseMenuItem("Switch to main"); err != nil {
		t.Fatal(err)
	}
	r.Settle()
	r.Called("GitDo web switch main")
	r.Click("Branches: look at one, or switch")
	if err := r.ChooseMenuItem("New branch…"); err != nil {
		t.Fatal(err)
	}
	r.Settle()
	r.Type("fix")
	r.Shots("changes-branch")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Called("GitDo web switch fix")
	r.Hasnt("Make")
}

// While the agent works nothing may be written, and the pane says why; it
// may again as soon as the agent stops, though no file changed.
func TestWritesWaitForTheAgent(t *testing.T) {
	r := open(t)
	r.Hasnt("web is working")
	r.Daemon.SetState("web", state.Working, "")
	r.Refresh()
	r.Has("web is working.")
	r.Shots("changes-working")
	for _, x := range []string{"Stage them all", "Push", "Commit", "Fetch"} {
		_ = r.Tester.Click(x)
	}
	r.Settle()
	if c := writes(r); len(c) > 0 {
		t.Errorf("asked for %q", c)
	}
	r.Daemon.SetState("web", state.Idle, "")
	r.Refresh()
	r.Hasnt("web is working.")
	r.Click("Stage them all")
	r.Called("GitDo web stage src/App.tsx src/login/Login.css")
}

func TestConflictsAndNotes(t *testing.T) {
	r := open(t, git(func(g *control.GitStatus) {
		g.Op, g.Locked, g.Truncated = "merge", true, true
		g.Files = append(g.Files, vcs.File{Path: "src/main.tsx", Index: "U", Work: "U", Conflict: true}, vcs.File{Path: "old.go", Index: " ", Work: "D"})
	}))
	r.Has("Merge conflicts", "A merge is in progress: fix the conflicts", "it has an index.lock", "only the first 5000 changed files")
	r.Click("src/main.tsx, a merge conflict")
	r.Has("conflict", "HEAD", "the file now")
	r.Shots("changes-conflict")
	asked := answer(r, 0)
	r.Click("Remove it…")
	if (*asked)[0].Message != "Remove the repo's index.lock?" {
		t.Errorf("asked %+v", *asked)
	}
	r.Called("GitDo web unlock")
}

func TestDiff(t *testing.T) {
	r := open(t)
	r.Click("src/App.tsx, modified")
	r.Until("the diff", func() bool { return r.HasText("unstaged change") && !r.HasText("comparing…") })
	r.Has("HEAD", "the file now", "Stage", "+0 −1")
	r.Shots("changes-diff")
	r.Click("How the diff shows")
	if err := r.ChooseMenuItem("Unified"); err != nil {
		t.Fatal(err)
	}
	r.Settle()
	r.Hasnt("the file now")
	r.Shots("changes-unified")
	// The agent goes on writing: it follows.
	r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"]["src/App.tsx"] = "one\ntwo\nthree\n" })
	again(r)
	r.Until("the new diff", func() bool { return !r.HasText("comparing…") })
	// It's put back, then the pane says so.
	r.Daemon.Update(git(func(g *control.GitStatus) { g.Files = g.Files[:1] }))
	again(r)
	r.Has("It's no longer changed.")
	r.Press(keys.CloseWindow) // the diff first
	r.Hasnt("It's no longer changed.")
	r.Has("No file open")
	r.Click("src/login/Login.tsx, added")
	r.Has("staged change")
	r.Click("Open the file")
	r.Has("Ln 1, Col 1")
}

func TestNoRepoAndErrors(t *testing.T) {
	r := open(t, func(m *coretest.Mesh) { m.Git["web"] = control.GitStatus{} })
	r.Has("This folder isn't in a git repository.")

	r = uitest.New(t, uitest.Options{Before: func(r *uitest.Rig) { r.Daemon.Fail("GitStatus", errors.New("git isn't installed\u202e")) }})
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	r.Click("Changes")
	r.Has("git isn't installed[U+202E]")
	r.Daemon.Fail("GitStatus", nil)
	again(r)
	r.Has("login-form")
	// What was read stays beside a later error.
	r.Daemon.Fail("GitStatus", errors.New("the daemon is away"))
	again(r)
	r.Has("login-form", "the daemon is away")
}

func TestAgentElsewhere(t *testing.T) {
	r := uitest.New(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Git["infra@devbox"] = control.GitStatus{Repo: true, Branch: "main", Head: "abc", Remote: "origin", PushURL: "git@example.com:a/b"}
			m.Files["infra@devbox"] = map[string]string{"main.tf": "x"}
		})
	}})
	r.App.ShowPane("infra@devbox", app.Editor)
	r.Until("its files", func() bool { return r.HasText("main.tf") })
	r.Click("Changes")
	asked := answer(r, 1)
	r.Click("Push")
	if q := (*asked)[0]; q.Message != "Push main to origin/main?" || q.Detail != "To git@example.com:a/b, with your own git login on devbox." {
		t.Errorf("asked %+v", q)
	}
}

// While the app's own write is under way, the repo's lock is that write's:
// it isn't said to be another git's.
func TestLockOfItsOwnWrite(t *testing.T) {
	r := open(t, git(func(g *control.GitStatus) { g.Locked = true }))
	r.Has("it has an index.lock")
	release := r.Daemon.Hold("GitDo")
	if err := r.Tester.Click("Stage them all"); err != nil {
		t.Fatal(err)
	}
	r.Frame()
	r.Frame()
	r.Hasnt("it has an index.lock")
	release()
	r.Until("the write's end", func() bool { return r.HasText("it has an index.lock") })
}

// A merge whose conflicts all went our way leaves nothing staged, and still
// has to be committed.
func TestCommitMergeWithNothingStaged(t *testing.T) {
	r := open(t, git(func(g *control.GitStatus) { g.Files, g.Op = nil, "merge" }))
	if err := r.Focus("Commit message"); err != nil {
		t.Fatal(err)
	}
	r.Type("Merge")
	r.Settle()
	r.Click("Commit")
	r.Called("GitDo web commit Merge")
}

// The daemon is told what the user saw as they asked.
func TestWritesSayWhatWasSeen(t *testing.T) {
	r := open(t, git(func(g *control.GitStatus) {
		g.PushURL = "https://example.com/web.git"
		g.Files = append(g.Files, vcs.File{Path: "new.txt", Index: " ", Work: "?"})
	}))
	answer(r, 0)
	seen := func() *vcs.Seen {
		var s *vcs.Seen
		r.Daemon.Update(func(m *coretest.Mesh) { s = m.GitDid[len(m.GitDid)-1].Seen })
		return s
	}
	r.Click("Push")
	if s := seen(); s == nil || s.Branch != "login-form" || s.PushURL != "https://example.com/web.git" {
		t.Errorf("a push: %+v", s)
	}
	r.Click("Discard them all…")
	if s := seen(); s == nil || !s.Discard || !slices.Contains(s.Untracked, "new.txt") || slices.Contains(s.Untracked, "src/App.tsx") {
		t.Errorf("a discard: %+v", s)
	}
	r.Click("Amend")
	r.Click("Amend the commit")
	if s := seen(); s == nil || s.Head == "" {
		t.Errorf("an amend: %+v", s)
	}
}

func TestClosingTheEditorKeepsTheMessage(t *testing.T) {
	r := open(t)
	if err := r.Focus("Commit message"); err != nil {
		t.Fatal(err)
	}
	r.Type("Half a message")
	r.Settle()
	r.App.CloseTab("web", app.Tab{Pane: app.Editor})
	r.Settle()
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	r.Click("Changes")
	r.Has("Half a message")
}
