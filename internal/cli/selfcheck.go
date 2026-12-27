package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/guptap504/agentyard/internal/selfcheck"
	"github.com/guptap504/agentyard/internal/versions"
)

// runCheck is agentyard guest check: this process's home folder is made for
// it (versions.Try), so nothing here reads or changes the user's own.
func runCheck(ctx context.Context, harness, bin string, env Env) int {
	fail := func(err error) int {
		fmt.Fprintln(env.Stderr, "agentyard guest check:", err)
		return exitFail
	}
	home := env.Getenv(versions.EnvCheckHome)
	if h, err := os.UserHomeDir(); err != nil || home == "" || h != home {
		return fail(errors.New("it needs an empty home folder of its own, in HOME and " + versions.EnvCheckHome))
	}
	exe, err := selfcheck.Exe()
	if err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() { // whoever started it is gone
		_, _ = io.Copy(io.Discard, env.Stdin)
		cancel(errors.New("the daemon that started it ended"))
	}()
	res, err := selfcheck.Run(ctx, selfcheck.Options{Harness: harness, Bin: bin, Home: home, Exe: exe,
		Log: func(f string, a ...any) { fmt.Fprintf(env.Stderr, f+"\n", a...) }})
	if err != nil {
		return fail(err)
	}
	if err := json.NewEncoder(env.Stdout).Encode(res); err != nil {
		return fail(err)
	}
	return exitOK
}
