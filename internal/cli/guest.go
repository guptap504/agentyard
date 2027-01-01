package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/guest"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/relay"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/userns"
)

const guestUsageText = `Usage (inside an agent VM; the harness runs these, not you):
  agentyard guest hook [--harness {other}] <Event>
                                relay one harness hook (JSON on stdin) to the broker; always exits 0
                                ({other}'s hooks are translated, and print JSON)
  agentyard guest mcp            the a2a MCP server on stdio
  agentyard guest relay [--proxy-port N | --ports]
                                a sandbox's end of its relay to the daemon, on stdio: the agent
                                socket and the HTTPS proxy in, what listens here and forwarded
                                ports out (--ports: a VM's, only those)
  agentyard guest connect HOST PORT
                                ssh's ProxyCommand in a sandbox with no network of its own:
                                a TCP connection on stdio, through the HTTPS proxy ($HTTPS_PROXY)
  agentyard guest reclaim DIR...  (on the host, in rootless Docker's user namespace) give a
                                stopped agent's files back to this user
  agentyard guest launch [--cd DIR] [--env-file F] [--env K=V]... [--login-env --report F
                         [--keep NAME,...]] [--start] -- [CMD...]
                                start a harness (on Windows, any unisolated agent's window): its
                                variables and folder, with --login-env the environment the
                                login shell sets up there, with --start after the agent's start
                                commands, then CMD or a shell
  agentyard guest shell [--sock S] [--cd DIR] [--env K=V]... [--note TEXT] -- [CMD...]
                                a tab of an agent with start commands: the account's shell, which
                                runs them after its startup files, then CMD if there's one
  agentyard guest window -- CMD...
                                (on the host) a sandboxed agent's Rex window: CMD in a terminal of
                                its own, its output without the image commands that would have
                                Rex open files on this machine
  agentyard guest uninstall [--list] [--purge] [--timeout D]
                                (on the host: Windows' uninstaller and upgrades) stop the app,
                                every agent, the daemon and agentyard's own Rex server cleanly,
                                then end what's left of this install's; --purge also removes this
                                agentyard home; --list only prints the agents that run
  agentyard guest end PIDFILE    end the harness a launch --replace PIDFILE started (and what it
                                started), if it still runs
  agentyard guest check HARNESS PROGRAM
                                (on the host, run by the daemon before agents use a new version)
                                try the program as an agent, with a stand-in for its provider, in
                                the empty home folder it's started with; what it found is JSON on
                                stdout, and it ends when stdin does
  agentyard guest login-env-dump  (run by launch's login shell) hand its environment back

Env: AGENTYARD_SOCK (default /run/agentyard.sock), AGENTYARD_STATE (default /state),
AGENTYARD_AGENT (a hint only), AGENTYARD_DEBUG=1 (say why on stderr).
`

// runGuest runs the guest subcommands. A hook always exits 0 and prints
// nothing but the broker's answer, so it never fails or confuses the harness.
func runGuest(ctx context.Context, args []string, env Env) int {
	start := time.Now()
	if len(args) == 0 {
		fmt.Fprint(env.Stderr, guestUsage())
		return exitUsage
	}
	switch args[0] {
	case "hook":
		harness, ev := hookArgs(args[1:])
		// An unknown harness is relayed as the default one's: a hook never fails.
		guest.Hook(ctx, guest.HookOptions{Event: ev, Harness: harness, Stdin: env.Stdin, Stdout: env.Stdout, Stderr: env.Stderr, Getenv: env.Getenv, Start: start})
		return exitOK
	case "connect":
		if len(args) != 3 {
			fmt.Fprint(env.Stderr, guestUsage())
			return exitUsage
		}
		if err := guest.Connect(ctx, cmp.Or(env.Getenv("HTTPS_PROXY"), env.Getenv("https_proxy")), args[1], args[2], env.Stdin, env.Stdout); err != nil {
			fmt.Fprintln(env.Stderr, "agentyard guest connect:", err)
			return exitFail
		}
		return exitOK
	case "mcp":
		in, ok := env.Stdin.(io.ReadCloser)
		if !ok {
			in = io.NopCloser(env.Stdin)
		}
		role := ""
		if len(args) == 3 && args[1] == "--role" {
			role = args[2]
		}
		err := guest.ServeMCP(ctx, guest.MCPOptions{
			In: in, Out: nopWriteCloser{env.Stdout}, Log: env.Stderr, Getenv: env.Getenv, Version: Version, Role: role,
		})
		if err != nil {
			fmt.Fprintf(env.Stderr, "agentyard guest mcp: %v\n", err)
			return exitFail
		}
		return exitOK
	case "launch":
		return runLaunch(args[1:], env)
	case "shell":
		return runGuestShell(ctx, args[1:], env)
	case "window":
		return runWindow(args[1:], env)
	case "end":
		if len(args) != 2 {
			fmt.Fprint(env.Stderr, guestUsage())
			return exitUsage
		}
		endPrevious(args[1])
		return exitOK
	case "login-env-dump":
		if err := guest.DumpLoginEnv(); err != nil {
			fmt.Fprintf(env.Stderr, "agentyard guest login-env-dump: %v\n", err)
			return exitFail
		}
		return exitOK
	case "check":
		want := 3
		switch {
		case len(args) > 1 && (args[1] == setup.Smolvm || args[1] == setup.Rex || args[1] == spec.GVisorTool || args[1] == setup.AdBlocker):
			want = 5
		case len(args) > 1 && (args[1] == setup.Devcontainer || args[1] == setup.Node || args[1] == setup.Browser):
			want = 4
		}
		if len(args) != want && !(want == 3 && len(args) == 4) { // a harness, with its plugin's folder
			fmt.Fprint(env.Stderr, guestUsage())
			return exitUsage
		}
		return runCheck(ctx, args[1], args[2], args[3:], env)
	case "reclaim":
		if len(args) < 2 {
			fmt.Fprint(env.Stderr, guestUsage())
			return exitUsage
		}
		if err := userns.ChownBack(args[1:]); err != nil {
			fmt.Fprintf(env.Stderr, "agentyard guest reclaim: %v\n", err)
			return exitFail
		}
		return exitOK
	case "relay":
		port := spec.ContainerProxyPort
		portsOnly := len(args) == 2 && args[1] == "--ports"
		if len(args) == 3 && args[1] == "--proxy-port" {
			if n, err := strconv.Atoi(args[2]); err == nil {
				port = n
			}
		}
		in, ok := env.Stdin.(io.ReadCloser)
		if !ok {
			in = io.NopCloser(env.Stdin)
		}
		sock := env.Getenv("AGENTYARD_SOCK")
		if sock == "" {
			sock = guest.DefaultSock
		}
		rw := relay.Stdio{Reader: in, WriteCloser: nopWriteCloser{env.Stdout}, OnClose: in.Close}
		run := func() error { return relay.Guest(ctx, rw, sock, fmt.Sprintf("127.0.0.1:%d", port), nil) }
		if portsOnly {
			run = func() error { return relay.GuestPorts(ctx, rw, harness.GuestAnswerAddr, nil) }
		}
		if err := run(); err != nil {
			fmt.Fprintf(env.Stderr, "agentyard guest relay: %v\n", err)
			return exitFail
		}
		return exitOK
	case "uninstall":
		return runUninstall(ctx, args[1:], env)
	case "help", "-h", "--help":
		fmt.Fprint(env.Stdout, guestUsage())
		return exitOK
	}
	fmt.Fprintf(env.Stderr, "agentyard guest: unknown subcommand %q\n%s", args[0], guestUsage())
	return exitUsage
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// hookArgs parses `hook [--harness <h>|--harness=<h>] [<Event>]`.
func hookArgs(rest []string) (harness, event string) {
	for len(rest) > 0 && strings.HasPrefix(rest[0], "--harness") {
		if v, ok := strings.CutPrefix(rest[0], "--harness="); ok {
			harness, rest = v, rest[1:]
		} else if len(rest) > 1 && rest[0] == "--harness" {
			harness, rest = rest[1], rest[2:]
		} else {
			rest = rest[1:]
		}
	}
	if len(rest) > 0 {
		event = rest[0]
	}
	return harness, event
}
