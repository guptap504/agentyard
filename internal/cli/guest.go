package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/smolmesh/smolmesh/internal/guest"
)

const guestUsage = `Usage (inside an agent VM; the harness runs these, not you):
  smolmesh guest hook <Event>   relay one Claude Code hook (JSON on stdin) to the broker; always exits 0
  smolmesh guest mcp            the a2a MCP server on stdio

Env: SMOLMESH_SOCK (default /run/smolmesh.sock), SMOLMESH_STATE (default /state),
SMOLMESH_AGENT (a hint only), SMOLMESH_DEBUG=1 (say why on stderr).
`

// runGuest runs the guest subcommands. A hook always exits 0 and prints
// nothing but the broker's answer, so it never fails or confuses Claude.
func runGuest(ctx context.Context, args []string, env Env) int {
	start := time.Now()
	if len(args) == 0 {
		fmt.Fprint(env.Stderr, guestUsage)
		return exitUsage
	}
	switch args[0] {
	case "hook":
		ev := ""
		if len(args) > 1 {
			ev = args[1]
		}
		guest.Hook(ctx, guest.HookOptions{Event: ev, Stdin: env.Stdin, Stdout: env.Stdout, Stderr: env.Stderr, Getenv: env.Getenv, Start: start})
		return exitOK
	case "mcp":
		in, ok := env.Stdin.(io.ReadCloser)
		if !ok {
			in = io.NopCloser(env.Stdin)
		}
		err := guest.ServeMCP(ctx, guest.MCPOptions{
			In: in, Out: nopWriteCloser{env.Stdout}, Log: env.Stderr, Getenv: env.Getenv, Version: Version,
		})
		if err != nil {
			fmt.Fprintf(env.Stderr, "smolmesh guest mcp: %v\n", err)
			return exitFail
		}
		return exitOK
	case "help", "-h", "--help":
		fmt.Fprint(env.Stdout, guestUsage)
		return exitOK
	}
	fmt.Fprintf(env.Stderr, "smolmesh guest: unknown subcommand %q\n%s", args[0], guestUsage)
	return exitUsage
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
