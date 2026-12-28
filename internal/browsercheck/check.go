// Package browsercheck tries a new browser engine (Chromium, as CEF builds
// it) on this machine before the browser pane starts with it: agentyard's own
// engine program shows a page of its own with it, in a folder made for that,
// so nothing of the user's browsing is touched.
package browsercheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/versions"
)

// Framework is what a version's folder holds: the engine itself.
const Framework = "Chromium Embedded Framework.framework"

// EnvProgram names the engine program, for tests and development.
const EnvProgram = "AGENTYARD_BROWSER"

const program = "agentyard-browser"

// Program finds agentyard-browser, the program that runs the engine
// (desktop/browser/engine): $AGENTYARD_BROWSER, else the one beside this
// program, which may be the app or the agentyard command (a link to it on the
// PATH, too).
func Program() (string, error) {
	if p := os.Getenv(EnvProgram); p != "" {
		return p, nil
	}
	name := program
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(self); err == nil {
		self = p
	}
	p := filepath.Join(filepath.Dir(self), name)
	if fi, err := os.Stat(p); err != nil || fi.IsDir() {
		return "", fmt.Errorf("this agentyard came without its browser program (%s): install the agentyard app again", p)
	}
	return p, nil
}

// Options say what to try.
type Options struct {
	Program string // agentyard-browser
	Dir     string // the version's folder, which holds Framework
	Data    string // an empty folder for what the browser writes
	Log     func(string)
	Timeout time.Duration // 0: a minute
}

// Result is what trying it found.
type Result = versions.Result

// Run tries the version in o.Dir. An error means that it couldn't be tried.
func Run(ctx context.Context, o Options) (Result, error) {
	if o.Timeout == 0 {
		o.Timeout = time.Minute
	}
	if err := os.MkdirAll(o.Data, 0o700); err != nil {
		return Result{}, err
	}
	late := fmt.Errorf("it didn't finish within %s", o.Timeout)
	tctx, cancel := context.WithTimeoutCause(ctx, o.Timeout, late)
	defer cancel()
	cmd := sys.CommandContext(tctx, o.Program, "check", "--framework", filepath.Join(o.Dir, Framework), "--data", o.Data)
	cmd.WaitDelay = 2 * time.Second // its helpers may hold on to its output
	var said bytes.Buffer
	cmd.Stderr = &said
	start := time.Now()
	err := cmd.Run()
	res := Result{Took: time.Since(start)}
	if o.Log != nil && said.Len() > 0 {
		o.Log(strings.TrimSpace(said.String()))
	}
	if ctx.Err() != nil {
		return Result{}, context.Cause(ctx)
	}
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return res, nil
	}
	res.Failed = "it shows a page"
	if res.Why = lastLine(said.String()); tctx.Err() != nil {
		res.Why = late.Error()
	} else if _, ran := errors.AsType[*exec.ExitError](err); !ran {
		return Result{}, err
	} else if res.Why == "" {
		res.Why = err.Error()
	}
	return res, nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimSpace(s[strings.LastIndexByte(s, '\n')+1:])
}
