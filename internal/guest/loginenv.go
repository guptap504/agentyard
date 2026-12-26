package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/sys"
)

// LoginEnvTimeout is how long the login shell may take to read its
// startup files before a harness starts without them.
const LoginEnvTimeout = 5 * time.Second

// envOutVar names the file the shell's environment is dumped to.
const envOutVar = "AGENTYARD_LOGIN_ENV_OUT"

// LoginEnv is what the account's login shell ends up with in a folder: the
// environment a terminal there would have.
type LoginEnv struct {
	Shell string            // its name: zsh, bash, fish…
	Hooks bool              // its prompt hooks ran too (direnv, mise…)
	Env   map[string]string // the shell's environment, after its startup files
	Took  time.Duration
}

// loginScript is what the shell runs once its startup files are read:
// its prompt hooks, as at a first prompt (they're what direnv, mise and
// the like use to load a folder's settings), then the dump. hooks is
// false for a shell with no standard place for them.
func loginScript(name string) (script string, hooks bool, ok bool) {
	dump := `"$AGENTYARD_SELF" guest login-env-dump`
	switch name {
	case "zsh":
		return `for _ay_f in $precmd_functions; do "$_ay_f"; done >/dev/null 2>&1 </dev/null; ` + dump, true, true
	case "bash":
		// PROMPT_COMMAND is a string, or (bash 5.1) an array.
		return `for _ay_c in "${PROMPT_COMMAND[@]}"; do eval "$_ay_c"; done >/dev/null 2>&1 </dev/null; ` + dump, true, true
	case "fish":
		return `emit fish_prompt >/dev/null 2>&1 </dev/null; "$AGENTYARD_SELF" guest login-env-dump`, true, true
	case "sh", "dash", "ksh", "mksh", "ash":
		return dump, false, true
	}
	return "", false, false
}

// ReadLoginEnv runs shell (a path) as a login, interactive shell in dir,
// with base as its environment, and returns the environment it ends with.
// self is this program, which the shell runs to dump it. The shell has no
// terminal (its own session, stdin from /dev/null), so a startup file
// that asks something gets an end of file instead of the agent's window;
// past timeout it's killed.
func ReadLoginEnv(ctx context.Context, shell, dir, self string, base []string, timeout time.Duration) (*LoginEnv, error) {
	name := filepath.Base(shell)
	script, hooks, ok := loginScript(name)
	if !ok {
		return nil, fmt.Errorf("agentyard can't read %s's environment (it reads zsh, bash, fish and sh)", name)
	}
	f, err := os.CreateTemp("", "agentyard-login-env-*.json")
	if err != nil {
		return nil, err
	}
	out := f.Name()
	f.Close()
	defer os.Remove(out)

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	cmd := sys.CommandContext(ctx, shell, "-l", "-i", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, base...), envOutVar+"="+out, "AGENTYARD_SELF="+self)
	// Its output goes to a file, not a pipe: a program a startup file
	// leaves running (an ssh-agent) would hold a pipe open.
	logf, err := os.CreateTemp("", "agentyard-login-shell-*.log")
	if err != nil {
		return nil, err
	}
	defer os.Remove(logf.Name())
	defer logf.Close()
	cmd.Stdout, cmd.Stderr = logf, logf
	detach(cmd) // stdin is /dev/null (os/exec's default for nil)
	runErr := cmd.Run()
	took := time.Since(start)
	var tail tailBuffer
	if b, err := os.ReadFile(logf.Name()); err == nil {
		tail.Write(b)
	}
	if ctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("%s's startup files took more than %s", name, timeout)
	}
	b, err := os.ReadFile(out)
	if err != nil || len(b) == 0 {
		why := "it exited before its startup files finished"
		if runErr != nil {
			why += " (" + runErr.Error() + ")"
		}
		if last := tail.lastLine(); last != "" {
			why += ": " + last
		}
		return nil, errors.New(name + ": " + why)
	}
	var env []string
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, fmt.Errorf("%s: its environment didn't parse: %w", name, err)
	}
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			m[k] = v
		}
	}
	for _, k := range []string{envOutVar, "AGENTYARD_SELF", "SHLVL", "PWD", "OLDPWD", "_"} {
		delete(m, k)
	}
	return &LoginEnv{Shell: name, Hooks: hooks, Env: m, Took: took}, nil
}

// DumpLoginEnv writes this process's environment, as JSON, to the file
// ReadLoginEnv's shell names (`agentyard guest login-env-dump`).
func DumpLoginEnv() error {
	out := os.Getenv(envOutVar)
	if out == "" {
		return errors.New(envOutVar + " isn't set: only agentyard's own login shells run this")
	}
	b, err := json.Marshal(os.Environ())
	if err != nil {
		return err
	}
	return os.WriteFile(out, b, 0o600)
}

// Merge is the environment a harness gets: the login shell's, with each
// variable in keep (and every AGENTYARD_ and REX_ one) as it was in base,
// or unset if base had none. It returns how many variables the shell
// added or changed, after that.
func Merge(base []string, le *LoginEnv, keep []string) (env []string, changed int) {
	was := map[string]string{}
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok {
			was[k] = v
		}
	}
	m := make(map[string]string, len(le.Env))
	for k, v := range le.Env {
		m[k] = v
	}
	kept := func(k string) bool {
		return strings.HasPrefix(k, "AGENTYARD_") || strings.HasPrefix(k, "REX_")
	}
	for k := range m {
		if kept(k) {
			restore(m, was, k)
		}
	}
	for k := range was {
		if kept(k) {
			restore(m, was, k)
		}
	}
	for _, k := range keep {
		restore(m, was, k)
	}
	for k, v := range m {
		if old, ok := was[k]; !ok || old != v {
			changed++
		}
		env = append(env, k+"="+v)
	}
	return env, changed
}

func restore(m, was map[string]string, k string) {
	if v, ok := was[k]; ok {
		m[k] = v
	} else {
		delete(m, k)
	}
}

// LoginEnvReport is what a launch says about its login shell, in the file
// the broker reads at SessionStart (spec.LoginEnvReport).
type LoginEnvReport struct {
	Shell   string `json:"shell,omitempty"`
	Hooks   bool   `json:"hooks,omitempty"`
	Changed int    `json:"changed"`
	TookMS  int64  `json:"took_ms"`
	Error   string `json:"error,omitempty"`
}

// tailBuffer keeps the last 4 KB written to it.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 4096 {
		t.b = t.b[len(t.b)-4096:]
	}
	return len(p), nil
}

func (t *tailBuffer) lastLine() string {
	lines := bytes.Split(bytes.TrimSpace(t.b), []byte("\n"))
	if len(lines) == 0 {
		return ""
	}
	l := strings.TrimSpace(string(lines[len(lines)-1]))
	if len(l) > 200 {
		n := 200
		for n > 0 && !utf8.RuneStart(l[n]) {
			n-- // never part of a character
		}
		l = l[:n] + "…"
	}
	return l
}
