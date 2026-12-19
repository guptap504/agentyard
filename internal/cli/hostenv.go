package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/registry"
)

// HostEnv is the real environment on this host: the process's stdio,
// environment, home and time zone, the local daemon's control socket, and
// smolvm. exe is the agentyard binary to run the daemon with (the GUI isn't
// one, so it passes the agentyard it ships with).
func HostEnv(exe string, stdin io.Reader, stdout, stderr *os.File) Env {
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	fd := int(stdout.Fd())
	tty := term.IsTerminal(fd)
	width := 0
	if tty {
		width, _, _ = term.GetSize(fd)
	}
	return Env{
		Stdin:       stdin,
		Stdout:      stdout,
		Stderr:      stderr,
		Getenv:      os.Getenv,
		UserHome:    home,
		Cwd:         cwd,
		Exe:         exe,
		IsTTY:       tty,
		ErrTTY:      term.IsTerminal(int(stderr.Fd())),
		Width:       width,
		TZ:          HostTZ(),
		Dial:        DialDaemon,
		StartDaemon: withSetup(SpawnDaemon(exe, DialDaemon), stderr, home),
		Machines:    smolvm.New("").List,
		Smolvm:      smolvm.New(""),
		SmolvmCache: smolvm.CacheDir(),
		Free:        disk.Free,
		RexApp:      RexCLI{},
	}
}

// DialDaemon connects to the local daemon's control socket.
func DialDaemon(ctx context.Context, dir string) (registry.Source, error) {
	c, err := control.Dial(ctx, dir)
	if err != nil {
		return nil, err // not a typed nil
	}
	return c, nil
}

// HostTZ is the host's IANA time zone, passed to agents so their clocks
// read like yours.
func HostTZ() string {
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
