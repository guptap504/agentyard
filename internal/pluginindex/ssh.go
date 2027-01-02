package pluginindex

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/gitsafe"
	"github.com/guptap504/agentyard/internal/sshagent"
	"github.com/guptap504/agentyard/internal/sys"
)

// A repository can also be one that this machine's ssh key opens, on any git
// server: a private one. Its list and files are those of the branch that its
// job publishes to, which git gets into a bare clone under the home. Nothing of
// it is checked out or run. git and ssh use the user's own setup, as in their
// terminal; agentyard sees no key, and nothing is ever asked.

const (
	sshBranch = "published"
	sshFor    = time.Minute
)

var (
	sshRE   = regexp.MustCompile(`^(ssh://([A-Za-z0-9_][A-Za-z0-9._-]*@)?[A-Za-z0-9][A-Za-z0-9.-]*(:[0-9]{1,5})?/|[A-Za-z0-9_][A-Za-z0-9._-]*@[A-Za-z0-9][A-Za-z0-9.-]*:)[A-Za-z0-9_.~/][A-Za-z0-9_.~/+@%-]*$`)
	sshHost = regexp.MustCompile(`^(?:ssh://)?([^/:]+)(?::([0-9]+)/)?`)
	inGitRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*([./][A-Za-z0-9_-]+)*$`)
)

// IsSSH reports whether a repository is got with ssh.
func IsSSH(at string) bool { return sshRE.MatchString(at) }

// SSHHost is the server of one, as ssh is told it: git@github.com, and a port
// if it isn't the usual.
func SSHHost(at string) (host, port string) {
	m := sshHost.FindStringSubmatch(at)
	if m == nil {
		return "", ""
	}
	return m[1], m[2]
}

func cloneOf(home, repo string) string {
	return filepath.Join(home, "repos", Hash([]byte(repo))[:16]+".git")
}

var clones sync.Map // a lock for each, by folder

// fromSSH is the file at of a repository, or with "" its list, as it is there
// now. Files are of the list that was got last.
func fromSSH(ctx context.Context, home, repo, at string, most int64) ([]byte, error) {
	if home == "" {
		return nil, errors.New("there's no folder to keep it in")
	}
	if at != "" && !inGitRE.MatchString(at) {
		return nil, fmt.Errorf("%q is no file of it", at)
	}
	dir := cloneOf(home, repo)
	l, _ := clones.LoadOrStore(dir, &sync.Mutex{})
	mu := l.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, sshFor)
	defer cancel()
	if at != "" {
		if b, err := inClone(ctx, dir, at, most); err == nil || !errors.Is(err, errNoFile) {
			return b, err
		}
	}
	if err := fetch(ctx, dir, repo); err != nil {
		return nil, err
	}
	b, err := inClone(ctx, dir, cmp.Or(at, Name), most)
	if errors.Is(err, errNoFile) {
		return nil, fmt.Errorf("its branch %s has no %s", sshBranch, cmp.Or(at, Name))
	}
	return b, err
}

var errNoFile = errors.New("it isn't there")

func inClone(ctx context.Context, dir, at string, most int64) ([]byte, error) {
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		return nil, errNoFile
	}
	what := "refs/heads/" + sshBranch + ":" + at
	size, err := git(ctx, dir, "cat-file", "-s", what)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, errNoFile
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(string(size)), 10, 64); err != nil || n > most {
		return nil, fmt.Errorf("its %s is over %d KB", at, most>>10)
	}
	return git(ctx, dir, "cat-file", "blob", what)
}

func fetch(ctx context.Context, dir, repo string) error {
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if _, err := git(ctx, dir, "init", "--bare", "--quiet", "--template="); err != nil {
			return sshSays(ctx, repo, err)
		}
	}
	_, err := git(ctx, dir, "fetch", "--quiet", "--depth=1", "--no-tags", "--force", "--end-of-options", repo, "refs/heads/"+sshBranch+":refs/heads/"+sshBranch)
	return sshSays(ctx, repo, err)
}

// git runs one in a clone of ours, in the user's setup but for what would ask.
func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	env := append(gitsafe.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=ssh:https", "GIT_NO_LAZY_FETCH=1", "LC_ALL=C")
	// It's fetched into seldom, so it stays small without git's upkeep, which
	// would go on after git is done.
	full := []string{"--git-dir", dir, "-c", "maintenance.auto=false", "-c", "gc.auto=0", "-c", "core.hooksPath=" + filepath.Join(dir, "none"), "-c", "core.askPass="}
	if args[0] == "fetch" {
		ssh := os.Getenv("GIT_SSH_COMMAND")
		if ssh == "" {
			for _, kv := range gitsafe.Trusted(ctx, `^core\.sshcommand$`) {
				if _, v, ok := strings.Cut(kv, "="); ok {
					ssh = v
				}
			}
		}
		env = append(env, "GIT_SSH_COMMAND="+cmp.Or(ssh, "ssh")+" -o BatchMode=yes -o ConnectTimeout=15", "SSH_ASKPASS_REQUIRE=never")
		if runtime.GOOS == "darwin" && os.Getenv("SSH_AUTH_SOCK") == "" { // started without a terminal
			env = append(env, "SSH_AUTH_SOCK="+sshagent.Source())
		}
	}
	cmd := sys.CommandContext(ctx, "git", append(full, args...)...)
	cmd.Env, cmd.WaitDelay = env, 5*time.Second
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, &gitsafe.Error{Args: args, Err: err, Stderr: strings.TrimSpace(errs.String())}
	}
	return out.Bytes(), nil
}

// sshSays is what went wrong, and what the user can do about it.
func sshSays(ctx context.Context, repo string, err error) error {
	if err == nil {
		return nil
	}
	host, port := SSHHost(repo)
	try := "ssh -T " + host
	if port != "" {
		try = "ssh -T -p " + port + " " + host
	}
	_, server, ok := strings.Cut(host, "@")
	if !ok {
		server = host
	}
	said := err.Error()
	if e, ok := errors.AsType[*gitsafe.Error](err); ok {
		said = e.Stderr
	}
	has := func(s ...string) bool {
		for _, x := range s {
			if strings.Contains(said, x) {
				return true
			}
		}
		return false
	}
	switch {
	case errors.Is(err, exec.ErrNotFound) || has("xcode-select:"):
		return errors.New("this machine has no git, which a repository with an ssh address needs: install it there")
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || has("timed out"):
		return fmt.Errorf("%s didn't answer in time", server)
	case has("REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return fmt.Errorf("%s isn't the server this machine knew by that name: its key changed. Ask who runs it before you trust it again", server)
	case has("Host key verification failed", "authenticity of host"):
		return fmt.Errorf("this machine doesn't know %s yet: in its terminal, run %s once, and check what it asks", server, try)
	case has("Permission denied", "Too many authentication failures", "no such identity"):
		return fmt.Errorf("%s didn't accept this machine's ssh key. Add the key there, or, if it has a passphrase, load it with ssh-add. To try it, run %s in the machine's terminal", server, try)
	case has("couldn't find remote ref"):
		return fmt.Errorf("it has no branch named %s yet: its job makes that, with the list in it", sshBranch)
	case has("Repository not found", "does not exist", "does not appear to be a git repository", "could not be found"):
		return fmt.Errorf("%s has no such repository, or this machine's ssh key may not read it", server)
	case has("Could not resolve hostname", "Name or service not known"):
		return fmt.Errorf("there's no server %s that this machine can find", server)
	case has("Connection refused", "No route to host", "Network is unreachable", "Connection closed", "Connection reset"):
		return fmt.Errorf("%s can't be reached now", server)
	}
	if first := oneLine(strings.TrimPrefix(said, "fatal: ")); first != "" {
		if r := []rune(first); len(r) > 300 {
			first = string(r[:300]) + "…"
		}
		return errors.New(first)
	}
	return err
}

// dropClone removes what was got of a repository.
func dropClone(home, repo string) {
	if home == "" || !IsSSH(repo) {
		return
	}
	dir := cloneOf(home, repo)
	l, _ := clones.LoadOrStore(dir, &sync.Mutex{})
	mu := l.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	_ = os.RemoveAll(dir)
}
