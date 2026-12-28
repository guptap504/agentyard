// Command agentyard is the host CLI (also the daemon and the guest
// subcommands). All behaviour lives in internal/cli.
package main

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
)

func main() {
	exe, _ := os.Executable()
	if home, err := os.UserHomeDir(); err == nil {
		config.EnterSpace(exe, home)
		spec.SmolvmStateDir = os.Getenv("SMOLVM_DATA_DIR") // which it may have set
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Beside the file itself are the builds for other machines, not beside a
	// link to it (macOS gives the link's path).
	if to, err := os.Readlink(exe); err == nil && to != "" {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
	}
	code := cli.Run(ctx, os.Args[1:], cli.HostEnv(exe, os.Stdin, os.Stdout, os.Stderr))
	sys.EndTied()
	os.Exit(code)
}
