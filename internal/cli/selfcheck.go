package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/guptap504/agentyard/internal/browsercheck"
	"github.com/guptap504/agentyard/internal/devcheck"
	"github.com/guptap504/agentyard/internal/gvisorcheck"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/rexcheck"
	"github.com/guptap504/agentyard/internal/selfcheck"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/smolvmcheck"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/versions"
)

// runCheck is agentyard guest check: this process's home folder is made for
// it (versions.Try), so nothing here reads or changes the user's own.
func runCheck(ctx context.Context, name, bin string, more []string, env Env) int {
	fail := func(err error) int {
		fmt.Fprintln(env.Stderr, "agentyard guest check:", err)
		return exitFail
	}
	home := env.Getenv(versions.EnvCheckHome)
	if h, err := os.UserHomeDir(); err != nil || home == "" || h != home {
		return fail(errors.New("it needs an empty home folder of its own, in HOME and " + versions.EnvCheckHome))
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() { // whoever started it is gone
		_, _ = io.Copy(io.Discard, env.Stdin)
		cancel(errors.New("the daemon that started it ended"))
	}()
	var res versions.Result
	var err error
	switch name {
	case setup.Devcontainer, setup.Node:
		o := devcheck.Options{}
		if err := json.Unmarshal([]byte(more[0]), &o); err != nil {
			return fail(err)
		}
		// The engine is the user's: it's found by their own home folder.
		for k, v := range o.Env {
			if err := os.Setenv(k, v); err != nil {
				return fail(err)
			}
		}
		o.Dir, o.Log = home, func(s string) { fmt.Fprintln(env.Stderr, s) }
		res, err = devcheck.Run(ctx, o)
	case setup.Rex:
		res, err = rexcheck.Run(ctx, rexcheck.Options{New: bin, Working: more[0], Server: more[1], Dir: home,
			Log: func(s string) { fmt.Fprintln(env.Stderr, s) }})
	case spec.GVisorTool:
		res, err = gvisorcheck.Run(ctx, gvisorcheck.Options{New: bin, Working: more[0], Rootfs: more[1], Dir: home,
			Log: func(s string) { fmt.Fprintln(env.Stderr, s) }})
	case setup.Browser:
		res, err = browsercheck.Run(ctx, browsercheck.Options{Program: more[0], Dir: bin, Data: filepath.Join(home, "browser"),
			Log: func(s string) { fmt.Fprintln(env.Stderr, s) }})
	case setup.AdBlocker:
		res, err = browsercheck.Run(ctx, browsercheck.Options{Program: more[0], Dir: more[1], Ads: bin, Data: filepath.Join(home, "browser"),
			Log: func(s string) { fmt.Fprintln(env.Stderr, s) }})
	case setup.Smolvm:
		res, err = smolvmcheck.Run(ctx, smolvmcheck.Options{New: bin, Working: more[0], Template: more[1], Dir: home,
			Log: func(s string) { fmt.Fprintln(env.Stderr, s) }})
	default:
		if len(more) > 0 {
			if err := plugins.UseDir(more[0]); err != nil {
				return fail(err)
			}
		}
		var exe string
		if exe, err = selfcheck.Exe(); err != nil {
			return fail(err)
		}
		res, err = selfcheck.Run(ctx, selfcheck.Options{Harness: name, Bin: bin, Home: home, Exe: exe,
			Log: func(f string, a ...any) { fmt.Fprintf(env.Stderr, f+"\n", a...) }})
	}
	if err != nil {
		return fail(err)
	}
	if err := json.NewEncoder(env.Stdout).Encode(res); err != nil {
		return fail(err)
	}
	return exitOK
}
