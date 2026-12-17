// Command smolmesh is the host CLI (also the daemon and the guest
// subcommands). All behaviour lives in internal/cli.
package main

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/term"

	"github.com/smolmesh/smolmesh/internal/cli"
	"github.com/smolmesh/smolmesh/internal/control"
	"github.com/smolmesh/smolmesh/internal/disk"
	"github.com/smolmesh/smolmesh/internal/driver/smolvm"
	"github.com/smolmesh/smolmesh/internal/registry"
)

func main() {
	exe, _ := os.Executable()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	fd := int(os.Stdout.Fd())
	tty := term.IsTerminal(fd)
	width := 0
	if tty {
		width, _, _ = term.GetSize(fd)
	}
	os.Exit(cli.Run(ctx, os.Args[1:], cli.Env{
		Stdin:       os.Stdin,
		Stdout:      os.Stdout,
		Stderr:      os.Stderr,
		Getenv:      os.Getenv,
		UserHome:    home,
		Cwd:         cwd,
		IsTTY:       tty,
		ErrTTY:      term.IsTerminal(int(os.Stderr.Fd())),
		Width:       width,
		TZ:          hostTZ(),
		Dial:        dial,
		StartDaemon: cli.SpawnDaemon(exe, dial),
		Machines:    smolvm.New("").List,
		Smolvm:      smolvm.New(""),
		SmolvmCache: smolvm.CacheDir(),
		Free:        disk.Free,
		RexApp:      cli.RexCLI{},
	}))
}

// dial connects to the local daemon's control socket.
func dial(ctx context.Context, dir string) (registry.Source, error) {
	c, err := control.Dial(ctx, dir)
	if err != nil {
		return nil, err // not a typed nil
	}
	return c, nil
}

// hostTZ is the host's IANA time zone, passed to agents so their clocks
// read like yours.
func hostTZ() string {
	if tz := os.Getenv("TZ"); tz != "" {
		return strings.TrimPrefix(tz, ":")
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, zone, ok := strings.Cut(filepath.ToSlash(target), "zoneinfo/"); ok {
			return zone
		}
	}
	return "UTC"
}
