package editor_test

import (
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

const branches = "Branches: look at one, or switch"

// lookFor chooses what to look at, from the branch's button.
func lookFor(r *uitest.Rig, search string) {
	r.T.Helper()
	r.Click("Changes")
	r.Settle()
	r.Click(branches)
	if err := r.ChooseMenuItem("Look at another branch or worktree…"); err != nil {
		r.T.Fatal(err)
	}
	r.Settle()
	r.Type(search)
	r.Settle()
	r.Key(0, ui.KeyEnter)
	r.Settle()
}

// wrote are the calls that change a project.
func wrote(r *uitest.Rig) []string {
	return slices.DeleteFunc(r.Daemon.Calls(), func(c string) bool { return !strings.HasPrefix(c, "GitDo") && !strings.HasPrefix(c, "FileWrite") })
}

// Another branch is looked at while the agent works: its files and what it
// changed, with nothing that writes; what isn't saved in the folder is there
// on the way back.
func TestLookAtABranch(t *testing.T) {
	r := open(t, uitest.Options{Mesh: calm()}, "src/App.tsx")
	if c := r.App.PeekAgent("web"); c.State != state.Working {
		t.Fatalf("web is %s", c.State)
	}
	text, _ := r.AccessByRole(ui.RoleTextField, "src/App.tsx")
	r.ClickAt(text.Bounds.Center())
	r.Type("mine")
	r.Settle()

	r.Click("Changes")
	r.Settle()
	r.Click(branches)
	if err := r.ChooseMenuItem("Switch to main"); err == nil {
		t.Error("the folder's branch can be switched while the agent works")
	}
	r.Settle()
	r.Click(branches)
	if err := r.ChooseMenuItem("Look at another branch or worktree…"); err != nil {
		t.Fatal(err)
	}
	r.Settle()
	r.Has("Worktrees", "fix-css", "Branches", "Branches of remotes, as last fetched", "origin/dark-mode")
	r.Shots("look-pick")
	r.Type("DARK")
	r.Settle()
	r.Hasnt("fix-css")
	r.Key(0, ui.KeyEnter)
	r.Settle()

	r.Has("Looking at origin/dark-mode: read only", "Committed since main", "dark.css", "old.css")
	r.Hasnt("Commit message", "Stage them all", "Push", "Fetch", "Amend")
	r.Shots("look-changes")
	r.Click("src/main.tsx, modified")
	r.Settle()
	r.Has("committed since main", "main, where this left it", "its last commit")
	r.Hasnt("Stage")
	r.Shots("look-diff")
	r.Click("origin/dark-mode")
	r.Settle()
	r.Click("src")
	r.Settle()
	click(r, "main.tsx")
	r.Settle()
	d, ok := r.AccessByRole(ui.RoleTextField, "src/main.tsx")
	if !ok || !strings.Contains(d.Value, "dark.css") {
		t.Fatalf("the branch's file: %+v; on screen: %q", d, r.Texts())
	}
	r.Shots("look-file")
	r.ClickAt(d.Bounds.Center())
	r.Type("x")
	r.Key(ui.Cmd, ui.KeyS)
	r.Settle()
	if now, _ := r.AccessByRole(ui.RoleTextField, "src/main.tsx"); now.Value != d.Value {
		t.Errorf("it was changed: %q", now.Value)
	}

	r.Click("Back to the folder")
	r.Settle()
	r.Hasnt("Looking at")
	if d, _ := r.AccessByRole(ui.RoleTextField, "src/App.tsx"); !strings.Contains(d.Value, "mine") {
		t.Errorf("what wasn't saved: %q; on screen: %q", d.Value, r.Texts())
	}
	if c := wrote(r); len(c) > 0 {
		t.Errorf("asked for %q", c)
	}
}

// Finding a file, or a text, finds what's looked at; a file that's asked for
// in the folder shows the folder.
func TestLookIsWhatIsSearched(t *testing.T) {
	r := open(t, uitest.Options{Mesh: calm()})
	lookFor(r, "dark")
	r.Press(keys.GoFile)
	r.Settle()
	r.Type("dark")
	r.Settle()
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if d, ok := r.AccessByRole(ui.RoleTextField, "src/theme/dark.css"); !ok || !strings.Contains(d.Value, "color-scheme") {
		t.Errorf("found by name: %+v; on screen: %q", d, r.Texts())
	}
	r.Has("Looking at origin/dark-mode: read only")
	r.Press(keys.FindInFiles)
	r.Settle()
	r.Type("also dark")
	r.Until("found", func() bool { return r.HasText("README.md:3") })
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if d, ok := r.AccessByRole(ui.RoleTextField, "README.md"); !ok || !strings.Contains(d.Value, "also dark") {
		t.Errorf("found by text: %+v; on screen: %q", d, r.Texts())
	}
	s := r.Daemon.Searched()
	if last := s[len(s)-1]; last.Look != "refs/remotes/origin/dark-mode" {
		t.Errorf("searched %+v", last)
	}
	r.App.OpenFile.Set(&app.OpenFile{Agent: "web", Path: "README.md", Line: 3})
	r.Settle()
	r.Settle()
	r.Hasnt("Looking at")
	if d, ok := r.AccessByRole(ui.RoleTextField, "README.md"); !ok || !strings.Contains(d.Value, "npm run dev") {
		t.Errorf("the folder's: %+v; on screen: %q", d, r.Texts())
	}
}

// A worktree shows its folder, with what isn't committed there.
func TestLookAtAWorktree(t *testing.T) {
	r := open(t, uitest.Options{Mesh: calm()})
	lookFor(r, ".worktrees")
	r.Has("Looking at the worktree fix-css: read only", "Not committed", "grid.css", "Committed since main", "App.tsx")
	r.Hasnt("Stage them all", "Discard them all…", "Amend")
	r.Shots("look-worktree")
	r.Click("src/grid.css, untracked")
	r.Settle()
	r.Has("unstaged change")
	r.Hasnt("Stage")
	// From here to one that can't be shown: it says so, and stays.
	r.Click("Look at another branch")
	r.Settle()
	r.Has("on screen")
	r.Type("spike")
	r.Settle()
	r.Has("can't be shown: its folder isn't here")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Has("Can't look at the worktree spike", "Looking at the worktree fix-css: read only")
	// The list leads back too.
	command(r, "Look at another branch or worktree")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Hasnt("Looking at")
}

// What's looked at moves, and goes.
func TestLookAtWhatGoes(t *testing.T) {
	r := open(t, uitest.Options{Mesh: calm()})
	lookFor(r, "dark")
	const look = "refs/remotes/origin/dark-mode"
	r.App.OpenFile.Set(&app.OpenFile{Agent: "web", In: r.App.PeekPlace("web"), Path: "README.md"})
	r.Settle()
	set := func(fn func(l map[string]coretest.Look)) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			now := map[string]coretest.Look{}
			for k, v := range m.Looks["web"] {
				now[k] = v
			}
			fn(now)
			m.Looks = map[string]map[string]coretest.Look{"web": now}
		})
		r.Daemon.Gone(true) // as it comes back, all that's shown is read again
		r.Refresh()
		r.Daemon.Gone(false)
		r.Refresh()
	}
	set(func(l map[string]coretest.Look) {
		x := l[look]
		x.Files = map[string]string{"README.md": "# moved on\n\nwith more in it\n"}
		x.Status.Since = nil
		l[look] = x
	})
	r.Until("the new text", func() bool {
		d, _ := r.AccessByRole(ui.RoleTextField, "README.md")
		return strings.Contains(d.Value, "moved on")
	})
	r.Has("Nothing changed since main.")
	set(func(l map[string]coretest.Look) { delete(l, look) })
	r.Until("that it's gone", func() bool { return r.HasText("there's no branch dark-mode any more") })
	r.Shots("look-gone")
	if d, ok := r.AccessByRole(ui.RoleTextField, "README.md"); !ok || !strings.Contains(d.Value, "moved on") {
		t.Errorf("the open file went: %+v", d)
	}
	r.Click("Back to the folder")
	r.Settle()
	r.Has("Staged")
}

// Closing the editor asks about the folder's files though they're not on
// screen, and the next one shows the folder.
func TestCloseWhileLooking(t *testing.T) {
	r := open(t, uitest.Options{Mesh: calm()}, "src/App.tsx")
	text, _ := r.AccessByRole(ui.RoleTextField, "src/App.tsx")
	r.ClickAt(text.Bounds.Center())
	r.Type("mine")
	lookFor(r, "dark")
	var asked []native.Question
	r.Sys.Answer = func(q native.Question) int { asked = append(asked, q); return 0 }
	r.Press(keys.CloseWindow)
	r.Settle()
	if len(asked) != 1 || !strings.Contains(asked[0].Message, "without saving src/App.tsx") {
		t.Fatalf("asked %+v", asked)
	}
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	r.Hasnt("Looking at")
}

// A machine whose agentyard is older says so, and nothing of its folder is
// taken for the branch.
func TestLookOnAnOlderMachine(t *testing.T) {
	r := open(t, uitest.Options{Mesh: calm(), Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Places = nil
			m.Git["infra@devbox"] = control.GitStatus{Status: vcs.Status{Repo: true, Branch: "main"}}
		})
	}})
	command(r, "Look at another branch or worktree")
	r.Has("the daemon is older than this app")
	r.Key(0, ui.KeyEscape)
	r.Settle()
	r.App.ShowPane("infra@devbox", app.Editor)
	r.Settle()
	command(r, "Look at another branch or worktree")
	r.Has("devbox's agentyard is older than this one: update devbox in Machines")
	r.Shots("look-older")
}

// A long name in a narrow window leaves room for the way back.
func TestLookIsNarrow(t *testing.T) {
	const name = "feature/a-very-long-name-of-a-branch-that-says-all-of-what-it-is-about-and-then-some-more"
	r := open(t, uitest.Options{Mesh: calm(), Width: 760, Height: 600, Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Places = map[string][]vcs.Place{"web": {{Look: "refs/heads/" + name, Name: name}}}
			m.Looks = map[string]map[string]coretest.Look{"web": {"refs/heads/" + name: {Files: map[string]string{"README.md": "# web\n"},
				Status: vcs.Status{Repo: true, Branch: name, NoBase: "It has no commit in common with main on this machine, so what it changed can't be told."}}}}
		})
	}})
	lookFor(r, "very")
	r.Has("It has no commit in common with main on this machine")
	if x, ok := r.Find(": read only"); !ok || x.W < 50 {
		t.Errorf("that it's read only is cut: %v", x)
	}
	r.Shots("look-narrow")
	b, ok := r.Find("Back to the folder")
	if !ok || b.X+b.W > 760 || b.W < 60 {
		t.Errorf("the way back is at %v", b)
	}
	command(r, "Back to the project's folder")
	r.Hasnt("Looking at")
}

// A link in a page of another branch leads to that branch's file, not to the
// folder's.
func TestLinkInABranch(t *testing.T) {
	const look = "refs/remotes/origin/dark-mode"
	r := open(t, uitest.Options{Mesh: calm(), Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Files["web"]["docs/plan.md"] = "the folder's plan\n"
			m.Looks["web"][look].Files["help/start.md"] = "See [the plan](../docs/plan.md).\n"
			m.Looks["web"][look].Files["docs/plan.md"] = "the branch's plan\n"
		})
	}})
	lookFor(r, "dark")
	r.App.OpenFile.Set(&app.OpenFile{Agent: "web", In: r.App.PeekPlace("web"), Path: "help/start.md"})
	r.Settle()
	r.Click("Preview")
	r.Settle()
	link(r, "the plan")
	r.Has("Looking at origin/dark-mode: read only", "Close docs/plan.md")
	text, ok := r.AccessByRole(ui.RoleTextField, "docs/plan.md")
	if !ok || !strings.Contains(text.Value, "the branch's plan") {
		t.Errorf("the link opened %q", text.Value)
	}
}
