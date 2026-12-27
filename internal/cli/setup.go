package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/versions"
)

// runSetup is `agentyard setup [--check]`: install what agentyard runs on
// (smolvm, Rex) as this user, or with --check only say what's there. Any
// daemon start runs it first when it's needed, so it's rarely typed. With
// --export or --import it's the user's settings that are set up, from one
// file (backup.go), and nothing is installed.
func runSetup(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("setup", "setup [--check] [--json] [--color auto|always|never], setup --export FILE, or setup --import FILE [--id backup|own] [--yes]", env)
	check := fs.Bool("check", false, "only report what's installed and what setup would do; change nothing")
	export := fs.String("export", "", "back up agentyard's settings (agents, machines, links, this computer's id) to this file; no logins or keys")
	from := fs.String("import", "", "put the settings of such a file in place of this computer's, after saying what that changes")
	id := fs.String("id", "", "with --import: backup when this computer takes the place of the one it's from, own when both stay in use (unset: own if a machine knows this one already)")
	yes := fs.Bool("yes", false, "with --import: don't ask")
	var pf progressFlags
	pf.register(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	switch {
	case len(pos) > 0, *export != "" && *from != "", *check && *export+*from != "", *from == "" && (*id != "" || *yes):
		return usagef("usage: agentyard setup [--check], agentyard setup --export FILE, or agentyard setup --import FILE [--id backup|own] [--yes]")
	case *id != "" && *id != "backup" && *id != "own":
		return usagef("--id is backup or own")
	case *export != "":
		return runExport(env, *export)
	case *from != "":
		return runImport(ctx, env, *from, *id, *yes)
	}
	r, err := pf.renderer(env, []string{"setup"}, false)
	if err != nil {
		return err
	}
	rep := progress.NewReporter(progress.SinkFunc(r.Event), "setup", progress.OpSetup, nil)
	versions.Load(env.dir()) // the smolvm in use may be a newer one
	o := setup.Options{Home: env.dir(), User: env.UserHome}
	var m setup.Manifest
	if *check {
		m, err = setup.Check(ctx, o, rep)
	} else {
		m, err = setup.Ensure(ctx, o, rep)
	}
	if errors.Is(err, setup.ErrMissing) {
		return errors.New("setup is needed: run agentyard setup (any command that starts the daemon runs it too)")
	}
	if err != nil {
		return err
	}
	if !pf.json && !pf.quiet {
		if m.Sandbox == setup.SandboxNone {
			fmt.Fprintf(env.Stdout, "\nAgents on this machine run without isolation (%s).\n", m.SandboxWhy)
			if u := m.AdminStep(); u != nil {
				fmt.Fprintf(env.Stdout, "For %s, an admin runs once:\n\n    %s\n\nthen %s.\n", u.Gives, u.Command, u.Then)
			}
		} else if !*check {
			fmt.Fprintf(env.Stdout, "\nReady: agentyard finds these through %s.\n", setup.BinDir(env.dir()))
		}
	}
	return nil
}

// withSetup runs setup before start when this agentyard's pins aren't set
// up yet: the first daemon start on a machine (or after an upgrade). Its
// steps go to the Reporter in ctx (the app's), else as text to w, with
// its downloads' bytes on a line that updates when w is a terminal (live).
func withSetup(start func(ctx context.Context, dir, rexServer string) error, w io.Writer, user string, live bool) func(ctx context.Context, dir, rexServer string) error {
	return func(ctx context.Context, dir, rexServer string) error {
		if setup.Needed(dir) {
			rep := progress.From(ctx)
			if rep == nil {
				r := progress.NewRenderer(w, progress.RenderOptions{Agents: []string{"setup"}, Live: live})
				rep = progress.NewReporter(progress.SinkFunc(r.Event), "setup", progress.OpSetup, nil)
			}
			if _, err := setup.Ensure(ctx, setup.Options{Home: dir, User: user}, rep); err != nil {
				return fmt.Errorf("setting up this machine: %w", err)
			}
			setup.UsePath(dir)
		}
		return start(ctx, dir, rexServer)
	}
}
