//go:build !windows

package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/guest"
)

// A harness's launch: the login shell's environment (its startup files
// and prompt hook, in the folder), then agentyard's variables and env
// file over it, and the report for Activity. Runs agentyard itself, built
// once, as the daemon's command line would.
func TestLaunchLoginEnv(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	bin := filepath.Join(t.TempDir(), "agentyard")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/agentyard").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, ".bash_profile"), []byte(strings.Join([]string{
		"export FROM_RC=yes",
		"export AGENTYARD_AGENT=hijacked HTTPS_PROXY=http://rc-proxy/ ANTHROPIC_API_KEY=real-key-from-rc",
		"_hook() { export HOOKED=\"$PWD\"; }",
		"PROMPT_COMMAND=_hook",
	}, "\n")+"\n"), 0o600)
	dir := filepath.Join(home, "project")
	os.Mkdir(dir, 0o700)
	envFile := filepath.Join(home, "env")
	os.WriteFile(envFile, []byte("HTTPS_PROXY='http://127.0.0.1:9/'\nunset ANTHROPIC_API_KEY\n"), 0o600)
	report := filepath.Join(home, "login-env.json")
	out := filepath.Join(home, "out")

	cmd := exec.Command(bin, "guest", "launch", "--cd", dir, "--login-env", "--report", report, "--env-file", envFile,
		"--env", "AGENTYARD_AGENT=a", "--", "sh", "-c", `printf '%s|%s|%s|%s|%s|%s' "$FROM_RC" "$HOOKED" "$AGENTYARD_AGENT" "$HTTPS_PROXY" "${ANTHROPIC_API_KEY-unset}" "$PWD" > "$1"`, "sh", out)
	cmd.Env = []string{"HOME=" + home, "SHELL=" + bash, "PATH=" + os.Getenv("PATH")}
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launch: %v\n%s", err, b)
	}
	b, _ := os.ReadFile(out)
	real, _ := filepath.EvalSymlinks(dir)
	got := strings.Split(string(b), "|")
	if len(got) != 6 {
		t.Fatalf("output %q", b)
	}
	hooked, _ := filepath.EvalSymlinks(got[1])
	pwd, _ := filepath.EvalSymlinks(got[5])
	if got[0] != "yes" || hooked != real || got[2] != "a" || got[3] != "http://127.0.0.1:9/" || got[4] != "unset" || pwd != real {
		t.Fatalf("rc=%s hooked=%s agent=%s proxy=%s key=%s pwd=%s", got[0], got[1], got[2], got[3], got[4], got[5])
	}
	var rep guest.LoginEnvReport
	rb, _ := os.ReadFile(report)
	if err := json.Unmarshal(rb, &rep); err != nil || rep.Shell != "bash" || !rep.Hooks || rep.Error != "" || rep.Changed == 0 {
		t.Fatalf("report %s: %v", rb, err)
	}

	// A shell that can't be read: the launch goes on with the plain
	// environment, and the report says why.
	cmd = exec.Command(cmd.Path, cmd.Args[1:]...)
	cmd.Env = []string{"HOME=" + home, "SHELL=/bin/nonexistent-nu", "PATH=" + os.Getenv("PATH")}
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launch: %v\n%s", err, b)
	}
	b, _ = os.ReadFile(out)
	if !strings.HasPrefix(string(b), "||a|http://127.0.0.1:9/|unset|") {
		t.Fatalf("plain environment: %q", b)
	}
	rb, _ = os.ReadFile(report)
	if json.Unmarshal(rb, &rep); !strings.Contains(rep.Error, "can't read nonexistent-nu's") {
		t.Fatalf("report %s", rb)
	}
}

// A command to run first runs in the harness's place and environment; one
// that fails, or isn't there, is said, and the harness starts all the same.
func TestLaunchFirst(t *testing.T) {
	dir := t.TempDir()
	run := func(first ...string) string {
		t.Helper()
		var args []string
		for _, a := range first {
			args = append(args, "--first", a)
		}
		f, err := launchFlags(append(args, "--", "harness", "--first", "its own"))
		if err != nil || strings.Join(f.argv, " ") != "harness --first its own" {
			t.Fatalf("%+v, %v", f, err)
		}
		if err := runFirst(dir, f.first); err != nil {
			return err.Error()
		}
		return ""
	}
	if e := run("sh", "-c", "pwd > here; echo noise"); e != "" {
		t.Error(e)
	}
	if _, err := os.Stat(filepath.Join(dir, "here")); err != nil {
		t.Error("not run in the folder:", err)
	}
	if e := run("sh", "-c", "echo why >&2; exit 3"); !strings.Contains(e, "why") {
		t.Errorf("a failure says %q", e)
	}
	if e := run("no-such-program-here"); e == "" {
		t.Error("a missing program isn't said")
	}
	if e := run(); e != "" {
		t.Errorf("nothing first: %q", e)
	}
}
