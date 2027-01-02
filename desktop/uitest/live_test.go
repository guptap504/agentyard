package uitest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/native/nativetest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/features"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shell"
)

// watching is a fake system that watches folders for real, or can't.
type watching struct {
	*nativetest.Fake
	real    native.System
	no      bool
	changes atomic.Int64
}

func (w *watching) WatchFolder(ctx context.Context, dir string, changed func()) error {
	if w.no {
		return os.ErrInvalid
	}
	return w.real.WatchFolder(ctx, dir, func() { w.changes.Add(1); changed() })
}

// The editor and the git pane on a real daemon, with a mesh, a home and a
// repo of its own, watched and polled: AGENTYARD_LIVE is the agentyard binary
// to run. No agent starts.
func TestLiveEditor(t *testing.T) {
	bin := os.Getenv("AGENTYARD_LIVE")
	if bin == "" {
		t.Skip("AGENTYARD_LIVE isn't set")
	}
	root, err := os.MkdirTemp("", "ay") // short: the daemon's socket is in it
	if err != nil {
		t.Fatal(err)
	}
	root, _ = filepath.EvalSymlinks(root)
	t.Cleanup(func() { os.RemoveAll(root) })
	in := func(p ...string) string { return filepath.Join(append([]string{root}, p...)...) }
	for k, v := range map[string]string{"HOME": in("home"), "AGENTYARD_HOME": in("mesh"), "SMOLVM_DATA_DIR": in("smolvm"), "AGENTYARD_BIN": bin} {
		t.Setenv(k, v)
	}
	run := func(dir string, args ...string) string {
		t.Helper()
		c := exec.Command(args[0], args[1:]...)
		c.Dir = dir
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%q: %v\n%s", args, err, out)
		}
		return string(out)
	}
	put := func(p, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(in("home", ".gitconfig"), "[user]\n\tname = Test\n\temail = test@example.com\n[init]\n\tdefaultBranch = main\n")
	repo := in("repo")
	put(filepath.Join(repo, "a.txt"), "one\ntwo\n")
	put(filepath.Join(repo, "b.txt"), "b\n")
	put(filepath.Join(repo, "sub", "c.txt"), "c\n")
	run(repo, "git", "init", "-q")
	run(repo, "git", "add", ".")
	run(repo, "git", "commit", "-qm", "first")
	run(repo, "git", "worktree", "add", "-q", "-b", "tree", in("tree"))
	run(root, bin, "add", repo, "--name", "whole", "--isolation", "none", "--no-detect")
	run(root, bin, "add", in("tree"), "--name", "tree", "--isolation", "none", "--no-detect")
	t.Cleanup(func() { t.Logf("%s", run(root, bin, "down")) })

	for _, x := range []struct {
		agent, dir string
		no         bool
	}{{"whole", repo, false}, {"whole", repo, true}, {"tree", in("tree"), false}} {
		name := x.agent + map[bool]string{false: " watched", true: " polled"}[x.no]
		t.Run(name, func(t *testing.T) {
			sys := &watching{Fake: &nativetest.Fake{Answer: func(native.Question) int { return 0 }}, real: native.New(func() *mygo.Window { return nil }), no: x.no}
			c, err := core.NewHost(sys, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			kit.RegisterFonts()
			a := app.New(app.Options{Core: c})
			a.Features = features.All(a)
			sh := shell.New(a)
			c.SetFront(true)
			a.Start()
			c.Run()
			w := ui.NewTester(sh.View, 1320, 840)
			defer func() { c.Close(); a.Close(); sh.Close(); w.Close() }()
			until := func(what string, ok func() bool) time.Duration {
				t.Helper()
				from := time.Now()
				for !ok() {
					if time.Since(from) > 30*time.Second {
						t.Fatalf("waited for %s; on screen: %s", what, strings.Join(w.Texts(), " | "))
					}
					a.Drain()
					w.Frame()
					time.Sleep(5 * time.Millisecond)
				}
				d := time.Since(from)
				t.Logf("%-28s %v", what, d.Round(time.Millisecond))
				return d
			}
			has := func(s string) func() bool { return func() bool { return w.HasText(s) } }
			hasnt := func(s string) func() bool { return func() bool { return !w.HasText(s) } }
			click := func(s string) {
				t.Helper()
				if err := w.Click(s); err != nil {
					t.Fatal(err)
				}
			}
			edit := func() { // the file takes the keyboard
				t.Helper()
				a.OpenFile.Set(&app.OpenFile{Agent: x.agent, Path: "a.txt", Line: 1})
				until("the file has the keyboard", func() bool { return a.OpenFile.Peek() == nil && !w.Focused("Changes") })
				for range 5 {
					a.Drain()
					w.Frame()
				}
			}
			until("the agent", func() bool { return a.PeekAgent(x.agent) != nil })
			if a.PeekAgent(x.agent).Path == nil {
				t.Fatal("no path")
			}
			a.ShowPane(x.agent, app.Editor)
			until("the files", has("a.txt"))
			click("a.txt")
			until("the file", has("Ln 1, Col 1"))
			click("Changes")
			until("the repo", has("No changes."))

			// Nothing that git status does counts as a change.
			time.Sleep(1500 * time.Millisecond)
			a.Drain()
			w.Frame()
			before := sys.changes.Load()
			for range 5 {
				if _, err := c.GitStatus(x.agent, ""); err != nil {
					t.Fatal(err)
				}
				time.Sleep(300 * time.Millisecond)
			}
			if n := sys.changes.Load() - before; n != 0 {
				t.Errorf("git status made %d changes: it loops", n)
			}

			put(filepath.Join(x.dir, "a.txt"), "one\ntwo\nthree\n")
			until("a change elsewhere", has("a.txt, modified"))
			edit()
			w.Type("mine ")
			until("it's unsaved", has("unsaved"))
			run(x.dir, "git", "add", "a.txt") // only the index changes
			until("the index", has("Staged"))
			edit()
			w.Key(ui.Cmd, ui.KeyS)
			until("a save", hasnt("unsaved"))
			if b, _ := os.ReadFile(filepath.Join(x.dir, "a.txt")); string(b) != "mine one\ntwo\nthree\n" {
				t.Errorf("saved %q", b)
			}
			w.Type("more ")
			until("it's unsaved", has("unsaved"))
			put(filepath.Join(x.dir, "a.txt"), "theirs\n")
			until("a clash", has("changed on disk too"))
			click("Keep yours")
			until("yours kept", hasnt("changed on disk too"))

			click("Stage them all")
			until("staged", hasnt("Stage them all"))
			if err := w.Focus("Commit message"); err != nil {
				t.Fatal(err)
			}
			w.Type("second")
			until("a commit", func() bool { // once the staging, seen done already, has answered
				w.Key(ui.Cmd, ui.KeyEnter)
				return w.HasText("No changes.")
			})
			if got := run(x.dir, "git", "log", "-1", "--format=%s %an"); got != "second Test\n" {
				t.Errorf("the commit: %q", got)
			}
			run(x.dir, "git", "checkout", "-q", "-b", "elsewhere-"+strings.ReplaceAll(name, " ", "-")) // only HEAD
			until("another branch", has("elsewhere-"+strings.ReplaceAll(name, " ", "-")))
			put(filepath.Join(x.dir, "b.txt"), "changed\n")
			until("another change", has("b.txt, modified"))
			click("b.txt, modified")
			until("its diff", has("the file now"))
			click("Discard them all…")
			until("discarded", has("No changes."))
			if b, _ := os.ReadFile(filepath.Join(x.dir, "b.txt")); string(b) != "b\n" {
				t.Errorf("b.txt is %q", b)
			}
			run(x.dir, "git", "reset", "-q", "--hard", "HEAD~1")
		})
	}
}
