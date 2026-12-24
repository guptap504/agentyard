package spec

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// awkward is argv that a plain join would break: spaces, quotes, $, ;,
// backslashes, globs, a newline, an empty word.
var awkward = []string{
	"a b", "it's", `"dq"`, "$HOME", "$(id)", "`id`", ";", "&&", "|", ">x",
	`back\slash`, `two\\x`, `trail\`, `\'`, "*", "?", "~", "~/x", "%self", "=x", "{a,b}", "#c", "!", "a\nb", "\t", "", "-n", "--port=3000",
}

func TestCommandLine(t *testing.T) {
	for _, c := range []struct {
		argv []string
		want string
	}{
		{[]string{"npm", "run", "dev"}, "npm run dev"},
		{[]string{"go", "test", "./...", "--port=3000", "a@b:c,d+e"}, "go test ./... --port=3000 a@b:c,d+e"},
		{[]string{"sh", "-c", "make 2>&1 | tee build.log"}, "sh -c 'make 2>&1 | tee build.log'"},
		{[]string{"echo", "it's"}, `echo 'it'\''s'`},
		{[]string{"echo", `a\b`}, `echo 'a'\\'b'`},
		{[]string{"echo", "$HOME", ""}, `echo '$HOME' ''`},
		{[]string{"echo", "%self", "=x", "~"}, `echo '%self' '=x' '~'`}, // fish's %, zsh's =, ~
		{[]string{"FOO=1", "x=y"}, `'FOO=1' x=y`},                       // a first word with = would be an assignment
	} {
		if got := CommandLine(c.argv); got != c.want {
			t.Errorf("CommandLine(%q) = %s, want %s", c.argv, got, c.want)
		}
	}
	// Shown as one would type it in sh: a backslash stays as it is.
	if got := ShownLine([]string{"grep", `a\.b`, "it's"}); got != `grep 'a\.b' 'it'\''s'` {
		t.Errorf("ShownLine = %s", got)
	}
}

// Every shell a tab may run the line in gets argv back as it was: sh,
// bash, zsh, dash, ksh and fish, where they're installed.
func TestCommandLineRoundTrips(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no POSIX shells")
	}
	argv := append([]string{"printf", "[%s]"}, awkward...)
	var want strings.Builder
	for _, a := range awkward {
		want.WriteString("[" + a + "]")
	}
	line := CommandLine(argv)
	ran := 0
	for _, sh := range []string{"sh", "bash", "zsh", "dash", "ksh", "mksh", "fish"} {
		path, err := exec.LookPath(sh)
		if err != nil {
			continue
		}
		ran++
		out, err := exec.Command(path, "-c", line).Output()
		if err != nil {
			t.Errorf("%s: %v", sh, err)
			continue
		}
		if string(out) != want.String() {
			t.Errorf("%s ran %s as\n%q, want\n%q", sh, line, out, want.String())
		}
		if sh == "fish" {
			continue // the shown line is sh's
		}
		if out, err := exec.Command(path, "-c", ShownLine(argv)).Output(); err != nil || string(out) != want.String() {
			t.Errorf("%s ran the shown line %s as %q (%v)", sh, ShownLine(argv), out, err)
		}
	}
	if ran == 0 {
		t.Skip("no shells here")
	}
}

// The tab's script finds the account's shell, prints the line, and runs it
// there as a login shell, which reads the account's startup files; with
// no line it's that shell.
func TestLoginCommandRunsInTheLoginShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no POSIX shells")
	}
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	home := t.TempDir()
	// Each shell's login startup file says it ran: whichever the
	// account's shell is, it reads one of them.
	for f, body := range map[string]string{
		".profile":                 "export AY_PROFILE=yes\n",
		".bash_profile":            "export AY_PROFILE=yes\n",
		".zprofile":                "export AY_PROFILE=yes\n",
		".config/fish/config.fish": "set -gx AY_PROFILE yes\n",
	} {
		p := filepath.Join(home, f)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	argv := []string{"sh", "-c", `printf '%s|%s|%s' "$AY_PROFILE" "$SHELL" "$1"`, "x", "it's $HOME"}
	run := LoginCommand(argv)
	if run[0] != "/bin/sh" || run[len(run)-2] != CommandLine(argv) || run[len(run)-1] != ShownLine(argv) {
		t.Fatalf("LoginCommand = %q", run)
	}
	c := exec.Command(run[0], run[1:]...)
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "ZDOTDIR=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "USER=" + os.Getenv("USER"), "TERM=dumb"}
	c.Stdin = nil
	out, err := c.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got := string(out)
	head := "$ " + ShownLine(argv) + "\n"
	if !strings.HasPrefix(got, head) {
		t.Fatalf("doesn't print the line first: %q", got)
	}
	f := strings.Split(strings.TrimSpace(got[strings.LastIndex(got, "\n")+1:]), "|")
	if len(f) != 3 {
		t.Fatalf("output %q", got)
	}
	if f[0] != "yes" {
		t.Errorf("no login startup file was read (shell %s): %q", f[1], got)
	}
	if f[1] == "" || !filepath.IsAbs(f[1]) {
		t.Errorf("SHELL = %q", f[1])
	}
	if f[2] != "it's $HOME" {
		t.Errorf("argument = %q", f[2])
	}
}

func TestLoginShellAndCommand(t *testing.T) {
	if LoginCommand(nil) != nil {
		t.Error("no command is a login shell")
	}
	if LoginShell[0] != "/bin/sh" || len(LoginShell) != 4 {
		t.Errorf("LoginShell = %q", LoginShell)
	}
	run := LoginCommand([]string{"npm", "run", "dev"})
	if !slices.Equal(run[:3], LoginShell[:3]) || run[4] != "npm run dev" {
		t.Errorf("LoginCommand = %q", run)
	}
}

func TestHostTab(t *testing.T) {
	cmd := []string{"npm", "run", "dev"}
	if got := HostTab("/p q", cmd); !slices.Equal(got, HostExec("/p q", LoginCommand(cmd))) {
		t.Errorf("in a folder: %q", got)
	}
	if got := HostTab("", cmd); !slices.Equal(got, LoginCommand(cmd)) {
		t.Errorf("where Rex starts it: %q", got)
	}
	if got := HostTab("", nil); got != nil {
		t.Errorf("Rex's own shell: %q", got)
	}
	if got := HostExec("/p", nil); !slices.Equal(got[len(got)-len(LoginShell):], LoginShell) {
		t.Errorf("a host shell: %q", got)
	}

	old, oldL := hostOS, HostLauncher
	hostOS, HostLauncher = "windows", `C:\ay\agentyard.exe`
	t.Cleanup(func() { hostOS, HostLauncher = old, oldL })
	if got := HostTab(`C:\p`, cmd); !slices.Equal(got, []string{`C:\ay\agentyard.exe`, "guest", "launch", "--cd", `C:\p`, "--echo", "npm run dev", "--", "npm", "run", "dev"}) {
		t.Errorf("windows: %q", got)
	}
	if got := HostTab("", cmd); !slices.Equal(got, []string{`C:\ay\agentyard.exe`, "guest", "launch", "--echo", "npm run dev", "--", "npm", "run", "dev"}) {
		t.Errorf("windows, Rex's folder: %q", got)
	}
	if got := HostTab(`C:\p`, nil); !slices.Equal(got, HostExec(`C:\p`, nil)) {
		t.Errorf("windows shell: %q", got)
	}
}
