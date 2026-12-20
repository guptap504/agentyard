package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
)

// runLaunch is `agentyard guest launch [--cd DIR] [--env-file F] [--env K=V]…
// -- [argv…]`: how an unisolated agent's windows start on Windows, which
// has no env or sh. It sets the terminal's variables (as hostPrelude does
// elsewhere), applies the env file (the daemon's K='v' and unset lines),
// then runs argv in DIR, or a shell when there's none, and exits with its
// status. Not for people: the daemon writes these command lines.
func runLaunch(args []string, env Env) int {
	dir, file, vars, argv, err := launchFlags(args)
	if err == nil {
		err = launchEnv(file, vars)
	}
	if err == nil && len(argv) == 0 {
		argv = launchShell()
	}
	if err != nil {
		fmt.Fprintln(env.Stderr, "agentyard guest launch:", err)
		return 2
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = dir, os.Stdin, os.Stdout, os.Stderr
	// Ctrl+C reaches the whole console: it's the program's to handle.
	signal.Ignore(os.Interrupt)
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

func launchFlags(args []string) (dir, file string, vars, argv []string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return dir, file, vars, args[i+1:], nil
		}
		if i+1 >= len(args) {
			return "", "", nil, nil, fmt.Errorf("%s needs a value", a)
		}
		switch v := args[i+1]; a {
		case "--cd":
			dir = v
		case "--env-file":
			file = v
		case "--env":
			if !strings.Contains(v, "=") {
				return "", "", nil, nil, fmt.Errorf("--env %q is not K=V", v)
			}
			vars = append(vars, v)
		default:
			return "", "", nil, nil, fmt.Errorf("unknown flag %s", a)
		}
		i++
	}
	return dir, file, vars, nil, nil
}

// launchEnv sets the terminal defaults, vars, and the env file's lines.
func launchEnv(file string, vars []string) error {
	if t := os.Getenv("TERM"); t == "" || t == "dumb" {
		os.Setenv("TERM", "xterm-256color")
	}
	os.Setenv("COLORTERM", "truecolor")
	for k, v := range map[string]string{"TERM_PROGRAM": "rex", "LANG": "C.UTF-8"} {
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
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	return applyEnvFile(f)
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
