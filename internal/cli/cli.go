// Package cli is the smolmesh command line. Run takes everything it touches
// from Env, so tests drive it without a terminal, a home dir or a daemon.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/registry"
)

// Version is set at build time with -ldflags "-X …/cli.Version=…".
var Version = "dev"

// Env is the outside world as the CLI sees it.
type Env struct {
	Stdin          io.Reader // the guest commands read it (hook input, MCP stdio)
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	UserHome       string
	Cwd            string
	IsTTY          bool // stdout is a terminal
	ErrTTY         bool // stderr is a terminal (the foreground daemon's log)
	Width          int  // terminal width, 0 if unknown
	TZ             string
	// Dial connects to the local daemon. It returns registry.ErrNoDaemon
	// when none is running.
	Dial func(ctx context.Context, dir string) (registry.Source, error)
	// StartDaemon starts a daemon in the background for dir, using Rex
	// server rexServer ("" = default), and returns once it answers. nil:
	// commands that need a daemon fail when none runs.
	StartDaemon func(ctx context.Context, dir, rexServer string) error
	// RexServer is the global -S flag (set by Run).
	RexServer string
}

// Exit codes.
const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2
)

// usageError is a mistake in how the command was called (exit 2). Quiet
// means the details were already printed (by the flag package).
type usageError struct {
	msg   string
	quiet bool
}

func (e usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error { return usageError{msg: fmt.Sprintf(format, args...)} }

const usage = `smolmesh links project agents (each in its own smolvm VM, in its own Rex
session) into a mesh. See PLAN.md.

Usage: smolmesh [-S rex-server] <command> …

  smolmesh add <path> [--name NAME]   register a project folder in the mesh
  smolmesh remove <project>           unregister a project
  smolmesh list [flags]               one line per agent, for pipes (smolmesh list -h)
  smolmesh spec <project> [--json]    resolved spec, template hash, and the spawn plan
  smolmesh status [--json]            the daemon, each agent's state and inbox, tasks and traces
  smolmesh up [projects…]             start the resident agents, or the named ones, showing each step
  smolmesh down                       stop every agent, then the daemon (the only bulk stop)
  smolmesh open <project>             the project's Rex session: its agent (started if stopped) and windows
  smolmesh stop <project>             stop one agent; its in-flight tasks fail back as stopped by user
  smolmesh restart <project>          restart one agent to pick up spec changes (--continue)
  smolmesh events [--json] [agents…]  stream the daemon's live progress (starts, builds, recovery), until Ctrl-C
  smolmesh accept <task>              hand a held message to its agent (skips the inbound policy)
  smolmesh approve <task>             let a task through to an approval_required agent
  smolmesh deny <task>                refuse it; the sender is told
  smolmesh log [-f] [--trace T] …     the audit log (smolmesh log -h)
  smolmesh rollback <agent> <task>    restore the project folder to its checkpoint before the task
  smolmesh build [project]            build missing templates ahead of time
  smolmesh reset <project> --yes      wipe an agent's state (logins, history); it must be stopped
  smolmesh daemon [-S server]         run the daemon in the foreground (the commands above start it on demand)
  smolmesh version
  smolmesh guest hook <Event> | mcp   run inside agent VMs (hooks, the a2a MCP server)

Not built yet: defer, pause, resume, kill, link.

up, open, restart, build and events show progress step by step: coloured on a
terminal (--color auto|always|never, NO_COLOR), plain in a pipe, --json for
JSON Lines; -q prints only the final line, -v adds the template build output.

Config: $SMOLMESH_HOME/mesh.yaml (default ~/.smolmesh/mesh.yaml). Rex server:
-S, else $SMOLMESH_REX_SERVER, else your default server.
`

var planned = []string{"defer", "pause", "resume", "kill", "link"}

// Run runs one smolmesh command and returns its exit code.
func Run(ctx context.Context, args []string, env Env) int {
	if env.Dial == nil {
		env.Dial = func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }
	}
	for len(args) >= 2 && (args[0] == "-S" || args[0] == "--server") {
		env.RexServer, args = args[1], args[2:]
	}
	if len(args) == 0 {
		fmt.Fprint(env.Stderr, usage)
		return exitUsage
	}
	var err error
	switch cmd, rest := args[0], args[1:]; cmd {
	case "add":
		err = runAdd(rest, env)
	case "remove", "rm":
		err = runRemove(rest, env)
	case "list", "ls":
		err = runList(ctx, rest, env)
	case "spec":
		err = runSpec(rest, env)
	case "status":
		err = runStatus(ctx, rest, env)
	case "accept", "approve", "deny":
		err = runHandOver(ctx, cmd, rest, env)
	case "daemon":
		err = runDaemon(ctx, rest, env)
	case "up":
		err = runUp(ctx, rest, env)
	case "down":
		err = runDown(ctx, rest, env)
	case "open":
		err = runOpen(ctx, rest, env)
	case "stop":
		err = runOne(ctx, cmd, rest, env)
	case "restart":
		err = runRestart(ctx, rest, env)
	case "events":
		err = runEvents(ctx, rest, env)
	case "log":
		err = runLog(ctx, rest, env)
	case "rollback":
		err = runRollback(ctx, rest, env)
	case "build":
		err = runBuild(ctx, rest, env)
	case "reset":
		err = runReset(ctx, rest, env)
	case "guest":
		return runGuest(ctx, rest, env) // inside agent VMs; its own exit rules
	case "version", "--version":
		fmt.Fprintln(env.Stdout, "smolmesh", Version)
	case "help", "-h", "--help":
		fmt.Fprint(env.Stdout, usage)
	default:
		for _, p := range planned {
			if cmd == p {
				err = fmt.Errorf("%s isn't built yet (PLAN.md §10 Phase 2, later slices)", cmd)
			}
		}
		if err == nil {
			err = usagef("unknown command %q", cmd)
		}
	}
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, flag.ErrHelp):
		return exitOK
	case errors.As(err, new(usageError)):
		var ue usageError
		errors.As(err, &ue)
		if !ue.quiet {
			fmt.Fprintf(env.Stderr, "smolmesh: %v\nRun smolmesh help for usage.\n", err)
		}
		return exitUsage
	default:
		for _, line := range strings.Split(err.Error(), "\n") {
			fmt.Fprintf(env.Stderr, "smolmesh: %s\n", line)
		}
		return exitFail
	}
}

func (env Env) dir() string { return config.Dir(env.Getenv, env.UserHome) }

func (env Env) loadMesh() (*config.Mesh, error) {
	m, err := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome)
	if err != nil {
		return nil, err
	}
	env.warn(m.Warnings)
	return m, nil
}

func (env Env) warn(warnings []string) {
	for _, w := range warnings {
		fmt.Fprintf(env.Stderr, "smolmesh: warning: %s\n", w)
	}
}

// parseFlags parses flags that may come before or after positional
// arguments ("spec backend --json" and "spec --json backend" both work).
func parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		if args[0] == "--" {
			return append(pos, args[1:]...), nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func newFlagSet(name, synopsis string, env Env) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(env.Stderr, "Usage: smolmesh %s\n", synopsis)
		fs.PrintDefaults()
	}
	return fs
}

// flagErr turns a flag parse error into a usage error (the flag package has
// already printed the details and the command's usage).
func flagErr(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	return usageError{msg: err.Error(), quiet: true}
}
