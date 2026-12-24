// Package gitsafe runs git on the host in a folder an agent can write,
// so that nothing the repo's own config names runs (PLAN.md §11 decision
// 8): agentyard's checkpoints and the app's git pane (internal/vcs) both
// run git through it.
package gitsafe

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/gitenv"
	"github.com/guptap504/agentyard/internal/proc"
)

// An agent can write its project's .git (it commits there), so the repo's
// config is the agent's to set. Keys that name a command would then run
// that command on the host when agentyard runs git there: off turns them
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
	"core.gitProxy=",
	"gc.auto=0", // it would run gc.recentObjectsHook
	"maintenance.auto=false",
	"submodule.recurse=false", // a submodule has a config of its own, which nobody read
	"fetch.recurseSubmodules=false",
	"push.recurseSubmodules=no",
	"status.submoduleSummary=false",
	"diff.ignoreSubmodules=dirty",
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

// Key is a git config key, split: Name and Section lower-case, Sub as it's
// written ("" when there is none).
type Key struct{ Section, Sub, Name, Full string }

// entry is one value of a key, and the scope it's from.
type entry struct {
	Key
	scope, value string
	bare         bool // the key alone, which git takes for true
}

// mine says whether e is from your config (the system's, your global one),
// not the repo's.
func (e entry) mine() bool { return e.scope == "system" || e.scope == "global" }

// entries is the config git reads in dir, in its order, includes followed.
// Listing it only reads files: it runs nothing. The names are the agent's, so
// they are split here, on NULs, and never by a regexp or at a space: a driver
// may be named with a no-break space, a = or bytes that aren't UTF-8.
func entries(ctx context.Context, dir string) ([]entry, error) {
	cmd := proc.CommandContext(ctx, "git", "-C", dir, "config", "--null", "--show-scope", "--list")
	cmd.Env = gitenv.Environ()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, &Error{Args: []string{"config", "--list"}, Err: err, Stderr: strings.TrimSpace(errb.String())}
	}
	var es []entry
	f := strings.Split(out.String(), "\x00")
	for i := 0; i+1 < len(f); i += 2 {
		k, v, ok := strings.Cut(f[i+1], "\n")
		first, last := strings.IndexByte(k, '.'), strings.LastIndexByte(k, '.')
		if first < 0 {
			continue
		}
		e := entry{Key: Key{Section: strings.ToLower(k[:first]), Name: strings.ToLower(k[last+1:]), Full: k}, scope: f[i], value: v, bare: !ok}
		if last > first {
			e.Sub = k[first+1 : last]
		}
		es = append(es, e)
	}
	return es, nil
}

// Keys are the config keys set in dir, each once: yours (the system's and
// your global config's) or the repo's own.
func Keys(ctx context.Context, dir string, yours bool) ([]Key, error) {
	es, err := entries(ctx, dir)
	if err != nil {
		return nil, err
	}
	var ks []Key
	for _, e := range es {
		if e.mine() == yours && !slices.Contains(ks, e.Key) {
			ks = append(ks, e.Key)
		}
	}
	return ks, nil
}

// off is the overrides that keep k from naming a command git runs, nil when
// it names none. fixedOverrides has those without a name in them.
func (k Key) off() []string {
	if k.Sub == "" {
		return nil
	}
	at := k.Section + "." + k.Sub
	switch k.Section + "." + k.Name {
	case "filter.clean", "filter.smudge", "filter.process":
		return []string{k.Full + "=", at + ".required=false"}
	case "diff.textconv", "diff.command", "merge.driver", "gpg.program", "gpg.defaultkeycommand", "credential.helper":
		return []string{k.Full + "="}
	case "hook.command", "hook.event": // git 2.54's hooks in config, which core.hooksPath leaves on
		return []string{at + ".enabled=false"}
	}
	return nil
}

// off is the -c arguments that turn off every command es names, or an error
// when it names one that no -c can.
func off(es []entry) ([]string, error) {
	var args []string
	for _, kv := range fixedOverrides {
		args = append(args, "-c", kv)
	}
	seen := map[string]bool{}
	for _, e := range es {
		for _, kv := range e.off() {
			// -c ends the key at the first =, and a name that isn't UTF-8
			// doesn't reach git unchanged everywhere.
			if strings.Contains(e.Sub, "=") || !utf8.ValidString(e.Sub) {
				return nil, fmt.Errorf("the config names a command as %q, which agentyard can't turn off, so it runs no git here: take it out of the config", e.Full)
			}
			if !seen[kv] {
				seen[kv] = true
				args = append(args, "-c", kv)
			}
		}
	}
	return args, nil
}

// noTransport refuses every way to another repo, whatever protocol.allow the
// repo's config has: a repo can say that its missing objects are fetched as
// they're needed (a partial clone), from a remote that is a command (ext::).
// Sync puts back the ones that aren't commands, and LocalOnly this machine's
// files, for agentyard's own clones and bundles.
const (
	noTransport = "GIT_ALLOW_PROTOCOL=none"
	LocalOnly   = "GIT_ALLOW_PROTOCOL=file"
	Sync        = "GIT_ALLOW_PROTOCOL=http:https:ssh:git:file"
)

// Run runs git in dir with the overrides (off) and the repo's config as view
// left it, its environment cleaned of what points
// git at another repo (gitenv) and with no terminal prompts, plus env. It
// returns stdout, trimmed; an error carries stderr.
func Run(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	out, err := Output(ctx, dir, env, nil, args...)
	return strings.TrimSpace(string(out)), err
}

// longest is how long a git may take whose caller set no end: one waits for
// good on a .gitignore (or index, or HEAD) that is a named pipe.
var longest = 10 * time.Minute

// Output is Run with stdout untrimmed, and extra -c arguments after ours
// (they win: the user's own config, see Trusted).
func Output(ctx context.Context, dir string, env, extra []string, args ...string) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, longest)
		defer cancel()
	}
	es, err := entries(ctx, dir)
	if err != nil {
		return nil, err
	}
	var where []string
	if args[0] != "clone" { // it makes a repo, and reads none's config
		v, err := look(ctx, dir, es)
		if err != nil {
			return nil, err
		}
		defer v.close()
		if where = v.env; v.tmp != "" { // nothing of the repo's config is left but what's harmless
			es = slices.DeleteFunc(es, func(e entry) bool { return !e.mine() })
		}
	}
	cs, err := off(es)
	if err != nil {
		return nil, err
	}
	full := append(append(append([]string{"-C", dir}, cs...), extra...), args...)
	cmd := proc.CommandContext(ctx, "git", full...)
	cmd.Env = append(append(gitenv.Environ(), "GIT_TERMINAL_PROMPT=0", noTransport, "GIT_NO_LAZY_FETCH=1"), append(where, env...)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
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
