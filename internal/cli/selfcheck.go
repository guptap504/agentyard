package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/guptap504/agentyard/internal/selfcheck"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/smolvmcheck"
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
	if name == setup.Smolvm {
		res, err = smolvmcheck.Run(ctx, smolvmcheck.Options{New: bin, Working: more[0], Template: more[1], Dir: home,
			Log: func(s string) { fmt.Fprintln(env.Stderr, s) }})
	} else {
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
