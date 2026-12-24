// Package gitsafe runs git on the host in a folder an agent can write,
// so that nothing the repo's own config names runs (PLAN.md §11 decision
// 8): agentyard's checkpoints and the app's git pane (internal/vcs) both
// run git through it.
package gitsafe

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/guptap504/agentyard/internal/gitenv"
	"github.com/guptap504/agentyard/internal/proc"
)

// An agent can write its project's .git (it commits there), so the repo's
// config is the agent's to set. Keys that name a command would then run
// that command on the host when agentyard runs git there: Args turns them
// all off for agentyard's own git calls (command-line -c wins over every
// config file).
//
// checkStat and trustctime: a sandbox sees the folder's files with other
// owners (uid 1000 or 0 for your 501), so with git's defaults each side's
// git rehashes every file after the other's and rewrites the index. Only
// size and whole-second mtime are compared, here and in every agent
// (spec.GitEnv), so they agree.
var fixedOverrides = []string{
	"core.fsmonitor=false",
	"core.hooksPath=/dev/null", // update-ref runs reference-transaction hooks
	"core.sshCommand=",
	"core.pager=cat",
	"core.editor=true",
	"core.askPass=",
	"core.alternateRefsCommand=",
	"credential.helper=",
	"diff.external=",
	"gpg.program=",
	"gpg.ssh.program=",
	"gpg.x509.program=",
	"uploadpack.packObjectsHook=",
	"sequence.editor=true",
	"core.checkStat=minimal",
	"core.trustctime=false",
}

// commandKeys are the per-driver keys that run a command: filter.<x>.clean
// and friends.
const commandKeys = `^(filter|diff|merge)\..+\.(clean|smudge|process|textconv|command|driver)$`

// Args is the -c arguments for a git run in dir.
func Args(ctx context.Context, dir string) []string {
	var args []string
	for _, kv := range fixedOverrides {
		args = append(args, "-c", kv)
	}
	// git config only reads files (includes too): it runs nothing.
	cmd := proc.CommandContext(ctx, "git", "-C", dir, "config", "--name-only", "--get-regexp", commandKeys)
	cmd.Env = gitenv.Environ()
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run() // exit 1: no such keys
	seen := map[string]bool{}
	for k := range strings.FieldsSeq(out.String()) {
		if seen[k] {
			continue
		}
		seen[k] = true
		args = append(args, "-c", k+"=")
		if strings.HasPrefix(k, "filter.") {
			name := k[:strings.LastIndex(k, ".")]
			if !seen[name+".required"] {
				seen[name+".required"] = true
				args = append(args, "-c", name+".required=false")
			}
		}
	}
	return args
}

// Run runs git in dir with Args, its environment cleaned of what points
// git at another repo (gitenv) and with no terminal prompts, plus env. It
// returns stdout, trimmed; an error carries stderr.
func Run(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	out, err := Output(ctx, dir, env, nil, args...)
	return strings.TrimSpace(string(out)), err
}

// Output is Run with stdout untrimmed, and extra -c arguments after Args
// (they win over Args: the user's own config, see Trusted).
func Output(ctx context.Context, dir string, env, extra []string, args ...string) ([]byte, error) {
	return Feed(ctx, dir, nil, env, extra, args...)
}

// stopWait is how long a git that was told to stop has to do so.
const stopWait = 3 * time.Second

// Feed is Output with stdin.
func Feed(ctx context.Context, dir string, stdin io.Reader, env, extra []string, args ...string) ([]byte, error) {
	full := append(append(append([]string{"-C", dir}, Args(ctx, dir)...), extra...), args...)
	cmd := proc.CommandContext(ctx, "git", full...)
	cmd.Env = append(append(gitenv.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"), env...) // C: callers read what git says
	cmd.Stdin = stdin
	// Killed outright, git leaves its lock files, and what it started (ssh)
	// holds our pipes: asked to end it removes the first and stops the second.
	if runtime.GOOS != "windows" {
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	}
	cmd.WaitDelay = stopWait
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		return out.Bytes(), &Error{Args: args, Err: err, Stderr: msg}
	}
	return out.Bytes(), nil
}

// Error is a git run that failed: Stderr is what git said.
type Error struct {
	Args   []string
	Err    error
	Stderr string
}

func (e *Error) Error() string {
	return fmt.Sprintf("git %s: %v: %s", strings.Join(e.Args, " "), e.Err, e.Stderr)
}

func (e *Error) Unwrap() error { return e.Err }

// Trusted is -c arguments that put back the values of the keys matching
// re (a git config regexp) from your own config: the system's and your
// global one, which no agent writes (an unisolated agent is you). Given
// after Args, they win over it and over the repo's own config: for a
// multi-valued key (credential.helper), the empty value Args gives resets
// the list first. A key you don't set stays as Args has it.
func Trusted(ctx context.Context, re string) []string {
	var args []string
	for _, scope := range []string{"--system", "--global"} {
		cmd := proc.CommandContext(ctx, "git", "config", scope, "--includes", "--null", "--get-regexp", re)
		cmd.Env = gitenv.Environ()
		cmd.Dir = os.TempDir()
		var out bytes.Buffer
		cmd.Stdout = &out
		if cmd.Run() != nil {
			continue // exit 1: none set; no such file
		}
		for rec := range strings.SplitSeq(out.String(), "\x00") {
			k, v, ok := strings.Cut(rec, "\n")
			if !ok || k == "" {
				continue
			}
			args = append(args, "-c", k+"="+v)
		}
	}
	return args
}
