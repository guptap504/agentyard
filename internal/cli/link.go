package cli

import (
	"context"
	"errors"
	"os"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/link"
)

// runLink is `agentyard link --stdio [--autostart] [--home DIR]`, what the
// other host's daemon runs over ssh (PLAN.md §7): a byte pump between
// stdin/stdout and this host's daemon's link socket. Exit 3 (with one
// link_error line on stdout) when no daemon runs here.
func runLink(ctx context.Context, args []string, env Env) (int, error) {
	fs := newFlagSet("link", "link --stdio [--autostart] [--home DIR]", env)
	stdio := fs.Bool("stdio", false, "pump stdin/stdout into this host's daemon (what ssh runs)")
	autostart := fs.Bool("autostart", false, "start the daemon if none runs")
	home := fs.String("home", "", "the agentyard home (default $AGENTYARD_HOME, else ~/.agentyard)")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return 0, flagErr(err)
	}
	if !*stdio || len(pos) > 0 {
		return 0, usagef("usage: agentyard link --stdio [--autostart] [--home DIR]\n\nOther hosts' daemons run it over ssh; you don't run it yourself. hosts: in mesh.yaml sets up the links.")
	}
	dir := env.dir()
	if *home != "" {
		dir = *home
	}
	var start func(context.Context) error
	if *autostart && env.StartDaemon != nil {
		start = func(ctx context.Context) error {
			if s, err := config.ReadSpace(dir); err == nil && s.Leaving {
				return config.ErrLeaving
			}
			if daemon.WasStopped(dir) {
				return errors.New("agentyard was stopped on that machine (agentyard down, or Stop in its app): agentyard daemon restart there, or opening its app, starts it")
			}
			if *home != "" {
				os.Setenv("AGENTYARD_HOME", dir) // the daemon it spawns reads it
			}
			return env.StartDaemon(ctx, dir, env.RexServer)
		}
	}
	in := env.Stdin
	if in == nil {
		in = os.Stdin
	}
	return link.Stdio(ctx, dir, in, env.Stdout, start), nil
}
