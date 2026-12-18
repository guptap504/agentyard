package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/setup"
)

// runSetup is `smolmesh setup [--check]`: install what smolmesh runs on
// (smolvm, Rex) as this user, or with --check only say what's there. Any
// daemon start runs it first when it's needed, so it's rarely typed.
func runSetup(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("setup", "setup [--check] [--json] [--color auto|always|never]", env)
	check := fs.Bool("check", false, "only report what's installed and what setup would do; change nothing")
	var pf progressFlags
	pf.register(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 0 {
		return usagef("usage: smolmesh setup [--check]")
	}
	r, err := pf.renderer(env, []string{"setup"}, false)
	if err != nil {
		return err
	}
	rep := progress.NewReporter(progress.SinkFunc(r.Event), "setup", progress.OpSetup, nil)
	o := setup.Options{Home: env.dir(), User: env.UserHome}
	var m setup.Manifest
	if *check {
		m, err = setup.Check(ctx, o, rep)
	} else {
		m, err = setup.Ensure(ctx, o, rep)
	}
	if errors.Is(err, setup.ErrMissing) {
		return errors.New("setup is needed: run smolmesh setup (any command that starts the daemon runs it too)")
	}
	if err != nil {
		return err
	}
	if !pf.json && !pf.quiet {
		if m.Sandbox == setup.SandboxNone {
			fmt.Fprintf(env.Stdout, "\nAgents on this machine run without isolation (%s).\n", m.SandboxWhy)
			if u := m.Upgrade; u != nil {
				fmt.Fprintf(env.Stdout, "For %s, an admin runs once:\n\n    %s\n\nthen %s.\n", u.Gives, u.Command, u.Then)
			}
		} else if !*check {
			fmt.Fprintf(env.Stdout, "\nReady: smolmesh finds these in %s.\n", setup.BinDir(env.dir()))
		}
	}
	return nil
}

// withSetup runs setup before start when this smolmesh's pins aren't set
// up yet: the first daemon start on a machine (or after an upgrade). Its
// steps go to the Reporter in ctx (the app's), else as text to w.
func withSetup(start func(ctx context.Context, dir, rexServer string) error, w io.Writer, user string) func(ctx context.Context, dir, rexServer string) error {
	return func(ctx context.Context, dir, rexServer string) error {
		if setup.Needed(dir) {
			rep := progress.From(ctx)
			if rep == nil {
				r := progress.NewRenderer(w, progress.RenderOptions{Agents: []string{"setup"}})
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

// isolationWarning is the standing notice on a machine with no sandbox:
// agents run as the user, and the admin step that would change it. ""
// when agents are isolated (or setup hasn't run).
func isolationWarning(home string) string {
	m, ok := setup.Load(home)
	if !ok || m.Sandbox != setup.SandboxNone {
		return ""
	}
	w := "Agents on this machine run without isolation, as you: they can read and change everything your account can (" + m.SandboxWhy + ")."
	if u := m.Upgrade; u != nil {
		w += " To isolate them, an admin runs once: " + u.Command + "; then " + u.Then + "."
	}
	return w
}
