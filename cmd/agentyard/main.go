// Command agentyard is the host CLI (also the daemon and the guest
// subcommands). All behaviour lives in internal/cli.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/guptap504/agentyard/internal/cli"
)

func main() {
	exe, _ := os.Executable()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(cli.Run(ctx, os.Args[1:], cli.HostEnv(exe, os.Stdin, os.Stdout, os.Stderr)))
}
