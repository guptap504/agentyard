package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/sys"
)

// LoginEnvTimeout is how long the login shell may take to read its
// startup files before a harness starts without them.
const LoginEnvTimeout = 5 * time.Second

// envOutVar names the file the shell's environment is dumped to, and
// statusVar is how the start commands went when they ran before it.
const (
	envOutVar = "AGENTYARD_LOGIN_ENV_OUT"
	statusVar = "AGENTYARD_START_STATUS"
)

// LoginEnv is what the account's login shell ends up with in a folder: the
// environment a terminal there would have.
type LoginEnv struct {
	Shell string            // its name: zsh, bash, fish…
	Hooks bool              // its prompt hooks ran too (direnv, mise…)
	Env   map[string]string // the shell's environment, after its startup files
	Took  time.Duration

	Start  *StartReport      // how the start commands went; nil for none
	Before map[string]string // the environment before them, when Env is what they left
}

// StartReport says how an agent's start commands went before its harness
// started.
type StartReport struct {
	TookMS  int64  `json:"took_ms"`
	Problem string `json:"problem,omitempty"` // what went wrong, for the user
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
	return ReadStartedEnv(ctx, shell, dir, self, base, "", timeout)
}

// ReadStartedEnv is ReadLoginEnv after an agent's start commands ("" for
// none): the shell runs them after its startup files, for up to
// StartTimeout more. If they end the shell or take longer, the environment
// is the one from before them.
func ReadStartedEnv(ctx context.Context, shell, dir, self string, base []string, start string, timeout time.Duration) (*LoginEnv, error) {
	name := filepath.Base(shell)
	script, hooks, ok := loginScript(name)
	if !ok {
		return nil, fmt.Errorf("agentyard can't read %s's environment (it reads zsh, bash, fish and sh)", name)
	}
	tmp, err := os.MkdirTemp("", "agentyard-login-env-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	out, started := filepath.Join(tmp, "env.json"), filepath.Join(tmp, "started.json")
	if start != "" {
		file := filepath.Join(tmp, "start-commands")
		if err := os.WriteFile(file, []byte(strings.ReplaceAll(start, "\r\n", "\n")+"\n"), 0o600); err != nil {
			return nil, err
		}
		status := "$?"
		if name == "fish" {
			status = "$status"
		}
		script += "\n. " + shQuote(file) + " >" + shQuote(startLog(tmp)) + " 2>&1\n" +
			statusVar + "=" + status + " " + envOutVar + "=" + shQuote(started) + ` "$AGENTYARD_SELF" guest login-env-dump`
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	most := StartTimeout
	go func() { // timeout for the startup files, then most for the commands
		limit := time.After(timeout)
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for waiting := start != ""; ; {
			select {
			case <-ctx.Done():
				return
			case <-limit:
				cancel()
			case <-tick.C:
				if _, err := os.Stat(out); waiting && err == nil {
					waiting, limit = false, time.After(most)
				}
			}
		}
	}()
	began := time.Now()
	cmd := sys.CommandContext(ctx, shell, "-l", "-i", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, base...), envOutVar+"="+out, "AGENTYARD_SELF="+self)
	// Its output goes to a file, not a pipe: a program a startup file
	// leaves running (an ssh-agent) would hold a pipe open.
	logf, err := os.Create(shellLog(tmp))
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	cmd.Stdout, cmd.Stderr = logf, logf
	detach(cmd) // stdin is /dev/null (os/exec's default for nil)
	runErr := cmd.Run()
	took := time.Since(began)
	if fi, err := os.Stat(out); err == nil {
		took = fi.ModTime().Sub(began)
	} else if ctx.Err() != nil {
		return nil, fmt.Errorf("%s's startup files took more than %s", name, timeout)
	}
	m, _, err := readDump(out)
	if errors.Is(err, os.ErrNotExist) {
		why := "it exited before its startup files finished"
		if runErr != nil {
			why += " (" + runErr.Error() + ")"
		}
		if last := lastOf(logf.Name()); last != "" {
			why += ": " + last
		}
		return nil, errors.New(name + ": " + why)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: its environment didn't parse: %w", name, err)
	}
	le := &LoginEnv{Shell: name, Hooks: hooks, Env: m, Took: took}
	if start != "" {
		le.Start = startReport(ctx, le, tmp, started, time.Since(began)-took)
	}
	return le, nil
}

// startLog is the file with what the start commands printed, and shellLog
// the one with the shell's own output.
func startLog(tmp string) string { return filepath.Join(tmp, "start.log") }
func shellLog(tmp string) string { return filepath.Join(tmp, "shell.log") }

// startReport says how the start commands went, and gives le the
// environment they left, if they came to their end.
func startReport(ctx context.Context, le *LoginEnv, tmp, dump string, took time.Duration) *StartReport {
	r := &StartReport{TookMS: took.Milliseconds()}
	m, status, err := readDump(dump)
	switch {
	case err == nil:
		le.Before, le.Env = le.Env, m
		if status == 0 {
			return r
		}
		r.Problem = fmt.Sprintf("the last one failed (exit status %d)", status)
	case ctx.Err() != nil:
		r.Problem = fmt.Sprintf("they took more than %s, so they were stopped", StartTimeout)
	default:
		r.Problem = "they ended their shell"
	}
	last := lastOf(startLog(tmp))
	if le.Shell == "fish" { // it says what's wrong in its own output, and then where
		if b, _ := os.ReadFile(shellLog(tmp)); bytes.Contains(b, []byte("fish: ")) {
			l, _, _ := bytes.Cut(b[bytes.LastIndex(b, []byte("fish: ")):], []byte("\n"))
			last = strings.ToValidUTF8(string(l), "?")
		}
	}
	if last != "" {
		r.Problem += ": " + last
	}
	return r
}

// readDump reads what DumpLoginEnv wrote.
func readDump(file string) (env map[string]string, status int, err error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, 0, err
	}
	var list []string
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, 0, err
	}
	m := make(map[string]string, len(list))
	for _, kv := range list {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			m[k] = v
		}
	}
	status, _ = strconv.Atoi(m[statusVar])
	for _, k := range []string{envOutVar, statusVar, "AGENTYARD_SELF", "SHLVL", "PWD", "OLDPWD", "_"} {
		delete(m, k)
	}
	return m, status, nil
}

// lastOf is the last line of a log file.
func lastOf(file string) string {
	var tail tailBuffer
	if b, err := os.ReadFile(file); err == nil {
		tail.Write(b)
	}
	return strings.ToValidUTF8(tail.lastLine(), "?")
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
	if err := os.WriteFile(out+".part", b, 0o600); err != nil {
		return err
	}
	return os.Rename(out+".part", out) // there once it's whole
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

	Start *StartReport `json:"start,omitempty"`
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
