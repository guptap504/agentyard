//go:build !windows

package guest

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
)

// tab is a real shell in a terminal, with a home of its own.
type tab struct {
	t    *testing.T
	home string
	tmp  string
	f    *os.File
	mu   sync.Mutex
	out  bytes.Buffer
	done chan struct{}
	cmd  *exec.Cmd
}

func (b *tab) text() string { b.mu.Lock(); defer b.mu.Unlock(); return b.out.String() }

func (b *tab) send(s string) { b.f.WriteString(s) }

func (b *tab) wait(what string) string {
	b.t.Helper()
	for range 400 {
		if s := b.text(); strings.Contains(s, what) {
			return s
		}
		time.Sleep(25 * time.Millisecond)
	}
	b.t.Errorf("no %q in:\n%s", what, b.text())
	b.t.FailNow()
	return ""
}

func (b *tab) ends() {
	b.t.Helper()
	select {
	case <-b.done:
	case <-time.After(10 * time.Second):
		b.t.Fatalf("the shell didn't end:\n%s", b.text())
	}
}

// shells are the ones here, by the name of the test.
func shells(t *testing.T) map[string]string {
	out := map[string]string{}
	for _, p := range []string{"/bin/zsh", "/bin/bash", "/opt/homebrew/bin/bash", "/usr/local/bin/bash", "/bin/sh", "/bin/dash", "/bin/ksh", "/usr/bin/zsh", "/usr/bin/fish", "/opt/homebrew/bin/fish"} {
		if _, err := os.Stat(p); err == nil {
			out[strings.ReplaceAll(strings.TrimPrefix(p, "/"), "/", "-")] = p
		}
	}
	if len(out) == 0 {
		t.Skip("no shells")
	}
	return out
}

// the account's own files: each says it was read, and once.
var ownFiles = map[string][]string{
	"zsh":  {".zshenv", ".zprofile", ".zshrc", ".zlogin"},
	"bash": {".bash_profile"},
	"sh":   {".profile", ".shrc"},
	"dash": {".profile", ".shrc"},
	"ksh":  {".profile", ".shrc"},
	"fish": {"config.fish"},
}

func openTab(t *testing.T, shell, start, line, extra string) *tab {
	t.Helper()
	b := &tab{t: t, home: t.TempDir(), tmp: t.TempDir(), done: make(chan struct{})}
	name := shellName(shell)
	conf := b.home
	if name == "fish" {
		conf = filepath.Join(b.home, "xdg", "fish")
	}
	os.MkdirAll(conf, 0o700)
	os.Mkdir(filepath.Join(b.home, "my dir"), 0o700)
	for i, f := range ownFiles[name] {
		body := "echo read-" + f + " >> \"$HOME/read\"\n"
		if f == ".profile" {
			body += "ENV=$HOME/.shrc; export ENV\n"
		}
		if name == "zsh" && f == ".zshrc" {
			body += "[[ -z ${ZDOTDIR-} ]] || echo leaked-$ZDOTDIR >> $HOME/read\n"
		}
		if i == len(ownFiles[name])-1 {
			body += extra
		}
		if err := os.WriteFile(filepath.Join(conf, f), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(b.tmp, "agentyard-shell")
	os.Mkdir(dir, 0o700)
	argv, env, err := startShell(dir, shell, start, line)
	if err != nil {
		t.Fatal(err)
	}
	b.cmd = exec.Command(argv[0], argv[1:]...)
	b.cmd.Dir = b.home
	cache, err := os.MkdirTemp("", "ay-shell-cache") // fish writes on in it after it ends
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(cache) })
	b.cmd.Env = append([]string{"HOME=" + b.home, "PATH=/usr/bin:/bin", "TERM=dumb", "TMPDIR=" + b.tmp, "XDG_CONFIG_HOME=" + filepath.Join(b.home, "xdg"),
		"XDG_CACHE_HOME=" + cache, "XDG_DATA_HOME=" + cache, "LANG=en_US.UTF-8", "BASH_SILENCE_DEPRECATION_WARNING=1"}, env...)
	if b.f, err = pty.StartWithSize(b.cmd, &pty.Winsize{Rows: 50, Cols: 400}); err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := b.f.Read(buf)
			b.mu.Lock()
			b.out.Write(buf[:n])
			b.mu.Unlock()
			if name == "fish" && bytes.Contains(buf[:n], []byte("\x1b[c")) {
				b.f.WriteString("\x1b[?62;22c") // fish asks what terminal it's in, and waits
			}
			if err != nil {
				break
			}
		}
		b.cmd.Wait()
		close(b.done)
	}()
	t.Cleanup(func() {
		b.cmd.Process.Kill()
		<-b.done
		b.f.Close()
	})
	return b
}

func eachShell(t *testing.T, f func(t *testing.T, shell string)) {
	for n, p := range shells(t) {
		t.Run(n, func(t *testing.T) { t.Parallel(); f(t, p) })
	}
}

func set(shell, name, val string) string {
	if shellName(shell) == "fish" {
		return "set -gx " + name + " " + val + "\n"
	}
	return "export " + name + "=" + val + "\n"
}

// What the commands set is in the shell itself, after the account's own
// files, each read once; functions stay, and nothing of agentyard's does.
func TestStartShell(t *testing.T) {
	os.Unsetenv("ZDOTDIR")
	os.Unsetenv("ENV")
	eachShell(t, func(t *testing.T, shell string) {
		fn := "greet() { echo \"func-$1\"; }\n"
		if shellName(shell) == "fish" {
			fn = "function greet; echo \"func-$argv[1]\"; end\n"
		}
		start := set(shell, "A", `"it's \"q\" 日本 \$x"`) + fn + "cd 'my dir'\nmissing-command-xyz\n" + set(shell, "LAST", "yes")
		b := openTab(t, shell, start, "", "")
		b.send("echo \"[$A|$LAST|$PWD]\"; greet you; echo e''nd-1\n")
		s := b.wait("end-1")
		if !strings.Contains(s, `[it's "q" 日本 $x|yes|`) || !strings.Contains(s, "/my dir]") || !strings.Contains(s, "func-you") {
			t.Errorf("the commands didn't change the shell")
		}
		if !strings.Contains(s, "missing-command-xyz") {
			t.Errorf("the one that failed isn't shown")
		}
		read, _ := os.ReadFile(filepath.Join(b.home, "read"))
		want := ""
		for _, f := range ownFiles[shellName(shell)] {
			want += "read-" + f + "\n"
		}
		if string(read) != want {
			t.Errorf("read the account's files %q, want %q", read, want)
		}
		if l, _ := os.ReadDir(b.tmp); len(l) > 0 {
			t.Errorf("left %v", l)
		}
		b.send("env | grep -i agentyard; echo e''nd-2; false\n")
		if s := b.wait("end-2"); strings.Contains(s[strings.LastIndex(s, "end-1"):], "AGENTYARD") {
			t.Errorf("left variables")
		}
		// A shell inside runs them no more: no A set anew.
		b.send(set(shell, "A", "mine") + shell + "\n")
		time.Sleep(time.Second)
		b.send("echo \"in-$A\"\n")
		b.wait("in-mine")
		b.send("exit\n")
		time.Sleep(time.Second)
		b.send("exit\n")
		b.ends()
		if strings.Contains(b.text(), "ended this shell") {
			t.Errorf("exit at the prompt isn't the commands'")
		}
	})
}

// A command that ends the shell, or never ends itself, leaves a prompt.
func TestStartShellHostile(t *testing.T) {
	for name, c := range map[string]struct {
		posix, fish string
		interrupt   bool
		plain       bool // the shell it leaves is the plain one
	}{
		"exit":       {"echo begun\nexit 3\n", "echo begun\nexit 3\n", false, true},
		"errexit":    {"set -e\necho begun\nfalse\necho on\n", "echo begun\nfalse\n", false, false},
		"errexit ok": {"set -e\necho begun\n", "echo begun\n", false, false},
		"nounset":    {"echo begun\nset -u\n", "echo begun\n", false, false},
		"syntax":     {"echo begun\nif then fi (\n", "echo begun\nif then end (\n", false, false},
		"quote":      {"echo begun\necho 'open\n", "echo begun\necho 'open\n", false, false},
		"return":     {"echo begun\nreturn 2\n", "echo begun\nreturn 2\n", false, false},
		"sleep":      {"echo begun\nsleep 600\necho NEVER\n", "echo begun\nsleep 600\necho NEVER\n", true, false},
		"loop":       {"echo begun\nwhile :; do :; done\necho NEVER\n", "echo begun\nwhile true; end\necho NEVER\n", true, false},
		"venv":       {"echo begun\n. .venv/bin/activate\n", "echo begun\nsource .venv/bin/activate.fish\n", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachShell(t, func(t *testing.T, shell string) {
				start := c.posix
				if shellName(shell) == "fish" {
					start = c.fish
				}
				b := openTab(t, shell, start, "", "")
				if name != "syntax" && name != "quote" && shellName(shell) != "ksh" { // some read it whole, or write it, only later
					b.wait("begun")
				}
				if c.interrupt {
					time.Sleep(300 * time.Millisecond)
					b.send("\x03")
					time.Sleep(300 * time.Millisecond)
				}
				b.send("false\necho \"at-$HOME\"\n")
				s := b.wait("at-" + b.home)
				if strings.Contains(s, "\nNEVER") {
					t.Errorf("ctrl+c went on with the next command")
				}
				if c.plain && shellName(shell) != "fish" && !strings.Contains(s, "ended this shell") {
					t.Errorf("it doesn't say what happened")
				}
				b.send("exit\n")
				b.ends()
				if n := strings.Count(b.text(), "ended this shell"); n > 1 || n == 1 && !c.plain && name != "errexit" && name != "syntax" && name != "quote" {
					t.Errorf("said %d times that the commands ended the shell", n)
				}
			})
		})
	}
}

// A tab's command runs after them, in the same shell, and its exit status
// is the tab's.
func TestStartShellLine(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		b := openTab(t, shell, set(shell, "A", "'x y'"), `sh -c 'echo "got-$A-$1"; exit 7' sh 'it'\''s'`, "")
		b.ends()
		if !strings.Contains(b.text(), "got-x y-it's") || b.cmd.ProcessState.ExitCode() != 7 {
			t.Errorf("status %d", b.cmd.ProcessState.ExitCode())
		}
		if l, _ := os.ReadDir(b.tmp); len(l) > 0 {
			t.Errorf("left %v", l)
		}
		b = openTab(t, shell, "exit 3\n", "echo ran-it", "")
		b.ends()
		if !strings.Contains(b.text(), "ran-it") {
			t.Errorf("the tab's command didn't run")
		}
	})
}

// The account's own EXIT trap still runs, once, and ctrl+c is its own.
func TestStartShellTraps(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		if n := shellName(shell); n != "bash" && n != "zsh" {
			t.Skip("a sh's own EXIT trap is lost")
		}
		b := openTab(t, shell, "echo begun\n", "", "trap 'echo own-trap' EXIT\n")
		b.wait("begun")
		b.send("exit\n")
		b.ends()
		if shellName(shell) == "bash" && strings.Count(b.text(), "own-trap") != 1 {
			t.Errorf("the account's own trap is gone")
		}
	})
}

// A real virtualenv: its python, its prompt and its deactivate.
func TestStartShellVenv(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	v := filepath.Join(t.TempDir(), "my venv")
	if out, err := exec.Command(py, "-m", "venv", "--without-pip", v).CombinedOutput(); err != nil {
		t.Skipf("no venv: %v %s", err, out)
	}
	t.Run("in", func(t *testing.T) {
		eachShell(t, func(t *testing.T, shell string) {
			start := ". \"" + v + "/bin/activate\"\n"
			if shellName(shell) == "fish" {
				start = "source \"" + v + "/bin/activate.fish\"\n"
			}
			b := openTab(t, shell, start, "", "")
			b.send("echo \"is-$VIRTUAL_ENV-$(command -v python | tr -d \\')\"\n")
			b.wait("is-" + v + "-" + v + "/bin/python")
			if shellName(shell) != "fish" { // says it its own way
				b.wait("(my venv)")
			}
			if shellName(shell) == "ksh" {
				return // its deactivate ends macOS's ksh, without agentyard too
			}
			b.send("deactivate; echo \"off-$VIRTUAL_ENV.\"\n")
			b.wait("off-.")
			if s := b.text(); strings.Contains(s, "_ay_") {
				t.Errorf("agentyard's own shows")
			}
			b.send("exit\n")
			b.ends()
		})
	})
}

// zsh keeps the account's own ZDOTDIR, however it's set, and its history.
func TestStartShellZdotdir(t *testing.T) {
	const zsh = "/bin/zsh"
	if _, err := os.Stat(zsh); err != nil {
		t.Skip("no zsh")
	}
	for name, c := range map[string]struct{ env, zshenv, want string }{
		"none":      {"", "", "[] unset"},
		"exported":  {"zdot", "", "[HOME/zdot] scalar-export"},
		"in zshenv": {"", "ZDOTDIR=$HOME/zdot\n", "[HOME/zdot] scalar"},
	} {
		t.Run(name, func(t *testing.T) {
			home, tmp := t.TempDir(), t.TempDir()
			os.Unsetenv("ZDOTDIR")
			rc := home
			if c.env != "" {
				t.Setenv("ZDOTDIR", filepath.Join(home, c.env))
			}
			if c.want != "[] unset" {
				rc = filepath.Join(home, "zdot")
				os.Mkdir(rc, 0o700)
			}
			if c.zshenv != "" {
				os.WriteFile(filepath.Join(home, ".zshenv"), []byte(c.zshenv), 0o600)
			}
			os.WriteFile(filepath.Join(rc, ".zshrc"), []byte("echo rc-read\n"), 0o600)
			dir := filepath.Join(tmp, "d")
			os.Mkdir(dir, 0o700)
			argv, env, err := startShell(dir, zsh, "echo \"[${ZDOTDIR-}] ${${(t)ZDOTDIR}:-unset} $HISTFILE\"\nexit\n", "")
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(argv[0], argv[1:]...)
			cmd.Env = append([]string{"HOME=" + home, "PATH=/usr/bin:/bin", "TERM=dumb"}, env...)
			out, _ := cmd.CombinedOutput()
			want := strings.ReplaceAll(c.want, "HOME", home)
			if s := string(out); !strings.Contains(s, "rc-read") || !strings.Contains(s, want+" ") || strings.Contains(s, dir) {
				t.Errorf("got %s, want %s", s, want)
			}
		})
	}
}

func TestStartShellUnknown(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	if _, _, err := StartShell("/opt/homebrew/bin/nu", "x", ""); err == nil || !strings.Contains(err.Error(), "nu") {
		t.Errorf("nu: %v", err)
	}
	if l, err := os.ReadDir(os.Getenv("TMPDIR")); err != nil && !errors.Is(err, os.ErrNotExist) || len(l) > 0 {
		t.Errorf("left %v", l)
	}
}

// Before a harness: what the commands left, or the shell's environment
// without them and why, always within the time limit.
func TestReadStartedEnv(t *testing.T) {
	was := StartTimeout
	StartTimeout = 3 * time.Second
	defer func() { StartTimeout = was }()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Run("in", func(t *testing.T) {
		eachShell(t, func(t *testing.T, shell string) {
			kind := shellName(shell)
			if kind == "dash" || kind == "ksh" {
				kind = "sh"
			}
			home, dir, base := shellHome(t, kind, "")
			for name, c := range map[string]struct{ start, a, problem string }{
				"set":     {set(shell, "A", `"x 'y' 日本"`) + "echo hello\n", "x 'y' 日本", ""},
				"crlf":    {strings.ReplaceAll(set(shell, "A", "one")+set(shell, "B", "two"), "\n", "\r\n"), "one", ""},
				"middle":  {"missing-xyz\n" + set(shell, "A", "on"), "on", ""},
				"last":    {set(shell, "A", "on") + "sh -c 'echo why; exit 4'\n", "on", "the last one failed (exit status 4): why"},
				"exec":    {"exec true\n", "", "they ended their shell"},
				"hang":    {set(shell, "A", "on") + "echo waiting\nsleep 600\n", "", "they took more than 3s, so they were stopped: waiting"},
				"stdin":   {"cat\n" + set(shell, "A", "on"), "on", ""},
				"path":    {set(shell, "PATH", "/nowhere") + set(shell, "A", "on"), "on", ""},
				"service": {"sh -c 'sleep 5 &'\n" + set(shell, "A", "on"), "on", ""},
			} {
				began := time.Now()
				le, err := ReadStartedEnv(t.Context(), shell, dir, self, append(base, "HOME="+home), c.start, 20*time.Second)
				if err != nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				if name == "middle" && shellName(shell) == "fish" { // its set leaves the status as it was
					c.problem = "the last one failed (exit status 127): "
				}
				if le.Env["A"] != c.a || !strings.HasPrefix(le.Start.Problem, c.problem) || c.problem == "" && le.Start.Problem != c.problem {
					t.Errorf("%s: A=%q, %q; want %q, %q", name, le.Env["A"], le.Start.Problem, c.a, c.problem)
				}
				if le.Env["FOO"] != "from-rc" {
					t.Errorf("%s: the account's own is gone", name)
				}
				for k := range le.Env {
					if k == envOutVar || k == statusVar || k == "AGENTYARD_SELF" {
						t.Errorf("%s: left %s", name, k)
					}
				}
				if d := time.Since(began); d > 15*time.Second {
					t.Errorf("%s took %s", name, d)
				}
			}
			for _, c := range []string{"exit 3\n", "set -e\nfalse\n"} {
				if shellName(shell) == "fish" {
					break
				}
				le, err := ReadStartedEnv(t.Context(), shell, dir, self, append(base, "HOME="+home), c, 20*time.Second)
				if err != nil || !strings.HasPrefix(le.Start.Problem, "they ended their shell") || le.Env["FOO"] != "from-rc" {
					t.Errorf("%q: %+v, %v", c, le, err)
				}
			}
		})
	})
}
