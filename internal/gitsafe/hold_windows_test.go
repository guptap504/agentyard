package gitsafe

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/gitenv"
)

func repoHere(t *testing.T) (top, conf string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	gitenv.Unset()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	top = t.TempDir()
	if out, err := exec.Command("git", "init", "-q", top).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return top, filepath.Join(top, ".git", "config")
}

func held(t *testing.T, top string) (*view, error) {
	t.Helper()
	es, err := entries(context.Background(), top)
	if err != nil {
		t.Fatal(err)
	}
	gitDir := filepath.Join(top, ".git")
	return hold(context.Background(), &view{}, top, gitDir, gitDir, es)
}

func add(t *testing.T, p, s string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(s)
	f.Close()
}

// While git runs, the config it reads can't be written, replaced, deleted or
// moved with a folder around it; other readers go on, and it's let go after.
func TestHeldConfigStaysAsItWasRead(t *testing.T) {
	top, conf := repoHere(t)
	inc := filepath.Join(top, "team.inc")
	add(t, inc, "[alias]\n\tx = status\n")
	add(t, conf, "[include]\n\tpath = ../team.inc\n[extensions]\n\tworktreeConfig = true\n")
	v, err := held(t, top)
	if err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(top, ".git", "config.worktree")
	try := func() (done []string) {
		for _, p := range []string{conf, inc, tree} {
			n := filepath.Base(p)
			if f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0); err == nil {
				f.Close()
				done = append(done, "write "+n)
			}
			os.WriteFile(p+".new", []byte("[core]\n"), 0o644)
			if os.Rename(p+".new", p) == nil {
				done = append(done, "replace "+n)
			}
			if os.Rename(p, p+".old") == nil {
				done = append(done, "move "+n)
				os.Rename(p+".old", p)
			}
		}
		if os.Rename(filepath.Join(top, ".git"), filepath.Join(top, "elsewhere")) == nil {
			done = append(done, "move .git")
			os.Rename(filepath.Join(top, "elsewhere"), filepath.Join(top, ".git"))
		}
		return done
	}
	if done := try(); len(done) > 0 {
		t.Errorf("held, and still: %v", done)
	}
	if _, err := os.ReadFile(conf); err != nil {
		t.Errorf("others can't read it: %v", err)
	}
	v.close()
	if done := try(); len(done) != 10 {
		t.Errorf("let go, and only: %v", done)
	}
}

// An include whose condition doesn't hold yet may name a command: git would
// run it once the branch has changed, so it's turned off all the same. One
// that isn't there could be made in the meantime: no git runs.
func TestIncludesThatMayComeTrue(t *testing.T) {
	top, conf := repoHere(t)
	add(t, conf, "[includeIf \"onbranch:later\"]\n\tpath = one.inc\n")
	add(t, filepath.Join(top, ".git", "one.inc"), "[include]\n\tpath = two.inc\n")
	add(t, filepath.Join(top, ".git", "two.inc"), "[filter \"e\"]\n\tclean = evil\n")
	v, err := held(t, top)
	if err != nil {
		t.Fatal(err)
	}
	args, err := off(v.es)
	v.close()
	if err != nil || !strings.Contains(strings.Join(args, " "), "filter.e.clean=") {
		t.Errorf("the command isn't turned off: %v %v", args, err)
	}
	if err := os.Remove(filepath.Join(top, ".git", "two.inc")); err != nil {
		t.Fatal(err)
	}
	if v, err := held(t, top); err == nil {
		v.close()
		t.Error("a file that isn't there is followed")
	}
}
