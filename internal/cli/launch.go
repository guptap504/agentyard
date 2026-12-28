package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/guest"
	"github.com/guptap504/agentyard/internal/sys"
)

// runLaunch is `agentyard guest launch [--cd DIR] [--env-file F] [--env
// K=V]… [--login-env --report F [--keep NAME]…] [--replace PIDFILE]
// [--first ARG]… [--echo LINE] -- [argv…]`: how a
// harness starts (and, on Windows, which has no env or sh, an unisolated
// agent's every window). It sets the terminal's variables and vars; with
// --login-env, takes the environment the account's login shell ends up
// with in DIR (its startup files and prompt hooks: direnv, mise, nvm…),
// keeping vars, the --keep names and agentyard's own as they were, and
// writes how that went to the report; then applies the env file (the
// daemon's K='v' and unset lines, which win), and runs argv in DIR, or a
// shell when there's none. With --replace (a sandbox's harness), the
// harness the last launch with that pidfile started is ended first, with
// everything it started, if it still runs (the daemon's guest end has
// usually done it already). The --first arguments are a command to run
// before argv, in the same place and environment. With --echo, it prints "$ LINE" first (a
// Windows tab's command, so the tab says what runs in it). Not for
// people: the daemon writes these command lines.
func runLaunch(args []string, env Env) int {
	f, err := launchFlags(args)
	dir, file, vars, argv := f.dir, f.file, f.vars, f.argv
	if err == nil {
		err = launchEnv("", vars)
	}
	if err == nil && f.login {
		loginEnv(f)
	}
	if err == nil && file != "" {
		err = applyEnvFileAt(file)
	}
	if err == nil && len(argv) == 0 {
		argv = launchShell()
	}
	if err == nil && f.replace != "" {
		if rerr := replacePrevious(f.replace); rerr != nil {
			fmt.Fprintln(env.Stderr, "agentyard guest launch: the previous harness:", rerr)
		}
	}
	if err != nil {
		fmt.Fprintln(env.Stderr, "agentyard guest launch:", err)
		return 2
	}
	if err := runFirst(dir, f.first); err != nil { // argv then says what's in its way
		fmt.Fprintln(env.Stderr, "agentyard guest launch:", err)
	}
	if f.echo != "" {
		fmt.Fprintln(env.Stdout, "$ "+f.echo)
	}
	if err := execLaunch(dir, argv); err != errNoExec {
		fmt.Fprintf(env.Stderr, "agentyard guest launch: %v\n", err)
		return 127
	}
	cmd := sys.Command(argv[0], argv[1:]...)
	rawShellLine(cmd)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = dir, os.Stdin, os.Stdout, os.Stderr
	// Ctrl+C and Ctrl+Break reach the whole console, this process too: they
	// are the program's to handle, and this one outlives them. Not
	// signal.Ignore: on Windows that only takes Go's handler away, so
	// Windows' own ends this process, and Rex closes the tab with it. The
	// channel is never read (a full one drops the signal), and the program
	// inherits nothing: it gets both keys as if started directly.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		fmt.Fprintf(env.Stderr, "agentyard guest launch: %v\n", err)
		return 127
	}
	return 0
}

// firstWithin bounds the command that --first runs.
const firstWithin = 20 * time.Second

// runFirst runs argv in dir and waits for it; its output is only for its error.
func runFirst(dir string, argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), firstWithin)
	defer cancel()
	cmd := sys.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.WaitDelay = dir, time.Second // what it left running may hold its output
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", strings.Join(argv, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

type launchOpts struct {
	dir, file, report, replace, echo string
	vars, keep, first, argv          []string
	login                            bool
}

func launchFlags(args []string) (launchOpts, error) {
	var o launchOpts
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			o.argv = args[i+1:]
			return o, nil
		}
		if a == "--login-env" {
			o.login = true
			continue
		}
		if i+1 >= len(args) {
			return launchOpts{}, fmt.Errorf("%s needs a value", a)
		}
		switch v := args[i+1]; a {
		case "--cd":
			o.dir = v
		case "--env-file":
			o.file = v
		case "--report":
			o.report = v
		case "--replace":
			o.replace = v
		case "--echo":
			o.echo = v
		case "--first":
			o.first = append(o.first, v)
		case "--keep":
			o.keep = append(o.keep, strings.Split(v, ",")...)
		case "--env":
			if !strings.Contains(v, "=") {
				return launchOpts{}, fmt.Errorf("--env %q is not K=V", v)
			}
			o.vars = append(o.vars, v)
		default:
			return launchOpts{}, fmt.Errorf("unknown flag %s", a)
		}
		i++
	}
	return o, nil
}

// loginEnv replaces the environment with the login shell's (keeping
// agentyard's), or leaves it as it is if that fails; the report says
// which, for the agent's Activity.
func loginEnv(o launchOpts) {
	rep := guest.LoginEnvReport{}
	defer func() {
		if o.report != "" {
			if b, err := json.Marshal(rep); err == nil {
				_ = os.WriteFile(o.report, b, 0o600)
			}
		}
	}()
	dir := o.dir
	if dir == "" {
		dir, _ = os.Getwd()
	}
	self, err := os.Executable()
	if err != nil {
		rep.Error = err.Error()
		return
	}
	shell := guest.LoginShell()
	rep.Shell = filepath.Base(shell)
	base := os.Environ()
	le, err := guest.ReadLoginEnv(context.Background(), shell, dir, self, base, guest.LoginEnvTimeout)
	if err != nil {
		rep.Error = err.Error()
		return
	}
	keep := append([]string{"TERM", "COLORTERM", "TERM_PROGRAM"}, o.keep...)
	for _, kv := range o.vars {
		k, _, _ := strings.Cut(kv, "=")
		keep = append(keep, k)
	}
	env, changed := guest.Merge(base, le, keep)
	os.Clearenv()
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		os.Setenv(k, v)
	}
	rep.Hooks, rep.Changed, rep.TookMS = le.Hooks, changed, le.Took.Milliseconds()
}

// applyEnvFileAt applies the env file at path (applyEnvFile).
func applyEnvFileAt(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return applyEnvFile(f)
}

// launchEnv sets the terminal defaults, vars, and the env file's lines.
func launchEnv(file string, vars []string) error {
	if t := os.Getenv("TERM"); t == "" || t == "dumb" {
		os.Setenv("TERM", "xterm-256color")
	}
	os.Setenv("COLORTERM", "truecolor")
	for k, v := range map[string]string{"TERM_PROGRAM": "rex", "LANG": "C.UTF-8", "SNACKS_KITTY": "1"} {
		if os.Getenv(k) == "" {
			os.Setenv(k, v)
		}
	}
	for _, kv := range vars {
		k, v, _ := strings.Cut(kv, "=")
		os.Setenv(k, v)
	}
	if file == "" {
		return nil
	}
	return applyEnvFileAt(file)
}

// applyEnvFile applies lines of K=v, K='v' (shell single quotes, with
// '\” for a quote) and "unset A B", skipping blanks and # comments.
func applyEnvFile(r io.Reader) error {
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "unset "):
			for _, k := range strings.Fields(line)[1:] {
				os.Unsetenv(k)
			}
		default:
			k, v, ok := strings.Cut(line, "=")
			if !ok || k == "" || strings.ContainsAny(k, " \t'\"") {
				return fmt.Errorf("env file line %d isn't K=V", n)
			}
			if strings.HasPrefix(v, "'") {
				u, ok := unquoteSingle(v)
				if !ok {
					return fmt.Errorf("env file line %d: unterminated quote", n)
				}
				v = u
			}
			os.Setenv(k, v)
		}
	}
	return sc.Err()
}

// unquoteSingle undoes shq: '…' pieces, with \' between them.
func unquoteSingle(s string) (string, bool) {
	var b strings.Builder
	for s != "" {
		switch {
		case strings.HasPrefix(s, `\'`):
			b.WriteByte('\'')
			s = s[2:]
		case s[0] == '\'':
			end := strings.IndexByte(s[1:], '\'')
			if end < 0 {
				return "", false
			}
			b.WriteString(s[1 : 1+end])
			s = s[2+end:]
		default:
			return "", false
		}
	}
	return b.String(), true
}

// launchShell is the shell for a window with no program: PowerShell 7,
// else Windows PowerShell, else cmd.exe (elsewhere, $SHELL).
func launchShell() []string {
	for _, p := range []string{"pwsh.exe", "powershell.exe"} {
		if path, err := exec.LookPath(p); err == nil {
			return []string{path, "-NoLogo"}
		}
	}
	if c := os.Getenv("ComSpec"); c != "" {
		return []string{c}
	}
	if sh := os.Getenv("SHELL"); sh != "" {
		return []string{sh, "-l"}
	}
	return []string{"cmd.exe"}
}
