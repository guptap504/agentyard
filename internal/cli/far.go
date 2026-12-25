package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/proc"
	"github.com/guptap504/agentyard/internal/progress"
)

// far is another machine, as host add and host remove work on it: over ssh,
// one command at a time, as the user there.
type far struct {
	target     string
	base       []string // ssh's arguments
	started    context.Context
	rem        remoteOS
	goos, arch string
}

func newFar(ctx context.Context, target string, sshArgs []string) *far {
	return &far{target: target, started: ctx, rem: unixRemote{dir: ownDir},
		base: append([]string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3"}, sshArgs...)}
}

// ownDir is the folder of the agentyard of an account's owner.
const ownDir = ".agentyard"

func (f *far) runIn(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
	err := sshRun(ctx, append(append([]string{}, f.base...), "--", f.target, cmd), stdin, stdout)
	if f.started.Err() != nil {
		return hostStopped{f.started.Err()}
	}
	return err
}

func (f *far) run(cmd string, stdin io.Reader, stdout io.Writer) error {
	return f.runIn(f.started, cmd, stdin, stdout)
}

// out is what a short command there answers.
func (f *far) out(cmd string) (string, error) {
	ctx, stop := context.WithCancelCause(f.started)
	defer stop(nil)
	defer time.AfterFunc(answerTimeout, func() { stop(noAnswer("it didn't answer in " + progress.Short(answerTimeout))) }).Stop()
	b := answer{over: func() { stop(noAnswer("it answered with far more than was asked")) }}
	err := f.runIn(ctx, cmd, nil, &b)
	if why := context.Cause(ctx); why != nil && f.started.Err() == nil {
		return "", why
	}
	return strings.TrimSpace(string(b.b)), err
}

// ask is what agentyard there answers, one JSON object: the shell may greet
// before it.
func (f *far) ask(into any, args ...string) error {
	s, err := f.out(f.rem.agentyard(args...))
	if err != nil {
		return err
	}
	for l := range strings.Lines(s) {
		if strings.HasPrefix(l, "{") && json.Unmarshal([]byte(l), into) == nil {
			return nil
		}
	}
	return fmt.Errorf("agentyard there answered %q", oneLineOf(lastLine(s)))
}

// look is what agentyard's folder there is (remoteOS.look).
func (f *far) look() (string, error) {
	s, err := f.out(f.rem.look())
	if err != nil {
		return "", err
	}
	switch s = strings.TrimSpace(lastLine(s)); s {
	case "none", "there", "rest", "link":
		return s, nil
	}
	return "", fmt.Errorf("asked what %s is, it answered %q", f.rem.home(), oneLineOf(s))
}

// unreachable is a machine ssh doesn't get to.
type unreachable struct {
	target, hint string
	err          error
}

func (e unreachable) Error() string { return "ssh " + e.target + ": " + e.err.Error() }
func (e unreachable) Unwrap() error { return e.err }

// reach learns the machine's OS and CPU (uname, else Windows').
func (f *far) reach(rep *progress.Reporter) error {
	rep.Start(stepSSH, "connecting to "+f.target+" over ssh", nil)
	uname, err := f.out("uname -sm")
	goos, arch, ok := platformOf(uname)
	var none noAnswer
	if !ok && !errors.Is(err, errHostKeyChanged) && !errors.As(err, &none) {
		if w, werr := f.out(probeWindows); werr == nil {
			if a, home, isWin := windowsOf(w); isWin {
				goos, arch, ok, err = "windows", a, true, nil
				f.rem = winRemote{user: home, arch: a, dir: ownDir}
			}
		} else if exit := (interface{ ExitCode() int })(nil); errors.As(werr, &exit) && (exit.ExitCode() == 255 || exit.ExitCode() < 0) {
			err = werr // ssh's own, not that Windows has no uname
		}
	}
	if goos == "darwin" {
		f.rem = unixRemote{mac: arch, dir: ownDir}
	}
	if err != nil && !ok {
		hint := "ssh " + f.target + " must work without a password prompt (a key or your ssh agent); ~/.ssh/config applies"
		if errors.As(err, &none) {
			hint = "ssh " + f.target + " uname -sm in a terminal shows what it answers"
		} else if errors.Is(err, errHostKeyChanged) {
			hint = "find out why before you go on; ssh " + f.target + " in a terminal says which line of known_hosts is meant"
		} else if strings.Contains(err.Error(), "Host key verification failed") {
			hint = "ssh " + f.target + " once in a terminal, and confirm its host key there"
		}
		rep.Fail(stepSSH, "", err, hint, nil)
		return unreachable{f.target, hint, err}
	}
	if !ok {
		uname = or(oneLineOf(uname), "something unnamed")
		rep.Fail(stepSSH, "", fmt.Errorf("%s runs %s, which agentyard doesn't support yet", f.target, uname), "", nil)
		return fmt.Errorf("%s runs %s, which agentyard doesn't support yet (Linux, macOS and Windows on arm64 or x86_64)", f.target, uname)
	}
	f.goos, f.arch = goos, arch
	rep.OK(stepSSH, "reached "+f.target+": "+platformName(goos, arch), map[string]any{"os": goos, "arch": arch})
	return nil
}

// stream runs agentyard there with args, whose progress events it relays.
func (f *far) stream(rep *progress.Reporter, name string, args ...string) error {
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- f.run(f.rem.agentyard(args...), nil, pw); pw.Close() }()
	relayEvents(pr, name, rep)
	return <-done
}

// computerName is what this computer calls itself, for people elsewhere.
var computerName = func() string {
	run := func(name string, args ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		b, err := proc.CommandContext(ctx, name, args...).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	name := ""
	switch runtime.GOOS {
	case "darwin":
		name = run("/usr/sbin/scutil", "--get", "ComputerName")
	case "linux":
		b, _ := os.ReadFile("/etc/machine-info")
		for l := range strings.Lines(string(b)) {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "PRETTY_HOSTNAME="); ok {
				name = strings.Trim(v, `"'`)
			}
		}
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	return config.CleanName(name)
}

// word is text as a plain word for a command line there.
func word(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
