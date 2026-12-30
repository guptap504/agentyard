// Package browsercheck tries a new browser engine (Chromium, as CEF builds
// it) on this machine before the browser pane starts with it: agentyard's own
// engine program shows a page of its own with it, in a folder made for that,
// so nothing of the user's browsing is touched.
package browsercheck

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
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
var Framework = FrameworkOn(runtime.GOOS)

// FrameworkOn is Framework on another system. A Mac's has its files in an order
// of its own; the others' are in one folder (setup.InstallBrowser).
func FrameworkOn(goos string) string {
	if goos == "darwin" {
		return "Chromium Embedded Framework.framework"
	}
	return "Chromium"
}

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
		name = Library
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

// library is what the engine program is on Windows, where Chromium's sandbox
// needs a program of CEF's own, bootstrap.exe, to start it: that one loads the
// library of its own name beside it, and Chromium from there too.
const library = ".dll"

// Library is the engine program's file on Windows.
const Library = program + library

// Start is what to run for the engine program with the Chromium in framework.
// It's program itself, or on Windows a copy of bootstrap.exe beside a copy of
// program, both named by what's in that: an app that was updated leaves alone
// those that an earlier one still runs, and takes away the others.
func Start(program, framework string) (string, error) {
	if filepath.Ext(program) != library {
		return program, nil
	}
	b, err := os.ReadFile(program)
	if err != nil {
		return "", err
	}
	boot, err := os.ReadFile(filepath.Join(framework, "bootstrap.exe"))
	if err != nil {
		return "", err
	}
	stem := strings.TrimSuffix(filepath.Base(program), library) + "-"
	name := stem + fmt.Sprintf("%x", sha256.Sum256(b))[:16]
	old, _ := filepath.Glob(filepath.Join(framework, stem+"*"))
	for _, p := range old {
		if !strings.HasPrefix(filepath.Base(p), name) {
			_ = os.Remove(p) // one that runs stays
		}
	}
	exe := filepath.Join(framework, name+".exe")
	return exe, errors.Join(put(filepath.Join(framework, name+library), b), put(exe, boot))
}

// put writes b to path unless it's there. No one sees half of it.
func put(path string, b []byte) error {
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, b) {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Able says why this computer can run no engine, whichever its version: it's
// asked before one is downloaded. Only Linux has reasons.
func Able(ctx context.Context, program string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	if _, err := os.Stat(program); err != nil {
		return err
	}
	b, err := sys.CommandContext(ctx, program, "able").CombinedOutput()
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist): // what loads it
		return errors.New("Chromium runs on a Linux with glibc only, and this one has another C library (as Alpine has musl)")
	case reason(string(b)) != "":
		return errors.New(reason(string(b)))
	}
	return err
}

// Options say what to try.
type Options struct {
	Program string // agentyard-browser (Program)
	Dir     string // the version's folder, which holds Framework
	Data    string // an empty folder for what the browser writes
	Ads     string // an ad blocker's folder, if that's what is tried: Dir is known to work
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
	framework := filepath.Join(o.Dir, Framework)
	exe, err := Start(o.Program, framework)
	if err != nil {
		return Result{}, err
	}
	args := []string{"check", "--framework", framework, "--data", o.Data}
	if o.Ads != "" {
		args = append(args, "--ads", o.Ads)
	}
	cmd := sys.CommandContext(tctx, exe, args...)
	cmd.Dir = o.Data                // not in the user's folder, which Chromium's processes would open
	cmd.WaitDelay = 2 * time.Second // its helpers may hold on to its output
	var said bytes.Buffer
	cmd.Stderr = &said
	start := time.Now()
	err = cmd.Run()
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
	if res.Failed = "it shows a page"; o.Ads != "" {
		res.Failed = "it blocks an ad"
	}
	if res.Why = reason(said.String()); tctx.Err() != nil {
		res.Why = late.Error()
	} else if _, ran := errors.AsType[*exec.ExitError](err); !ran {
		return Result{}, err
	} else if res.Why == "" {
		res.Why = err.Error()
	}
	return res, nil
}

// reason is why the program ended, by what it said: its own last line, or how
// Chromium crashed, or the last line of all.
func reason(said string) string {
	var own, crash, last string
	for l := range strings.Lines(said) {
		l = strings.TrimSpace(l)
		if x, ok := strings.CutPrefix(l, program+": "); ok {
			own = x
		} else if crash == "" && strings.HasPrefix(l, "SIG") { // as Go says it
			crash = "Chromium crashed (" + l + ")"
		}
		if l != "" {
			last = l
		}
	}
	return cmp.Or(own, crash, last)
}
