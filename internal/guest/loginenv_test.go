//go:build !windows

package guest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The test binary stands in for agentyard: the login shell runs it as
// "<self> guest login-env-dump".
func init() {
	if len(os.Args) == 3 && os.Args[1] == "guest" && os.Args[2] == "login-env-dump" {
		if err := DumpLoginEnv(); err != nil {
			os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
}

// startup files that export FOO, and a prompt hook that exports HOOKED
// as the folder it ran in (direnv's kind of hook).
var startup = map[string]map[string]string{
	"bash": {".bash_profile": "export FOO=from-rc\n_ay_test_hook() { export HOOKED=\"$PWD\"; }\nPROMPT_COMMAND=_ay_test_hook\n"},
	"zsh":  {"zdot/.zshrc": "export FOO=from-rc\n_ay_test_hook() { export HOOKED=\"$PWD\" }\nprecmd_functions+=(_ay_test_hook)\n"},
	"fish": {"xdg/fish/config.fish": "set -gx FOO from-rc\nfunction _ay_test_hook --on-event fish_prompt\n  set -gx HOOKED $PWD\nend\n"},
	"sh":   {".profile": "export FOO=from-rc\n"},
}

func shellHome(t *testing.T, shell string, extra string) (home, dir string, base []string) {
	t.Helper()
	home = t.TempDir()
	for name, body := range startup[shell] {
		p := filepath.Join(home, name)
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(body+extra), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir = filepath.Join(home, "project")
	os.Mkdir(dir, 0o700)
	dir, _ = filepath.EvalSymlinks(dir)
	// A fresh fish home makes fish write completions into its cache in the
	// background, past the shell's exit: kept out of t.TempDir, whose
	// cleanup fails on a folder still being written.
	cache, err := os.MkdirTemp("", "ay-shell-cache")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for range 20 {
			if os.RemoveAll(cache) == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	base = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "ZDOTDIR=" + filepath.Join(home, "zdot"),
		"XDG_CONFIG_HOME=" + filepath.Join(home, "xdg"), "XDG_CACHE_HOME=" + cache, "AGENTYARD_AGENT=a", "KEEPME=agentyard's", "TERM=xterm-256color"}
	return home, dir, base
}

func TestReadLoginEnv(t *testing.T) {
	self, _ := os.Executable()
	for _, sh := range []string{"bash", "zsh", "fish", "sh"} {
		t.Run(sh, func(t *testing.T) {
			path, err := exec.LookPath(sh)
			if err != nil {
				t.Skip(sh + " isn't installed")
			}
			_, dir, base := shellHome(t, sh, "")
			le, err := ReadLoginEnv(context.Background(), path, dir, self, base, 20*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if le.Env["FOO"] != "from-rc" {
				t.Errorf("FOO = %q: the startup file didn't run", le.Env["FOO"])
			}
			if _, hooks, _ := loginScript(sh); hooks {
				if got, _ := filepath.EvalSymlinks(le.Env["HOOKED"]); got != dir {
					t.Errorf("HOOKED = %q, want %s: the prompt hook didn't run in the folder", le.Env["HOOKED"], dir)
				}
			}
			for _, k := range []string{envOutVar, "AGENTYARD_SELF", "SHLVL", "PWD"} {
				if _, ok := le.Env[k]; ok {
					t.Errorf("%s is in the environment", k)
				}
			}
		})
	}
}

// A startup file that hangs, or asks something, doesn't hang the start.
func TestReadLoginEnvHangsAndQuestions(t *testing.T) {
	self, _ := os.Executable()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	_, dir, base := shellHome(t, "bash", "sleep 60 &\nsleep 60\n")
	t0 := time.Now()
	_, err = ReadLoginEnv(context.Background(), bash, dir, self, base, time.Second)
	if err == nil || !strings.Contains(err.Error(), "took more than 1s") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(t0); d > 5*time.Second {
		t.Fatalf("took %s", d)
	}

	// read gets an end of file, not a terminal.
	_, dir, base = shellHome(t, "bash", "read -p 'Update oh-my-bash? [y/N] ' answer\nexport ANSWER=\"[$answer]\"\n")
	le, err := ReadLoginEnv(context.Background(), bash, dir, self, base, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if le.Env["ANSWER"] != "[]" {
		t.Fatalf("ANSWER = %q", le.Env["ANSWER"])
	}

	// A startup file that exits says so, with its last words.
	_, dir, base = shellHome(t, "bash", "echo 'no tmux here' >&2\nexit 3\n")
	_, err = ReadLoginEnv(context.Background(), bash, dir, self, base, 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "no tmux here") {
		t.Fatalf("err = %v", err)
	}

	if _, err := ReadLoginEnv(context.Background(), "/usr/bin/nu", dir, self, base, time.Second); err == nil || !strings.Contains(err.Error(), "can't read nu's") {
		t.Fatalf("nu: %v", err)
	}
}

func TestMerge(t *testing.T) {
	base := []string{"PATH=/usr/bin", "KEEPME=agentyard's", "AGENTYARD_AGENT=a", "REX_BLOCK=b", "TERM=xterm"}
	le := &LoginEnv{Env: map[string]string{
		"PATH": "/opt/homebrew/bin:/usr/bin", "KEEPME": "the rc's", "AGENTYARD_AGENT": "x", "REX_BLOCK": "b",
		"TERM": "xterm", "FOO": "bar", "AGENTYARD_OTHER": "rc", "GONE": "rc",
	}}
	env, changed := Merge(base, le, []string{"KEEPME", "GONE"})
	slices.Sort(env)
	want := []string{"AGENTYARD_AGENT=a", "FOO=bar", "KEEPME=agentyard's", "PATH=/opt/homebrew/bin:/usr/bin", "REX_BLOCK=b", "TERM=xterm"}
	if !slices.Equal(env, want) {
		t.Fatalf("env = %q\nwant %q", env, want)
	}
	if changed != 2 { // PATH and FOO
		t.Fatalf("changed = %d", changed)
	}
}
