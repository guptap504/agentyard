// Command agentyard is the host CLI (also the daemon and the guest
// subcommands). All behaviour lives in internal/cli.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/proc"
	"github.com/guptap504/agentyard/internal/spec"
)

func main() {
	exe, _ := os.Executable()
	if home, err := os.UserHomeDir(); err == nil {
		config.EnterSpace(exe, home)
		spec.SmolvmStateDir = os.Getenv("SMOLVM_DATA_DIR") // which it may have set
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	code := cli.Run(ctx, os.Args[1:], cli.HostEnv(exe, os.Stdin, os.Stdout, os.Stderr))
	proc.EndTied()
	os.Exit(code)
}
