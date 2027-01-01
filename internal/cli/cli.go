// Package cli is the agentyard command line. Run takes everything it touches
// from Env, so tests drive it without a terminal, a home dir or a daemon.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/guptap504/agentyard/internal/attachui"
	"github.com/guptap504/agentyard/internal/clean"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/versions"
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
	// Exe is the agentyard CLI: what host add copies to a machine like this
	// one ("" = this executable; the app sets the CLI beside it).
	Exe    string
	IsTTY  bool // stdout is a terminal
	ErrTTY bool // stderr is a terminal (the foreground daemon's log)
	Width  int  // terminal width, 0 if unknown
	TZ     string
	// Dial connects to the local daemon. It returns registry.ErrNoDaemon
	// when none is running.
	Dial func(ctx context.Context, dir string) (registry.Source, error)
	// StartDaemon starts a daemon in the background for dir, using Rex
	// server rexServer ("" = default), and returns once it answers. nil:
	// commands that need a daemon fail when none runs.
	StartDaemon func(ctx context.Context, dir, rexServer string) error
	// RexServer is the global -S flag (set by Run).
	RexServer string
	// Machines lists smolvm's machines (`smolvm machine ls`), so list and
	// status can tell stopped agents from running ones with no daemon.
	// nil: every agent is unknown without a daemon.
	Machines func(ctx context.Context) ([]driver.Machine, error)
	// Smolvm is the smolvm that clean, remove and status's disk line use
	// (machine list with mounts, delete). nil: they leave VMs alone.
	Smolvm clean.VMs
	// SmolvmCache is smolvm's cache dir, where VM disks and storage seeds
	// are ("": none, so their sizes aren't known).
	SmolvmCache string
	// Free reports the free space on a path's volume (disk.Free). nil:
	// status shows no disk line, and build runs no preflight.
	Free func(path string) (int64, error)
	// Size measures a path on disk (nil: disk.Allocated).
	Size func(path string) int64
	// Attach shows a Rex block in this terminal (nil: rexattach.Attach).
	Attach func(ctx context.Context, o rexattach.Options) (rexattach.Result, error)
	// Look lists a Rex session's windows and reads one (nil:
	// rexattach.Look).
	Look func(ctx context.Context, o rexattach.LookOptions) (rexattach.Peek, error)
	// Pick runs attach's go-to picker on this terminal (nil: attachui.Pick).
	Pick func(ctx context.Context, req attachui.PickRequest) (attachui.PickResult, error)
	// Exec runs a command on this terminal, such as ssh -t for attach on
	// another host (nil: os/exec with this process's stdio).
	Exec func(ctx context.Context, name string, args ...string) error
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

const usageText = `agentyard runs one coding agent per project, each in its own sandbox (a microVM,
gVisor or a dev container) and its own Rex session, and lets the agents hand
work to each other, on this machine and across machines over ssh.

Usage: agentyard [-S rex-server] <command> …

Start here
  add <path> [--name N] [--peer P]…  register a project folder; detects its toolchain (--no-detect skips);
                                     --harness {other} and --model M pick the coding agent
  peer <a> <b> [--one-way]           let a and b message each other (--one-way: only a → b)
  open <project>                     its agent started if stopped, in its session (agentyard attach or the app shows it)
  attach <project> [--window W]      the agent's window in this terminal (kitty, Ghostty…), like tmux attach; ctrl-\ detaches;
                                     ctrl-] then n/p window, j/k agent, c new shell, g go to (--shell starts in a new shell)
  shell <project> [--host] [-- cmd]  a new window in the session: a shell (or cmd) in its VM; --host: a shell on this machine
  list [flags]                       one line per agent, for pipes (agentyard list -h)
  status [--json]                    the daemon, each agent's state and inbox, tasks and traces
  send <agent> <message> [--wait S]  give an agent a task, as Messages does; --wait waits for its reply
  task <task-id> [--wait S]          a task's status and its reply

Agents
  up [projects…]                     start the resident agents, or the named ones, showing each step
  stop <project>                     stop one agent; its in-flight tasks fail back as stopped by user
  discard <project>#<task>           remove an ephemeral worker now: its window, VM and workspace (its task fails if open)
  restart <project>                  restart one agent to pick up spec changes (its conversation continues)
  down                               stop every agent, then the daemon and its Rex server (the only bulk stop)
  spec <project> [--json]            resolved spec, template hash and the spawn plan
  ports [agents…] [--json]           the ports agents' programs listen on, and this machine's forwards to them
  detect <project> [--apply]         re-run toolchain detection and show (or write) what changed
  unpeer <a> <b> [--one-way]         take back what peer allowed
  remove <project> [--purge]         stop its agent, close its terminals and unregister the project (--purge also deletes its VM and state)

Tasks
  log [-f] [--trace T] …             the audit log (agentyard log -h)
  accept <task> / defer <task>       hand a held message to its agent now, or once nobody is at its pane
  approve <task> / deny <task>       let a task through to an approval_required agent, or refuse it
  approve <project>                  see what its .agentyard.yaml asks for, and allow it or not
  rollback <agent> <task> [--yes]    show what undoing a task would remove; --yes restores the checkpoint
  git review|accept <project>        what the agent changed in .git that could run a command on this machine; accept it
  events [--json] [agents…]          stream the daemon's live progress (starts, builds, recovery)
  a2a status / a2a token             the A2A HTTP endpoint for outside agents and tools (a2a: in mesh.yaml)
  mcp                                an MCP server on stdio, for outside programs to manage agentyard as you
  skills [install|remove|show]       the agentyard skill, for your coding agents (Claude Code, Codex…) to manage it

Emergency stops (agents keep running)
  pause [trace] / resume [trace]     hold all delivery (or one trace's): nothing is typed or started; tasks queue
  kill [trace]                       cancel every open task in the trace (or all); nothing more is typed for them

Maintenance
  build [project]                    build missing templates ahead of time
  reset <project> --yes              wipe an agent's state (logins, history); it must be stopped
  clean [--yes] [--seeds] [--json]   list (or, with --yes, remove) unused templates, build leftovers and removed agents' VMs
  daemon [-S server]                 run the daemon in the foreground (other commands start it on demand)
  daemon restart                     restart the daemon on this build, e.g. after an upgrade (agents keep running)
  report [project] [-m text]         a problem as a GitHub issue to read and file: versions, errors, the last steps; no names or keys
  version

Hosts (agents on other machines are name@host; see hosts: in mesh.yaml)
  host add <name> <ssh-target>       set up another machine over ssh, as you (no root), in a folder of yours alone there (~/.agentyard-…), beside its owner's own agentyard
  host remove <name> [--yes]         stop and delete all of yours on that machine, after saying what that is; project folders stay
  host forward <name> on|off         whether that machine's agents use this machine's logins where it has none of its own (never a refresh token)
  host forward <name> switch         have them use this machine's, when another computer lends it its own too
  setup [--check]                    install Rex as you, no root (the first daemon start does it; smolvm comes with the first microVM agent)
  setup --export|--import FILE       your agents, machines and settings in one file, for a new or erased computer; no logins or keys
  service install|uninstall|status   run the daemon at login (launchd on macOS, systemd --user on Linux)
  link --stdio [--autostart]         what another host's daemon runs here over ssh (not for you to run)
  client --stdio                     what an app elsewhere (a phone's, a web app) runs here over ssh to show and drive your agents

Every tab in a project's session runs in its VM: agentyard shell, the spec's
windows:, and a plain tab you open in Rex.app (it becomes a VM shell).
Shells on this machine: agentyard shell --host, host: true windows, or tabs: host in mesh.yaml.

up, open, shell, restart, build and events show progress step by step: coloured on a
terminal (--color auto|always|never, NO_COLOR), plain in a pipe, --json for
JSON Lines; -q prints only the final line, -v adds the template build output.

Config: $AGENTYARD_HOME/mesh.yaml (default ~/.agentyard/mesh.yaml). Rex server:
agentyard's own, under $AGENTYARD_HOME/rex (the daemon runs it); -S or
$AGENTYARD_REX_SERVER names another.
`

// gettingStarted leads the help when there's no mesh.yaml yet.
const gettingStarted = `Getting started:
  agentyard add <path>    register a project folder (repeat for each project)
  agentyard peer a b      let agents a and b hand work to each other
  agentyard open a        start a's agent in its Rex session and show it

`

// printUsage prints the grouped help, with the getting-started lines first
// when no mesh.yaml exists yet.
func printUsage(w io.Writer, env Env) {
	if _, err := os.Stat(config.MeshFile(env.dir())); err != nil {
		fmt.Fprint(w, gettingStarted)
	}
	fmt.Fprint(w, withHarnesses(usageText))
}

var planned []string // commands named in the help but not built yet

// Run runs one agentyard command and returns its exit code.
func Run(ctx context.Context, args []string, env Env) int {
	if env.Dial == nil {
		env.Dial = func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }
	}
	for len(args) >= 2 && (args[0] == "-S" || args[0] == "--server") {
		env.RexServer, args = args[1], args[2:]
	}
	setup.UsePath(env.dir()) // setup's smolvm and rex first, however we were started
	if len(args) == 0 {
		printUsage(env.Stdout, env)
		return exitOK
	}
	if args[0] != "guest" {
		versions.Load(env.dir()) // the coding agents mesh.yaml may name
	}
	var err error
	switch cmd, rest := args[0], args[1:]; cmd {
	case "add":
		err = runAdd(rest, env)
	case "remove", "rm":
		err = runRemove(ctx, rest, env)
	case "list", "ls":
		err = runList(ctx, rest, env)
	case "spec":
		err = runSpec(rest, env)
	case "ports":
		err = runPorts(ctx, rest, env)
	case "status":
		err = runStatus(ctx, rest, env)
	case "accept", "approve", "deny", "defer":
		err = runHandOver(ctx, cmd, rest, env)
	case "pause", "resume", "kill":
		err = runEmergency(ctx, cmd, rest, env)
	case "daemon":
		err = runDaemon(ctx, rest, env)
	case "up":
		err = runUp(ctx, rest, env)
	case "down":
		err = runDown(ctx, rest, env)
	case "open":
		err = runOpen(ctx, rest, env)
	case "shell":
		err = runShell(ctx, rest, env)
	case "attach":
		err = runAttach(ctx, rest, env)
	case "stop":
		err = runOne(ctx, cmd, rest, env)
	case "discard":
		err = runDiscard(ctx, rest, env)
	case "restart":
		err = runRestart(ctx, rest, env)
	case "events":
		err = runEvents(ctx, rest, env)
	case "log":
		err = runLog(ctx, rest, env)
	case "report":
		err = runReport(ctx, rest, env)
	case "rollback":
		err = runRollback(ctx, rest, env)
	case "build":
		err = runBuild(ctx, rest, env)
	case "reset":
		err = runReset(ctx, rest, env)
	case "clean":
		err = runClean(ctx, rest, env)
	case "guest":
		return runGuest(ctx, rest, env) // inside agent VMs; its own exit rules
	case "version", "--version":
		fmt.Fprintln(env.Stdout, "agentyard", Version)
	case "help", "-h", "--help":
		if len(rest) > 0 && rest[0] == "guest" {
			fmt.Fprint(env.Stdout, guestUsage())
			break
		}
		printUsage(env.Stdout, env)
	case "peer":
		err = runPeer(rest, env, true)
	case "unpeer":
		err = runPeer(rest, env, false)
	case "detect":
		err = runDetect(rest, env)
	case "a2a":
		err = runA2A(ctx, rest, env)
	case "mcp":
		return runMCP(ctx, rest, env)
	case "send":
		return runSend(ctx, rest, env)
	case "task":
		return runTask(ctx, rest, env)
	case "skills":
		err = runSkills(rest, env)
	case "git":
		err = runGit(ctx, rest, env)
	case "pipe": // another machine's app reaching Rex here (pipe.go)
		err = runPipe(ctx, rest)
	case "link": // multi-host (link.go)
		var code int
		if code, err = runLink(ctx, rest, env); err == nil {
			return code
		}
	case "client": // an app elsewhere, over ssh (client.go)
		err = runClient(ctx, rest, env)
	case "setup":
		err = runSetup(ctx, rest, env)
	case "host":
		err = runHost(ctx, rest, env)
	case "space": // a space's own side of host add and host remove (space.go)
		err = runSpace(ctx, rest, env)
	case "service":
		err = runService(ctx, rest, env)
	default:
		for _, p := range planned {
			if cmd == p {
				err = fmt.Errorf("%s isn't built yet", cmd)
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
			fmt.Fprintf(env.Stderr, "agentyard: %v\nRun agentyard help for usage.\n", err)
		}
		return exitUsage
	default:
		for line := range strings.SplitSeq(err.Error(), "\n") {
			fmt.Fprintf(env.Stderr, "agentyard: %s\n", line)
		}
		return exitFail
	}
}

func (env Env) dir() string { return config.Dir(env.Getenv, env.UserHome) }

func (env Env) loadMesh() (*config.Mesh, error) {
	versions.Load(env.dir()) // which its agents' plans name
	m, err := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome)
	if err != nil {
		return nil, err
	}
	env.warn(m.Warnings)
	return m, nil
}

func (env Env) warn(warnings []string) {
	for _, w := range warnings {
		fmt.Fprintf(env.Stderr, "agentyard: warning: %s\n", w)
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
		fmt.Fprintf(env.Stderr, "Usage: agentyard %s\n", synopsis)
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
