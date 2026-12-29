// Command agentyard is the host CLI (also the daemon and the guest
// subcommands). All behaviour lives in internal/cli.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/store"
	"github.com/guptap504/agentyard/internal/sys"
)

func main() {
	exe, _ := os.Executable()
	if home, err := os.UserHomeDir(); err == nil {
		// The Microsoft Store's runs from a copy. Not to remove that copy,
		// though: it couldn't delete itself.
		if a := os.Args[1:]; len(a) < 2 || a[0] != "guest" || a[1] != "uninstall" {
			code, ran, err := store.Run(exe, a, home)
			if err != nil {
				fmt.Fprintln(os.Stderr, "agentyard:", err)
			}
			if ran {
				os.Exit(code)
			}
		}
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
