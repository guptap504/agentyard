package gitsafe

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	got := CleanEnv([]string{"HOME=/h", "GIT_DIR=/r/.git", "GIT_WORK_TREE=/r", "GIT_INDEX_FILE=/r/.git/index",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.bare", "GIT_CONFIG_VALUE_0=true", "GIT_AUTHOR_NAME=a", "GIT_TERMINAL_PROMPT=0"})
	want := []string{"HOME=/h", "GIT_AUTHOR_NAME=a", "GIT_TERMINAL_PROMPT=0"}
	if !slices.Equal(got, want) {
		t.Errorf("Clean = %q, want %q", got, want)
	}
}

// TestVarsMatchGit checks the list against the git on PATH.
func TestVarsMatchGit(t *testing.T) {
	out, err := exec.Command("git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		t.Skip("no git:", err)
	}
	for _, v := range strings.Fields(string(out)) {
		if !localVar(v) {
			t.Errorf("git %s points at a repository and isn't in Vars", v)
		}
	}
}

// TestGitDirIgnored: with GIT_DIR naming another repo, a git run with
// Environ() works on the folder given with -C.
func TestGitDirIgnored(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	other, mine := t.TempDir(), t.TempDir()
	run := func(env []string, dir string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = env
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	base := CleanEnv(os.Environ())
	run(base, other, "init", "-q")
	run(base, mine, "init", "-q")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	if got := run(Environ(), mine, "rev-parse", "--absolute-git-dir"); !strings.HasPrefix(filepath.Clean(got), filepath.Clean(resolve(mine))) {
		t.Errorf("git ran in %s, want under %s", got, mine)
	}
}

func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}
